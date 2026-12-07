package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// magefilesTarget returns the source of a magefiles/ file in package pkg
// declaring targets that shadow built-ins: a top-level Generate, for generate,
// and Metrics.LOC, for metrics:loc. Discovery only parses it, so the mg import
// needn't resolve.
func magefilesTarget(pkg string) string {
	return "package " + pkg + `

import "github.com/magefile/mage/mg"

// Generate is the repo's own generate.
func Generate() error { return nil }

// Metrics groups the repo's metrics targets.
type Metrics mg.Namespace

// LOC counts lines of code the repo's way.
func (Metrics) LOC() error { return nil }
`
}

// magefilesTestFile returns the source of a magefiles/ test file in package pkg.
func magefilesTestFile(pkg string) string {
	return "package " + pkg + "\n\nimport \"testing\"\n\nfunc TestGenerate(t *testing.T) {}\n"
}

// writeMagefilesDir writes files, named relative to magefiles/, into dir/magefiles.
func writeMagefilesDir(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, magefilesDirname), 0o750))
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, magefilesDirname, name), []byte(content), secureFilePerm))
	}
}

// TestRepoOverrideRequiresMainPackage checks that targets override a built-in
// only when mage can build their magefiles, which must be in package main;
// test files in another package, which mage doesn't build, don't matter.
func TestRepoOverrideRequiresMainPackage(t *testing.T) {
	tests := []struct {
		name        string
		files       map[string]string
		want        bool
		wantNotMain string
	}{
		{
			name:        "package magefiles with its tests",
			files:       map[string]string{"magefile.go": magefilesTarget("magefiles"), "magefile_test.go": magefilesTestFile("magefiles")},
			wantNotMain: "magefiles",
		},
		{
			name:  "package main",
			files: map[string]string{"magefile.go": magefilesTarget("main")},
			want:  true,
		},
		{
			name:  "package main with tests in another package",
			files: map[string]string{"magefile.go": magefilesTarget("main"), "magefile_test.go": magefilesTestFile("magefiles"), "a_test.go": magefilesTestFile("main_test")},
			want:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnvPreferBuiltins, "")
			dir := t.TempDir()
			writeMagefilesDir(t, dir, tt.files)
			reg, discovery := discoverIn(t, dir)

			_, overridden := repoOverride(reg, discovery, nil, "generate")
			assert.Equal(t, tt.want, overridden)
			if tt.wantNotMain == "" {
				assert.Nil(t, discovery.notMain)
				return
			}
			require.NotNil(t, discovery.notMain, "discovery records why there are no targets")
			assert.Equal(t, tt.wantNotMain, discovery.notMain.Package)
			commands, err := discovery.ListCommands()
			require.NoError(t, err, "a magefile mage can't build is not a discovery failure")
			assert.Empty(t, commands)
		})
	}
}

// TestRunMagefileNotMainRunsBuiltins runs magex end to end in a fixture repo
// whose magefiles/ declares package magefiles, as a repo does to unit-test its
// magefile. mage can't build it, so the shadowing Metrics.LOC target must not
// override the built-in metrics:loc: the built-in runs with no warning, -v
// explains why, and the listings say the custom targets can't run.
func TestRunMagefileNotMainRunsBuiltins(t *testing.T) {
	const (
		verboseNote = `magex: magefile package is "magefiles", not "main"; mage cannot run its targets, so built-ins run`
		locReport   = `"total_loc"`
	)
	listNotice := `Custom targets can't run: ` + filepath.Join(magefilesDirname, magefileFilename) +
		` declares package "magefiles", but mage builds magefiles only in package main`

	tests := []struct {
		name       string
		args       []string
		wantStdout string
		wantStderr string
		noStderr   string
	}{
		{name: "built-in runs quietly", args: []string{"metrics:loc", "json"}, wantStdout: locReport, noStderr: "magefile package"},
		{name: "verbose explains why", args: []string{"-v", "metrics:loc", "json"}, wantStdout: locReport, wantStderr: verboseNote},
		{name: "simple list", args: []string{"-l"}, wantStdout: listNotice, noStderr: "magefile package"},
		{name: "namespace list", args: []string{"-n"}, wantStdout: listNotice},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := useFakeMage(t, fakeMageScript)
			require.NoError(t, os.Remove(filepath.Join(dir, magefileFilename)))
			require.NoError(t, os.WriteFile("go.mod", []byte("module fixture\n\ngo 1.21\n"), secureFilePerm))
			writeMagefilesDir(t, dir, map[string]string{
				"magefile.go":      magefilesTarget("magefiles"),
				"magefile_test.go": magefilesTestFile("magefiles"),
			})
			quietRunEnv(t)
			t.Setenv("GOPROXY", "off")

			var exitCode int
			stdout, stderr := captureOutput(t, func() {
				exitCode = run(t.Context(), append([]string{"magex"}, tt.args...))
			})

			require.Equal(t, 0, exitCode, "stderr: %s", stderr)
			assert.NoFileExists(t, filepath.Join(dir, fakeMageRecordFile), "mage must not run")
			assert.NotContains(t, stderr, "overrides the built-in command")
			assert.NotContains(t, stderr, "failed to discover custom commands")
			if tt.wantStdout != "" {
				assert.Contains(t, stdout, tt.wantStdout)
			}
			if tt.wantStderr != "" {
				assert.Contains(t, stderr, tt.wantStderr)
			}
			if tt.noStderr != "" {
				assert.NotContains(t, stderr, tt.noStderr)
			}
		})
	}
}
