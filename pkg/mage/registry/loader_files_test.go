package registry

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mageTarget returns the source of a mage-tagged magefile declaring a target
// named name.
func mageTarget(name string) string {
	return taggedTarget("mage", name)
}

// taggedTarget returns the source of a file with the build constraint
// constraint (none when empty) declaring a target named name.
func taggedTarget(constraint, name string) string {
	src := ""
	if constraint != "" {
		src = "/" + "/go:build " + constraint + "\n\n"
	}
	return src + "package main\n\n// " + name + " is a target.\nfunc " + name + "() error { return nil }\n"
}

// foreignGOOS returns an operating system other than the one the tests run on.
func foreignGOOS() string {
	if runtime.GOOS == "windows" {
		return "linux"
	}
	return "windows"
}

// foreignGOARCH returns an architecture other than the one the tests run on.
func foreignGOARCH() string {
	if runtime.GOARCH == "arm64" {
		return "amd64"
	}
	return "arm64"
}

// TestDiscoverUserCommandsSelectsFilesLikeMage checks that discovery lists the
// targets of exactly the files mage builds when magex delegates to it. mage
// selects files for the platform it runs on, which is the host, so the
// platform cases are relative to runtime.GOOS.
func TestDiscoverUserCommandsSelectsFilesLikeMage(t *testing.T) {
	host, foreign := runtime.GOOS, foreignGOOS()

	tests := []struct {
		name  string
		env   map[string]string
		files map[string]string
		want  []string
	}{
		{
			name:  "root: every mage-tagged file, not only magefile.go",
			files: map[string]string{"magefile.go": mageTarget("Deploy"), "gen_mage.go": mageTarget("Generate")},
			want:  []string{"Deploy", "Generate"},
		},
		{
			name:  "root: an untagged magefile.go is not a magefile",
			files: map[string]string{"magefile.go": taggedTarget("", "Deploy")},
		},
		{
			name:  "root: project files without the mage tag are left out",
			files: map[string]string{"magefile.go": mageTarget("Deploy"), "main.go": taggedTarget("", "Build")},
			want:  []string{"Deploy"},
		},
		{
			name:  "root: ignored files are left out",
			files: map[string]string{"magefile.go": mageTarget("Deploy"), "gen.go": taggedTarget("ignore", "Generate")},
			want:  []string{"Deploy"},
		},
		{
			name:  "root: files for another GOOS are left out",
			files: map[string]string{"magefile.go": mageTarget("Deploy"), "gen.go": taggedTarget("mage && "+foreign, "Generate")},
			want:  []string{"Deploy"},
		},
		{
			name:  "root: files for the host GOOS are built",
			files: map[string]string{"magefile.go": mageTarget("Deploy"), "gen.go": taggedTarget("mage && "+host, "Generate")},
			want:  []string{"Deploy", "Generate"},
		},
		{
			name:  "root: mage files without magefile.go or magefiles/ are not delegated",
			files: map[string]string{"gen_mage.go": mageTarget("Generate")},
		},
		{
			name:  "magefiles: tagged and untagged files",
			files: map[string]string{"magefiles/deploy.go": taggedTarget("", "Deploy"), "magefiles/gen.go": mageTarget("Generate")},
			want:  []string{"Deploy", "Generate"},
		},
		{
			name:  "magefiles: files for another GOOS are left out",
			files: map[string]string{"magefiles/magefile.go": taggedTarget("", "Deploy"), "magefiles/gen_" + foreign + ".go": taggedTarget(foreign, "Generate")},
			want:  []string{"Deploy"},
		},
		{
			name:  "magefiles: files named for another GOOS are left out",
			files: map[string]string{"magefiles/magefile.go": taggedTarget("", "Deploy"), "magefiles/gen_" + foreign + ".go": taggedTarget("", "Generate")},
			want:  []string{"Deploy"},
		},
		{
			name:  "magefiles: files for the host GOOS are built",
			files: map[string]string{"magefiles/magefile.go": taggedTarget("", "Deploy"), "magefiles/gen_" + host + ".go": taggedTarget(host, "Generate")},
			want:  []string{"Deploy", "Generate"},
		},
		{
			name: "GOOS and GOARCH in the environment don't change the platform",
			env:  map[string]string{"GOOS": foreign, "GOARCH": foreignGOARCH()},
			files: map[string]string{
				"magefiles/magefile.go":                     taggedTarget("", "Deploy"),
				"magefiles/gen_" + foreign + ".go":          taggedTarget(foreign, "Generate"),
				"magefiles/host.go":                         taggedTarget(host, "Build"),
				"magefiles/arch_" + foreignGOARCH() + ".go": taggedTarget("", "Arch"),
			},
			want: []string{"Deploy", "Build"},
		},
		{
			name:  "magefiles: ignored files are left out",
			files: map[string]string{"magefiles/magefile.go": taggedTarget("", "Deploy"), "magefiles/gen.go": taggedTarget("ignore", "Generate")},
			want:  []string{"Deploy"},
		},
		{
			name:  "magefiles with magefile.go: magex moves magefile.go aside",
			files: map[string]string{"magefiles/deploy.go": taggedTarget("", "Deploy"), "magefile.go": mageTarget("Build")},
			want:  []string{"Deploy"},
		},
		{
			name:  "magefiles with other root mage files: mage builds the root",
			files: map[string]string{"magefiles/deploy.go": taggedTarget("", "Deploy"), "gen_mage.go": mageTarget("Generate")},
			want:  []string{"Generate"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for key, value := range tt.env {
				t.Setenv(key, value)
			}

			dir := t.TempDir()
			for name, content := range tt.files {
				path := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), secureDirPerm))
				require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
			}

			commands, err := NewLoader(NewRegistry()).DiscoverUserCommands(dir)
			require.NoError(t, err)

			names := make([]string, 0, len(commands))
			for _, cmd := range commands {
				names = append(names, cmd.Name)
			}
			assert.ElementsMatch(t, tt.want, names)
		})
	}
}

// TestDiscoverUserCommandsRequiresMainPackage checks that magefiles mage can't
// build, because they aren't in package main, yield a *MagefilePackageError,
// and that test files, which mage doesn't build, never count.
func TestDiscoverUserCommandsRequiresMainPackage(t *testing.T) {
	inPackage := func(pkg, constraint, name string) string {
		src := taggedTarget(constraint, name)
		return strings.Replace(src, "package main", "package "+pkg, 1)
	}
	testFile := func(pkg string) string {
		return "package " + pkg + "\n\nimport \"testing\"\n\nfunc TestTarget(t *testing.T) {}\n"
	}

	tests := []struct {
		name        string
		files       map[string]string
		wantPackage string
		wantFile    string
		want        []string
	}{
		{
			name:        "magefiles directory in another package",
			files:       map[string]string{"magefiles/magefile.go": inPackage("magefiles", "", "Generate"), "magefiles/magefile_test.go": testFile("magefiles")},
			wantPackage: "magefiles",
			wantFile:    filepath.Join("magefiles", "magefile.go"),
		},
		{
			name:        "root magefile in another package",
			files:       map[string]string{"magefile.go": inPackage("tools", "mage", "Generate")},
			wantPackage: "tools",
			wantFile:    "magefile.go",
		},
		{
			name:        "one file in another package",
			files:       map[string]string{"magefiles/a.go": taggedTarget("", "Deploy"), "magefiles/b.go": inPackage("helpers", "", "Generate")},
			wantPackage: "helpers",
			wantFile:    filepath.Join("magefiles", "b.go"),
		},
		{
			name:  "package main with a test file in another package",
			files: map[string]string{"magefiles/magefile.go": taggedTarget("", "Generate"), "magefiles/magefile_test.go": testFile("magefiles")},
			want:  []string{"Generate"},
		},
		{
			name:  "package main with an external test file listed first",
			files: map[string]string{"magefiles/magefile.go": taggedTarget("", "Generate"), "magefiles/a_test.go": testFile("main_test")},
			want:  []string{"Generate"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tt.files {
				path := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), secureDirPerm))
				require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
			}

			commands, err := NewLoader(NewRegistry()).DiscoverUserCommands(dir)
			if tt.wantPackage == "" {
				require.NoError(t, err)
				names := make([]string, 0, len(commands))
				for _, cmd := range commands {
					names = append(names, cmd.Name)
				}
				assert.ElementsMatch(t, tt.want, names)
				return
			}

			var pkgErr *MagefilePackageError
			require.ErrorAs(t, err, &pkgErr)
			assert.Equal(t, tt.wantPackage, pkgErr.Package)
			assert.Equal(t, filepath.Join(dir, tt.wantFile), pkgErr.File)
			assert.Contains(t, err.Error(), "mage builds magefiles only in package main")
			assert.Nil(t, commands)
		})
	}
}

// TestDiscoverUserCommandsRootListingError checks that a project root whose Go
// files can't be listed fails discovery when mage would build the root, and is
// ignored, as mage ignores it, when a magefiles/ directory exists.
func TestDiscoverUserCommandsRootListingError(t *testing.T) {
	// A malformed build constraint makes go/build reject the file
	broken := "/" + "/go:build mage &&\n\npackage main\n"

	t.Run("root only", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "magefile.go"), []byte(mageTarget("Deploy")), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.go"), []byte(broken), 0o600))

		_, err := NewLoader(NewRegistry()).DiscoverUserCommands(dir)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to parse magefile")
	})

	t.Run("with magefiles directory", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "magefiles"), secureDirPerm))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "magefiles", "deploy.go"), []byte(taggedTarget("", "Deploy")), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.go"), []byte(broken), 0o600))

		commands, err := NewLoader(NewRegistry()).DiscoverUserCommands(dir)
		require.NoError(t, err)
		require.Len(t, commands, 1)
		assert.Equal(t, "Deploy", commands[0].Name)
	})
}
