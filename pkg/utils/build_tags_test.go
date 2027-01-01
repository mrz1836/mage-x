package utils

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildTagsDiscovery(t *testing.T) {
	// Get testdata directory path
	testdataDir := filepath.Join("testdata")

	t.Run("DiscoverAllTags", func(t *testing.T) {
		discovery := NewBuildTagsDiscovery(testdataDir, nil)
		tags, err := discovery.DiscoverBuildTags()

		require.NoError(t, err)
		slices.Sort(tags)

		// Expected tags from our test files
		expected := []string{"integration", "nested", "unit", "windows"}
		slices.Sort(expected)

		assert.Equal(t, expected, tags)
	})

	t.Run("DiscoverWithExclusions", func(t *testing.T) {
		excludeTags := []string{"integration", "windows"}
		discovery := NewBuildTagsDiscovery(testdataDir, excludeTags)
		tags, err := discovery.DiscoverBuildTags()

		require.NoError(t, err)
		slices.Sort(tags)

		// Should not contain excluded tags
		assert.NotContains(t, tags, "integration")
		assert.NotContains(t, tags, "windows")

		// Should still contain other tags
		assert.Contains(t, tags, "unit")
		assert.Contains(t, tags, "nested")
	})

	t.Run("EmptyDirectory", func(t *testing.T) {
		tempDir, err := os.MkdirTemp("", "build-tags-test-*")
		require.NoError(t, err)
		defer func() { _ = os.RemoveAll(tempDir) }() //nolint:errcheck // Test cleanup

		discovery := NewBuildTagsDiscovery(tempDir, nil)
		tags, err := discovery.DiscoverBuildTags()

		require.NoError(t, err)
		assert.Empty(t, tags)
	})

	t.Run("NonExistentDirectory", func(t *testing.T) {
		discovery := NewBuildTagsDiscovery("/non/existent/path", nil)
		tags, err := discovery.DiscoverBuildTags()

		require.Error(t, err)
		assert.Nil(t, tags)
	})

	t.Run("ExcludeWhitespace", func(t *testing.T) {
		excludeTags := []string{" integration ", "  performance  "}
		discovery := NewBuildTagsDiscovery(testdataDir, excludeTags)
		tags, err := discovery.DiscoverBuildTags()

		require.NoError(t, err)

		// Should properly handle whitespace in exclude tags
		assert.NotContains(t, tags, "integration")
		assert.NotContains(t, tags, "performance")
	})
}

// TestDiscoverBuildTagsSkipsIgnoreTag verifies that the ignore constraint used
// by generator programs is never discovered, whatever the exclude list holds,
// while the other tags in the tree (and on the same line) still are. Each case
// pairs a generator file with an integration-tagged file as a control.
func TestDiscoverBuildTagsSkipsIgnoreTag(t *testing.T) {
	tests := []struct {
		name        string
		constraint  string
		excludeTags []string
		expected    []string
	}{
		{
			name:       "ModernIgnore",
			constraint: "//go:build ignore",
			expected:   []string{"integration"},
		},
		{
			name:       "ModernIgnoreWithOtherTag",
			constraint: "//go:build ignore && linux",
			expected:   []string{"integration", "linux"},
		},
		{
			name:        "ModernIgnoreWithExcludeListOmittingIgnore",
			constraint:  "//go:build ignore && linux",
			excludeTags: []string{"linux", "e2e"},
			expected:    []string{"integration"},
		},
		{
			name:       "LegacyIgnore",
			constraint: "// +build ignore",
			expected:   []string{"integration"},
		},
		{
			name:        "LegacyIgnoreWithExcludeListOmittingIgnore",
			constraint:  "// +build ignore,linux",
			excludeTags: []string{"linux", "e2e"},
			expected:    []string{"integration"},
		},
		{
			name:       "ModernAndLegacyIgnorePair",
			constraint: "//go:build ignore\n// +build ignore",
			expected:   []string{"integration"},
		},
		{
			name:        "IgnoreAlsoInExcludeList",
			constraint:  "//go:build ignore",
			excludeTags: []string{"ignore"},
			expected:    []string{"integration"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			generator := tt.constraint + "\n\npackage main\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "gen.go"), []byte(generator), 0o600))
			control := "//go:build integration\n\npackage sample\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "integration_test.go"), []byte(control), 0o600))

			tags, err := NewBuildTagsDiscovery(dir, tt.excludeTags).DiscoverBuildTags()

			require.NoError(t, err)
			assert.Equal(t, tt.expected, tags)
		})
	}
}

func TestExtractBuildTagsFromFile(t *testing.T) {
	testdataDir := filepath.Join("testdata")
	discovery := NewBuildTagsDiscovery(testdataDir, nil)

	t.Run("ModernGoTags", func(t *testing.T) {
		tags, err := discovery.extractBuildTagsFromFile(filepath.Join(testdataDir, "integration_test.go"))
		require.NoError(t, err)

		assert.Contains(t, tags, "integration")
	})

	// Removed LegacyTags test - those build tags are not commonly used

	t.Run("ComplexTags", func(t *testing.T) {
		tags, err := discovery.extractBuildTagsFromFile(filepath.Join(testdataDir, "complex_build_tags.go"))
		require.NoError(t, err)

		assert.Contains(t, tags, "integration")
		assert.Contains(t, tags, "windows")
	})

	t.Run("NoTags", func(t *testing.T) {
		tags, err := discovery.extractBuildTagsFromFile(filepath.Join(testdataDir, "no_build_tags.go"))
		require.NoError(t, err)

		assert.Empty(t, tags)
	})

	t.Run("NonExistentFile", func(t *testing.T) {
		tags, err := discovery.extractBuildTagsFromFile(filepath.Join(testdataDir, "non_existent.go"))
		require.Error(t, err)
		assert.Nil(t, tags)
	})
}

func TestParseBuildExpression(t *testing.T) {
	discovery := NewBuildTagsDiscovery(".", nil)

	tests := []struct {
		name       string
		expression string
		expected   []string
	}{
		{
			name:       "SimpleTag",
			expression: "integration",
			expected:   []string{"integration"},
		},
		{
			name:       "AndExpression",
			expression: "integration && !windows",
			expected:   []string{"integration", "windows"},
		},
		{
			name:       "OrExpression",
			expression: "unit || integration",
			expected:   []string{"unit", "integration"},
		},
		{
			name:       "ComplexExpression",
			expression: "(unit || integration) && !windows && cgo",
			expected:   []string{"unit", "integration", "windows", "cgo"},
		},
		{
			name:       "EmptyExpression",
			expression: "",
			expected:   []string{},
		},
		{
			name:       "LogicalOperatorsOnly",
			expression: "and or not",
			expected:   []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := discovery.parseBuildExpression(tt.expression)
			slices.Sort(result)
			slices.Sort(tt.expected)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestParseLegacyBuildExpression(t *testing.T) {
	discovery := NewBuildTagsDiscovery(".", nil)

	tests := []struct {
		name       string
		expression string
		expected   []string
	}{
		{
			name:       "SimpleTag",
			expression: "integration",
			expected:   []string{"integration"},
		},
		{
			name:       "NegatedTag",
			expression: "!windows",
			expected:   []string{"windows"},
		},
		{
			name:       "MultipleTags",
			expression: "integration,!windows",
			expected:   []string{"integration", "windows"},
		},
		{
			name:       "SpaceSeparated",
			expression: "unit integration",
			expected:   []string{"unit", "integration"},
		},
		{
			name:       "EmptyExpression",
			expression: "",
			expected:   []string{},
		},
		{
			name:       "OnlyNegated",
			expression: "!windows !darwin",
			expected:   []string{"windows", "darwin"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := discovery.parseLegacyBuildExpression(tt.expression)
			slices.Sort(result)
			slices.Sort(tt.expected)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestRemoveDuplicates(t *testing.T) {
	discovery := NewBuildTagsDiscovery(".", nil)

	tests := []struct {
		name     string
		input    []string
		expected []string
	}{
		{
			name:     "NoDuplicates",
			input:    []string{"unit", "integration", "e2e"},
			expected: []string{"unit", "integration", "e2e"},
		},
		{
			name:     "WithDuplicates",
			input:    []string{"unit", "integration", "unit", "e2e", "integration"},
			expected: []string{"unit", "integration", "e2e"},
		},
		{
			name:     "EmptySlice",
			input:    []string{},
			expected: []string{},
		},
		{
			name:     "SingleElement",
			input:    []string{"unit"},
			expected: []string{"unit"},
		},
		{
			name:     "AllDuplicates",
			input:    []string{"unit", "unit", "unit"},
			expected: []string{"unit"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := discovery.removeDuplicates(tt.input)
			assert.ElementsMatch(t, tt.expected, result)
		})
	}
}

func TestDiscoverBuildTagsConvenienceFunction(t *testing.T) {
	testdataDir := filepath.Join("testdata")

	t.Run("WithoutExclusions", func(t *testing.T) {
		tags, err := DiscoverBuildTags(testdataDir, nil)
		require.NoError(t, err)
		assert.NotEmpty(t, tags)
		assert.Contains(t, tags, "integration")
		assert.Contains(t, tags, "unit")
	})

	t.Run("WithExclusions", func(t *testing.T) {
		excludeTags := []string{"integration", "performance"}
		tags, err := DiscoverBuildTags(testdataDir, excludeTags)
		require.NoError(t, err)

		assert.NotContains(t, tags, "integration")
		assert.NotContains(t, tags, "performance")
	})

	t.Run("InvalidPath", func(t *testing.T) {
		// Test with a file instead of directory to trigger filepath.Walk error
		invalidPath := filepath.Join(testdataDir, "integration_test.go")
		discovery := NewBuildTagsDiscovery(invalidPath, nil)
		tags, err := discovery.DiscoverBuildTags()
		// Should succeed as filepath.Walk works on files too
		require.NoError(t, err)
		assert.NotNil(t, tags)
	})

	t.Run("NonExistentPath", func(t *testing.T) {
		// Test with non-existent path
		discovery := NewBuildTagsDiscovery("/nonexistent/path/that/does/not/exist", nil)
		tags, err := discovery.DiscoverBuildTags()
		require.Error(t, err)
		assert.Nil(t, tags)
	})
}

func TestDiscoverBuildTagsFromCurrentDir(t *testing.T) {
	// This test changes working directory, so we need to restore it
	originalWd, err := os.Getwd()
	require.NoError(t, err)
	defer func() {
		require.NoError(t, os.Chdir(originalWd))
	}()

	testdataDir := filepath.Join("testdata")
	testdataAbsPath, err := filepath.Abs(testdataDir)
	require.NoError(t, err)

	t.Run("Success", func(t *testing.T) {
		err := os.Chdir(testdataAbsPath)
		require.NoError(t, err)

		tags, err := DiscoverBuildTagsFromCurrentDir(nil)
		require.NoError(t, err)
		assert.NotEmpty(t, tags)
		assert.Contains(t, tags, "integration")
		assert.Contains(t, tags, "unit")
	})

	t.Run("WithExclusions", func(t *testing.T) {
		err := os.Chdir(testdataAbsPath)
		require.NoError(t, err)

		excludeTags := []string{"integration"}
		tags, err := DiscoverBuildTagsFromCurrentDir(excludeTags)
		require.NoError(t, err)

		assert.NotContains(t, tags, "integration")
		assert.Contains(t, tags, "unit")
	})
}

// TestDiscoverBuildTagsThroughASymlink tests that the tags of a project entered
// through a symlink are found: with none found, its tagged tests are left out of
// a run that passes.
func TestDiscoverBuildTagsThroughASymlink(t *testing.T) {
	project, err := filepath.Abs("testdata")
	require.NoError(t, err)
	link := filepath.Join(t.TempDir(), "link")
	if err = os.Symlink(project, link); err != nil {
		t.Skipf("cannot create a symlink: %v", err)
	}
	t.Chdir(project)
	want, err := DiscoverBuildTagsFromCurrentDir(nil)
	require.NoError(t, err)
	require.NotEmpty(t, want)

	t.Chdir(link)
	tags, err := DiscoverBuildTagsFromCurrentDir(nil)

	require.NoError(t, err)
	assert.Equal(t, want, tags)
}

func TestNewBuildTagsDiscovery(t *testing.T) {
	t.Run("WithoutExclusions", func(t *testing.T) {
		discovery := NewBuildTagsDiscovery("/some/path", nil)
		assert.Equal(t, "/some/path", discovery.rootPath)
		assert.Empty(t, discovery.excludeList)
	})

	t.Run("WithExclusions", func(t *testing.T) {
		excludeTags := []string{"integration", " unit ", "  e2e  "}
		discovery := NewBuildTagsDiscovery("/some/path", excludeTags)

		assert.Equal(t, "/some/path", discovery.rootPath)
		assert.True(t, discovery.excludeList["integration"])
		assert.True(t, discovery.excludeList["unit"]) // whitespace trimmed
		assert.True(t, discovery.excludeList["e2e"])  // whitespace trimmed
		assert.False(t, discovery.excludeList["performance"])
	})
}
