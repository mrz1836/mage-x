package mage

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// globStar is the pattern segment that matches any number of path segments.
const globStar = "**"

// Static errors for glob patterns.
var (
	errGlobInvalid  = errors.New("invalid glob pattern")
	errGlobRootDir  = errors.New("glob root is not a directory")
	errGlobRootPath = errors.New("glob root is missing")
)

// MatchGlob reports whether a slash-separated relative path matches pattern.
//
// Pattern syntax:
// - Segments are separated by "/"; a backslash is also treated as a separator
// (so Windows-style input works) and therefore cannot escape metacharacters.
// Use a class such as [*] to match a literal metacharacter.
// - Within a segment, path.Match syntax applies: *, ?, and [classes]; they
// never match "/"
// - A segment that is exactly ** matches zero or more segments when it leads or
// sits in the middle (**/x.sql matches x.sql and a/b/x.sql; a/**/b matches a/b),
// and one or more segments when it ends the pattern (a/** matches a/x and a/x/y,
// not a itself)
// - Wildcards match names that start with a dot, like any other name
// - Leading "./" and empty segments are ignored in both pattern and path
//
// Parameters:
// - pattern: The glob, e.g. "db/migrations/*.sql" or "api/**/*.yaml"
// - p: The path to test, e.g. a FileChange.Path
//
// Returns:
// - true when p matches; false otherwise, including for an empty path or a
// malformed pattern (validate patterns with ParseGlobList to report those)
func MatchGlob(pattern, p string) bool {
	if validateGlob(pattern) != nil {
		return false
	}
	segments := splitGlobPath(p)
	if len(segments) == 0 {
		return false
	}
	return matchGlobSegments(splitGlobPath(pattern), segments)
}

// ExpandGlobs returns the files under root that match any of patterns.
//
// Parameters:
// - root: The directory patterns are relative to, e.g. "." or a WithWorktree dir
// - patterns: MatchGlob patterns, relative to root
//
// Returns:
// - The matching files as sorted, de-duplicated, slash-separated paths relative
// to root; empty when nothing matches
// - An error for an invalid pattern, a missing root, or an unreadable directory
//
// Notes:
// - Only the literal leading directories of each pattern are walked, so
// "api/*.yaml" never reads outside api/
// - .git directories are never entered, symlinked directories are not followed,
// and directories themselves are never returned; a symlink to a file is
func ExpandGlobs(root string, patterns []string) ([]string, error) {
	if err := validateGlobs(patterns); err != nil {
		return nil, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errGlobRootPath, root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: %s", errGlobRootDir, root)
	}

	found := make(map[string]struct{})
	for _, pattern := range patterns {
		if err := expandGlob(root, pattern, found); err != nil {
			return nil, err
		}
	}

	matches := make([]string, 0, len(found))
	for match := range found {
		matches = append(matches, match)
	}
	sort.Strings(matches)
	return matches, nil
}

// expandGlob adds the files under root matching pattern to found.
func expandGlob(root, pattern string, found map[string]struct{}) error {
	segments := splitGlobPath(pattern)
	literal := 0
	for literal < len(segments) && !hasGlobMeta(segments[literal]) {
		literal++
	}

	if literal == len(segments) {
		// No wildcards: the pattern names one file.
		rel := strings.Join(segments, "/")
		isFile, err := isFileOrFileLink(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		if isFile {
			found[rel] = struct{}{}
		}
		return nil
	}

	start := filepath.Join(append([]string{root}, segments[:literal]...)...)
	err := filepath.WalkDir(start, func(p string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p == start && isMissingPath(walkErr) {
				return fs.SkipAll
			}
			return walkErr
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}

		rel, err := filepath.Rel(root, p)
		if err != nil {
			return fmt.Errorf("relative path of %s: %w", p, err)
		}
		rel = filepath.ToSlash(rel)
		if !matchGlobSegments(segments, splitGlobPath(rel)) {
			return nil
		}
		isFile, err := isFileOrFileLink(p)
		if err != nil {
			return err
		}
		if isFile {
			found[rel] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("expand %q under %s: %w", pattern, root, err)
	}
	return nil
}

// ParseGlobList splits a comma- or newline-separated pattern list from a
// setting, trims each entry, drops empty entries, and validates them.
//
// Parameters:
// - s: The list, e.g. "db/migrations/*.sql, api/**/*.yaml"
//
// Returns:
// - The patterns in order; empty for a blank list
// - An error naming the first invalid pattern: malformed syntax, an absolute
// path, or a ".." segment
func ParseGlobList(s string) ([]string, error) {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})
	patterns := make([]string, 0, len(fields))
	for _, field := range fields {
		pattern := strings.TrimSpace(field)
		if pattern == "" {
			continue
		}
		if err := validateGlob(pattern); err != nil {
			return nil, err
		}
		patterns = append(patterns, pattern)
	}
	return patterns, nil
}

// validateGlobs validates every pattern.
func validateGlobs(patterns []string) error {
	for _, pattern := range patterns {
		if err := validateGlob(pattern); err != nil {
			return err
		}
	}
	return nil
}

// validateGlob rejects empty, absolute, parent-relative, and malformed patterns.
func validateGlob(pattern string) error {
	normalized := strings.ReplaceAll(strings.TrimSpace(pattern), `\`, "/")
	switch {
	case normalized == "":
		return fmt.Errorf("%w: empty pattern", errGlobInvalid)
	case strings.HasPrefix(normalized, "/") || filepath.VolumeName(normalized) != "" || hasDriveLetter(normalized):
		return fmt.Errorf("%w: %q must be relative", errGlobInvalid, pattern)
	}
	segments := splitGlobPath(normalized)
	if len(segments) == 0 {
		return fmt.Errorf("%w: %q has no path segments", errGlobInvalid, pattern)
	}
	for _, segment := range segments {
		if segment == ".." {
			return fmt.Errorf("%w: %q must not contain \"..\"", errGlobInvalid, pattern)
		}
		if segment == globStar {
			continue
		}
		if _, err := path.Match(segment, ""); err != nil {
			return fmt.Errorf("%w: %q: %w", errGlobInvalid, pattern, err)
		}
	}
	return nil
}

// matchAnyGlob reports whether p matches any of patterns.
func matchAnyGlob(patterns []string, p string) bool {
	for _, pattern := range patterns {
		if MatchGlob(pattern, p) {
			return true
		}
	}
	return false
}

// matchGlobSegments matches split pattern segments against split path segments.
func matchGlobSegments(pattern, segments []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == globStar {
			for len(pattern) > 1 && pattern[1] == globStar {
				pattern = pattern[1:]
			}
			rest := pattern[1:]
			if len(rest) == 0 {
				// A trailing ** matches everything below, but not the parent itself.
				return len(segments) > 0
			}
			for i := 0; i <= len(segments); i++ {
				if matchGlobSegments(rest, segments[i:]) {
					return true
				}
			}
			return false
		}
		if len(segments) == 0 {
			return false
		}
		if matched, err := path.Match(pattern[0], segments[0]); err != nil || !matched {
			return false
		}
		pattern, segments = pattern[1:], segments[1:]
	}
	return len(segments) == 0
}

// splitGlobPath splits a pattern or path on "/" and "\", dropping empty and
// "." segments.
func splitGlobPath(s string) []string {
	parts := strings.Split(strings.ReplaceAll(s, `\`, "/"), "/")
	segments := parts[:0]
	for _, part := range parts {
		if part != "" && part != "." {
			segments = append(segments, part)
		}
	}
	return segments
}

// hasGlobMeta reports whether a segment contains glob metacharacters.
func hasGlobMeta(segment string) bool {
	return strings.ContainsAny(segment, "*?[")
}

// hasDriveLetter reports whether p starts with a Windows drive such as "C:".
func hasDriveLetter(p string) bool {
	return len(p) >= 2 && p[1] == ':' &&
		((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}

// isFileOrFileLink reports whether p is a regular file or a symlink to one. A
// missing path is not an error.
func isFileOrFileLink(p string) (bool, error) {
	info, err := os.Stat(p)
	if err != nil {
		if isMissingPath(err) {
			return false, nil
		}
		return false, fmt.Errorf("stat %s: %w", p, err)
	}
	return info.Mode().IsRegular(), nil
}

// isMissingPath reports whether err means the path does not exist, including
// when one of its parents is a file.
func isMissingPath(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
