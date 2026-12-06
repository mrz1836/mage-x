package mage

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchGlob(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		path    string
		want    bool
	}{
		// Literal and single-segment wildcards
		{name: "literal match", pattern: "api/openapi.yaml", path: "api/openapi.yaml", want: true},
		{name: "literal mismatch", pattern: "api/openapi.yaml", path: "api/openapi.yml", want: false},
		{name: "star in segment", pattern: "db/migrations/*.sql", path: "db/migrations/001_init.sql", want: true},
		{name: "star does not cross slash", pattern: "db/*.sql", path: "db/migrations/001.sql", want: false},
		{name: "question mark", pattern: "v?.yaml", path: "v2.yaml", want: true},
		{name: "character class", pattern: "[0-9]*.sql", path: "001.sql", want: true},
		{name: "character class mismatch", pattern: "[0-9]*.sql", path: "init.sql", want: false},
		{name: "top-level star", pattern: "*.sql", path: "a/b.sql", want: false},

		// ** at the start
		{name: "leading ** matches zero dirs", pattern: "**/*.sql", path: "x.sql", want: true},
		{name: "leading ** matches one dir", pattern: "**/*.sql", path: "db/x.sql", want: true},
		{name: "leading ** matches many dirs", pattern: "**/*.sql", path: "a/b/c/x.sql", want: true},
		{name: "leading ** still checks the name", pattern: "**/*.sql", path: "a/b/x.go", want: false},

		// ** in the middle
		{name: "middle ** matches zero dirs", pattern: "api/**/openapi.yaml", path: "api/openapi.yaml", want: true},
		{name: "middle ** matches many dirs", pattern: "api/**/openapi.yaml", path: "api/v1/public/openapi.yaml", want: true},
		{name: "middle ** keeps the prefix", pattern: "api/**/openapi.yaml", path: "docs/api/openapi.yaml", want: false},
		{name: "two ** segments", pattern: "**/migrations/**/*.sql", path: "svc/a/migrations/2024/01.sql", want: true},
		{name: "consecutive ** collapse", pattern: "a/**/**/b", path: "a/b", want: true},

		// ** at the end
		{name: "trailing ** matches a child", pattern: "migrations/**", path: "migrations/001.sql", want: true},
		{name: "trailing ** matches deep children", pattern: "migrations/**", path: "migrations/a/b/001.sql", want: true},
		{name: "trailing ** does not match the dir itself", pattern: "migrations/**", path: "migrations", want: false},
		{name: "lone ** matches everything", pattern: "**", path: "a/b/c", want: true},

		// Dotfiles
		{name: "star matches dotfile", pattern: "*", path: ".env", want: true},
		{name: "star suffix matches dotfile", pattern: "api/*.yaml", path: "api/.hidden.yaml", want: true},
		{name: "** crosses dot dirs", pattern: "**/*.yml", path: ".github/workflows/ci.yml", want: true},
		{name: "literal dotfile", pattern: ".golangci.json", path: ".golangci.json", want: true},

		// Separators and normalization
		{name: "windows path", pattern: "db/migrations/*.sql", path: `db\migrations\001.sql`, want: true},
		{name: "windows pattern", pattern: `db\migrations\*.sql`, path: "db/migrations/001.sql", want: true},
		{name: "dot slash prefix on path", pattern: "api/*.yaml", path: "./api/a.yaml", want: true},
		{name: "dot slash prefix on pattern", pattern: "./api/*.yaml", path: "api/a.yaml", want: true},
		{name: "duplicate slashes", pattern: "api//*.yaml", path: "api/a.yaml", want: true},
		{name: "surrounding whitespace in pattern", pattern: " db/*.sql\t", path: "db/a.sql", want: true},

		// Invalid input
		{name: "empty path", pattern: "**", path: "", want: false},
		{name: "empty pattern", pattern: "", path: "a", want: false},
		{name: "malformed class", pattern: "[a-", path: "a", want: false},
		{name: "absolute pattern", pattern: "/etc/*", path: "etc/passwd", want: false},
		{name: "parent pattern", pattern: "../*.sql", path: "x.sql", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, MatchGlob(tt.pattern, tt.path))
		})
	}
}

func TestParseGlobList(t *testing.T) {
	tests := []struct {
		name    string
		list    string
		want    []string
		wantErr bool
	}{
		{name: "empty", list: "", want: []string{}},
		{name: "blank entries", list: " , ,\n", want: []string{}},
		{name: "commas", list: "db/migrations/*.sql, api/**/*.yaml", want: []string{"db/migrations/*.sql", "api/**/*.yaml"}},
		{name: "newlines", list: "a/*.sql\r\nb/*.sql\n", want: []string{"a/*.sql", "b/*.sql"}},
		{name: "spaces inside a pattern are kept", list: "my dir/*.sql", want: []string{"my dir/*.sql"}},
		{name: "absolute", list: "a/*.sql,/etc/*", wantErr: true},
		{name: "drive letter", list: `C:\db\*.sql`, wantErr: true},
		{name: "parent segment", list: "a/../b/*.sql", wantErr: true},
		{name: "malformed class", list: "a/[b-.sql", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseGlobList(tt.list)
			if tt.wantErr {
				require.ErrorIs(t, err, errGlobInvalid)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// writeGlobTree creates the given files (slash paths) under root.
func writeGlobTree(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, file := range files {
		full := filepath.Join(root, filepath.FromSlash(file))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(file), 0o600))
	}
}

func TestExpandGlobs(t *testing.T) {
	root := t.TempDir()
	writeGlobTree(t, root,
		"README.md",
		"api/openapi.yaml",
		"api/.hidden.yaml",
		"api/v2/openapi.yaml",
		"db/migrations/001_init.sql",
		"db/migrations/002_users.sql",
		"db/seed.sql",
		"svc/db/migrations/001.sql",
		".git/hooks/x.sql",
		".git/config.yaml",
		"sub/.git/y.sql",
	)

	tests := []struct {
		name     string
		patterns []string
		want     []string
	}{
		{name: "no patterns", patterns: nil, want: []string{}},
		{name: "directory star", patterns: []string{"db/migrations/*.sql"}, want: []string{
			"db/migrations/001_init.sql", "db/migrations/002_users.sql",
		}},
		{name: "everything sql, never inside .git", patterns: []string{"**/*.sql"}, want: []string{
			"db/migrations/001_init.sql", "db/migrations/002_users.sql", "db/seed.sql", "svc/db/migrations/001.sql",
		}},
		{name: "trailing ** includes dotfiles", patterns: []string{"api/**"}, want: []string{
			"api/.hidden.yaml", "api/openapi.yaml", "api/v2/openapi.yaml",
		}},
		{name: "overlapping patterns are de-duplicated and sorted", patterns: []string{"db/**/*.sql", "db/migrations/*.sql", "**/001*.sql"}, want: []string{
			"db/migrations/001_init.sql", "db/migrations/002_users.sql", "db/seed.sql", "svc/db/migrations/001.sql",
		}},
		{name: "literal file", patterns: []string{"README.md"}, want: []string{"README.md"}},
		{name: "literal directory is not a file", patterns: []string{"api"}, want: []string{}},
		{name: "missing literal", patterns: []string{"nope.md"}, want: []string{}},
		{name: "literal below a file", patterns: []string{"README.md/x"}, want: []string{}},
		{name: "missing directory", patterns: []string{"nope/*.sql"}, want: []string{}},
		{name: "windows separators", patterns: []string{`db\migrations\*.sql`}, want: []string{
			"db/migrations/001_init.sql", "db/migrations/002_users.sql",
		}},
		{name: "surrounding whitespace", patterns: []string{" db/migrations/*.sql ", " README.md"}, want: []string{
			"README.md", "db/migrations/001_init.sql", "db/migrations/002_users.sql",
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ExpandGlobs(root, tt.patterns)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// symlinkTree creates a tree under a new root with links that point outside
// it, and returns the root. It skips the test where symlinks are unavailable.
func symlinkTree(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == OSWindows {
		t.Skip("symlinks need extra privileges on Windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	writeGlobTree(t, root, "real/a.sql", ".git/config")
	writeGlobTree(t, outside, "b.sql", "secret.txt")
	links := map[string]string{
		"real/link.sql":    filepath.Join(root, "real", "a.sql"),
		"real/evil.sql":    "../.git/config",
		"real/hosts.sql":   filepath.Join(outside, "secret.txt"),
		"real/broken.sql":  filepath.Join(root, "missing.sql"),
		"linkdir":          outside,
		"literal.yaml":     filepath.Join(outside, "secret.txt"),
		"nested/linkdir":   outside,
		"nested/plain.sql": "",
	}
	for name, target := range links {
		full := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		if target == "" {
			require.NoError(t, os.WriteFile(full, []byte("plain"), 0o600))
			continue
		}
		require.NoError(t, os.Symlink(target, full))
	}
	return root
}

func TestExpandGlobsNeverFollowsSymlinks(t *testing.T) {
	root := symlinkTree(t)

	tests := []struct {
		name     string
		patterns []string
		want     []string
	}{
		{name: "links to files are skipped", patterns: []string{"real/*.sql"}, want: []string{"real/a.sql"}},
		{name: "directory links are not walked", patterns: []string{"**/*.sql"}, want: []string{"nested/plain.sql", "real/a.sql"}},
		{name: "a literal link is skipped", patterns: []string{"literal.yaml"}, want: []string{}},
		{name: "a linked literal directory is not entered", patterns: []string{"linkdir/*.sql"}, want: []string{}},
		{name: "a linked literal parent is not entered", patterns: []string{"nested/linkdir/b.sql"}, want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ExpandGlobs(root, tt.patterns)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReadRegularFile(t *testing.T) {
	root := symlinkTree(t)

	data, err := ReadRegularFile(root, "real/a.sql")
	require.NoError(t, err)
	assert.Equal(t, "real/a.sql", string(data))

	data, err = ReadRegularFile(root, "./nested//plain.sql")
	require.NoError(t, err)
	assert.Equal(t, "plain", string(data))

	for _, rel := range []string{"real/link.sql", "real/evil.sql", "real/hosts.sql", "real/broken.sql", "literal.yaml", "linkdir/b.sql", "nested/linkdir/secret.txt", "real"} {
		t.Run("refuses "+rel, func(t *testing.T) {
			_, readErr := ReadRegularFile(root, rel)
			require.ErrorIs(t, readErr, ErrNotRegularFile)
		})
	}

	_, err = ReadRegularFile(root, "real/missing.sql")
	require.ErrorIs(t, err, fs.ErrNotExist)

	for _, rel := range []string{"", "/etc/hosts", "../outside.txt", "real/../../x", `C:\x`, "."} {
		t.Run("rejects path "+rel, func(t *testing.T) {
			_, readErr := ReadRegularFile(root, rel)
			require.ErrorIs(t, readErr, errRelativePath)
		})
	}
}

func TestExpandGlobsErrors(t *testing.T) {
	root := t.TempDir()
	writeGlobTree(t, root, "file.txt")

	_, err := ExpandGlobs(filepath.Join(root, "missing"), []string{"*.txt"})
	require.ErrorIs(t, err, errGlobRootPath)

	_, err = ExpandGlobs(filepath.Join(root, "file.txt"), []string{"*.txt"})
	require.ErrorIs(t, err, errGlobRootDir)

	_, err = ExpandGlobs(root, []string{"*.txt", "../*.txt"})
	require.ErrorIs(t, err, errGlobInvalid)

	_, err = ExpandGlobs(root, []string{"[z-"})
	require.ErrorIs(t, err, errGlobInvalid)
}
