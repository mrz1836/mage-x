package registry

import (
	"os"
	"path/filepath"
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

// TestDiscoverUserCommandsSelectsFilesLikeMage checks that discovery lists the
// targets of exactly the files mage builds when magex delegates to it.
func TestDiscoverUserCommandsSelectsFilesLikeMage(t *testing.T) {
	tests := []struct {
		name  string
		goos  string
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
			goos:  "linux",
			files: map[string]string{"magefile.go": mageTarget("Deploy"), "gen.go": taggedTarget("mage && windows", "Generate")},
			want:  []string{"Deploy"},
		},
		{
			name:  "root: files for this GOOS are built",
			goos:  "windows",
			files: map[string]string{"magefile.go": mageTarget("Deploy"), "gen.go": taggedTarget("mage && windows", "Generate")},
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
			goos:  "darwin",
			files: map[string]string{"magefiles/magefile.go": taggedTarget("", "Deploy"), "magefiles/gen_windows.go": taggedTarget("windows", "Generate")},
			want:  []string{"Deploy"},
		},
		{
			name:  "magefiles: files for this GOOS are built",
			goos:  "windows",
			files: map[string]string{"magefiles/magefile.go": taggedTarget("", "Deploy"), "magefiles/gen_windows.go": taggedTarget("windows", "Generate")},
			want:  []string{"Deploy", "Generate"},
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
			goos := tt.goos
			if goos == "" {
				goos = "linux"
			}
			t.Setenv("GOOS", goos)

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
