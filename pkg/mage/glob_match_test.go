package mage

import (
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
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ExpandGlobs(root, tt.patterns)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestExpandGlobsSymlinks(t *testing.T) {
	if runtime.GOOS == OSWindows {
		t.Skip("symlinks need extra privileges on Windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	writeGlobTree(t, root, "real/a.sql")
	writeGlobTree(t, outside, "b.sql")
	require.NoError(t, os.Symlink(filepath.Join(root, "real", "a.sql"), filepath.Join(root, "real", "link.sql")))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "linkdir")))
	require.NoError(t, os.Symlink(filepath.Join(root, "missing.sql"), filepath.Join(root, "real", "broken.sql")))

	got, err := ExpandGlobs(root, []string{"**/*.sql"})
	require.NoError(t, err)
	assert.Equal(t, []string{"real/a.sql", "real/link.sql"}, got, "file links are listed, directory links are not followed, broken links are skipped")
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
