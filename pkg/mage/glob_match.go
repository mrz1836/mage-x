package mage

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
)

// globStar is the pattern segment that matches any number of path segments.
const globStar = "**"

// Static errors for glob patterns and relative paths.
var (
	errGlobInvalid  = errors.New("invalid glob pattern")
	errGlobRootDir  = errors.New("glob root is not a directory")
	errGlobRootPath = errors.New("glob root is missing")
	errRelativePath = errors.New("invalid relative path")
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
// - Surrounding whitespace in the pattern, a leading "./", and empty segments
// are ignored
//
// Parameters:
// - pattern: The glob, e.g. "db/migrations/*.sql" or "api/**/*.yaml"
// - p: The path to test, e.g. a FileChange.Path
//
// Returns:
// - true when p matches; false otherwise, including for an empty path or a
// malformed pattern (validate patterns with ParseGlobList to report those)
func MatchGlob(pattern, p string) bool {
	pattern = strings.TrimSpace(pattern)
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
// - Only regular files are returned. Symlinks are never followed or returned,
// whether they point at a file or a directory, and a pattern whose literal
// leading directories include a symlink matches nothing, so a check never reads
// outside root (e.g. a link to /etc/hosts or .git/config). Read the results
// with ReadRegularFile to keep that guarantee.
// - Nothing inside .git is ever matched: a pattern with a .git segment is
// invalid, and walks never enter a .git directory. Both checks ignore case,
// so .GIT cannot reach it on a case-insensitive file system either.
// Directories are never returned.
// - root itself may be a symlink; it is resolved before walking
func ExpandGlobs(root string, patterns []string) ([]string, error) {
	if err := validateGlobs(patterns); err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errGlobRootPath, root, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errGlobRootPath, root, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: %s", errGlobRootDir, root)
	}
	root = resolved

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
	segments := splitGlobPath(strings.TrimSpace(pattern))
	literal := 0
	for literal < len(segments) && !hasGlobMeta(segments[literal]) {
		literal++
	}

	if literal > 0 {
		// The literal part is checked component by component: a symlink there
		// would take the lookup or the walk outside root.
		info, err := lstatInRoot(root, segments[:literal])
		if isMissingPath(err) || errors.Is(err, ErrNotRegularFile) {
			return nil
		}
		if err != nil {
			return err
		}
		if literal == len(segments) {
			// No wildcards: the pattern names one file.
			if info.Mode().IsRegular() {
				found[strings.Join(segments, "/")] = struct{}{}
			}
			return nil
		}
	}

	start := filepath.Join(append([]string{root}, segments[:literal]...)...)
	err := filepath.WalkDir(start, func(p string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p == start && isMissingPath(walkErr) {
				return fs.SkipAll
			}
			return walkErr
		}
		if isGitDirName(entry.Name()) {
			// A .git directory holds the repository's config, which may carry a
			// CI token; a .git file (submodules, worktrees) only points at one.
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		// Symlinks, devices, sockets, and pipes are never returned.
		if !entry.Type().IsRegular() {
			return nil
		}

		rel, err := filepath.Rel(root, p)
		if err != nil {
			return fmt.Errorf("relative path of %s: %w", p, err)
		}
		rel = filepath.ToSlash(rel)
		if matchGlobSegments(segments, splitGlobPath(rel)) {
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
// path, a ".." segment, or a .git segment (in any case)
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

// validateGlob rejects empty, absolute, parent-relative, and malformed
// patterns, and patterns that name a .git directory.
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
		if isGitDirName(segment) {
			return fmt.Errorf("%w: %q must not reach into .git", errGlobInvalid, pattern)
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

// ReadRegularFile reads a file below root without following symlinks.
//
// Change-based checks read files named by ChangedFiles or ExpandGlobs, which
// come from the repository under test. A link there (e.g. to .git/config,
// which may hold a CI token, or to /etc) could otherwise make a check print
// another file's content into annotations and logs.
//
// Parameters:
// - root: The directory rel is relative to, e.g. "." or a WithWorktree dir
// - rel: A slash-separated relative path, e.g. a FileChange.Path
//
// Returns:
// - The file's content
// - An error wrapping ErrNotRegularFile when rel or any of its parent
// directories below root is a symlink, or rel is not a regular file (callers
// can test for it with errors.Is to skip the file with a notice); an error
// wrapping fs.ErrNotExist when it does not exist; or an error for an absolute
// path, one containing "..", or one with a .git segment in any case (the
// repository's config may hold a CI token)
func ReadRegularFile(root, rel string) (data []byte, err error) {
	segments, err := splitRelativePath(rel)
	if err != nil {
		return nil, err
	}
	info, err := lstatInRoot(root, segments)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrNotRegularFile, rel)
	}

	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", root, err)
	}
	defer func() {
		if closeErr := dir.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close %s: %w", root, closeErr)
		}
	}()
	f, err := dir.Open(filepath.Join(segments...))
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", rel, err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close %s: %w", rel, closeErr)
		}
	}()

	// The file must still be the one checked above, not a symlink swapped in
	// between the check and the open.
	opened, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", rel, err)
	}
	if !os.SameFile(info, opened) {
		return nil, fmt.Errorf("%w: %s changed while it was opened", ErrNotRegularFile, rel)
	}
	if data, err = io.ReadAll(f); err != nil {
		return nil, fmt.Errorf("read %s: %w", rel, err)
	}
	return data, nil
}

// splitRelativePath splits a slash-separated relative path, rejecting absolute
// paths, ".." segments, and .git segments, and dropping empty and "." segments.
// On Windows a backslash also separates segments, as it does for the OS.
func splitRelativePath(rel string) ([]string, error) {
	if rel == "" || strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) || hasDriveLetter(rel) {
		return nil, fmt.Errorf("%w: %q must be a relative path", errRelativePath, rel)
	}
	isSeparator := func(r rune) bool { return r == '/' || (r == '\\' && runtime.GOOS == OSWindows) }
	segments := make([]string, 0, strings.Count(rel, "/")+1)
	for _, segment := range strings.FieldsFunc(rel, isSeparator) {
		switch {
		case segment == ".":
			continue
		case segment == "..":
			return nil, fmt.Errorf("%w: %q must not contain \"..\"", errRelativePath, rel)
		case isGitDirName(segment):
			return nil, fmt.Errorf("%w: %q must not reach into .git", errRelativePath, rel)
		}
		segments = append(segments, segment)
	}
	if len(segments) == 0 {
		return nil, fmt.Errorf("%w: %q names no file", errRelativePath, rel)
	}
	return segments, nil
}

// lstatInRoot returns the Lstat of root/segments..., failing with
// ErrNotRegularFile when any component below root is a symlink. root itself
// may be a symlink. segments must not be empty.
func lstatInRoot(root string, segments []string) (fs.FileInfo, error) {
	current := root
	var info fs.FileInfo
	for _, segment := range segments {
		current = filepath.Join(current, segment)
		var err error
		if info, err = os.Lstat(current); err != nil {
			return nil, fmt.Errorf("stat %s: %w", current, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: %s is a symlink", ErrNotRegularFile, current)
		}
	}
	return info, nil
}

// isGitDirName reports whether a path segment names a .git directory. It
// ignores case, because .GIT opens .git on case-insensitive file systems, and
// it ignores what Windows drops when it resolves a name: trailing dots and
// spaces, and an NTFS stream suffix after a colon.
func isGitDirName(segment string) bool {
	if i := strings.IndexByte(segment, ':'); i >= 0 {
		segment = segment[:i]
	}
	return strings.EqualFold(strings.TrimRight(segment, ". "), ".git")
}

// isMissingPath reports whether err means the path does not exist, including
// when one of its parents is a file.
func isMissingPath(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
