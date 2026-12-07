// Package env provides environment variable loading utilities
package env

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

// Sentinel errors for env file operations
var (
	ErrNotDirectory = errors.New("path is not a directory")
	ErrNoEnvFiles   = errors.New("no .env files found in directory")
)

// EnvPreserve names the variable that lists, comma-separated, environment
// variables the env files must not override. A listed variable that is
// already set in the process environment when the process first loads env
// files keeps its value through every later load; a listed variable that is
// not set then is loaded as usual. The list itself is read only from the
// process environment, never from an env file. Names compare
// case-insensitively on Windows, like Windows environment variables.
//
// It lets a parent process hand its child a value that the child's own env
// file loading must not replace, e.g. postgres:test passing the container's
// DATABASE_URL to `magex test`, and lets users pin a setting for one command:
// MAGE_X_ENV_PRESERVE=MAGE_X_POSTGRES_PORT MAGE_X_POSTGRES_PORT=55432 magex postgres:up
const EnvPreserve = "MAGE_X_ENV_PRESERVE"

// fileSources records which env file last set each variable in this process.
// The loader changes the process environment, which is global, so the record
// of what it changed is too.
var fileSources = struct { //nolint:gochecknoglobals // mirrors the process-wide os.Setenv calls of the loader
	sync.Mutex

	files map[string]string
}{files: make(map[string]string)}

// LoadedFrom reports the env file that set name in this process, if any.
//
// Parameters:
// - name: The environment variable name
//
// Returns:
// - The path of the last env file that set name, and true; or "" and false
// when no env file loaded by this process set it. Files load farthest
// directory first, so the last one is the file whose value won.
func LoadedFrom(name string) (string, bool) {
	fileSources.Lock()
	defer fileSources.Unlock()
	path, ok := fileSources.files[name]
	return path, ok
}

// recordFileSource notes that path set name.
func recordFileSource(name, path string) {
	fileSources.Lock()
	defer fileSources.Unlock()
	fileSources.files[name] = path
}

// preserveCapture holds the preserved variables captured at the first load
// in this process. magex loads env files more than once (at startup and again
// when it reads its configuration); capturing once keeps a listed variable
// that an earlier load set from being treated as preserved by a later one.
var preserveCapture = struct { //nolint:gochecknoglobals // the capture must span every load in the process
	sync.Mutex

	captured bool
	names    map[string]bool
}{}

// preservedVariables returns the variables listed in MAGE_X_ENV_PRESERVE that
// were set in the process environment when this process first loaded env
// files, keyed by envKey.
func preservedVariables() map[string]bool {
	preserveCapture.Lock()
	defer preserveCapture.Unlock()
	if !preserveCapture.captured {
		preserveCapture.names = capturePreserved(runtime.GOOS)
		preserveCapture.captured = true
	}
	return preserveCapture.names
}

// capturePreserved reads MAGE_X_ENV_PRESERVE and keeps the listed variables
// that are set now.
func capturePreserved(goos string) map[string]bool {
	preserved := make(map[string]bool)
	for _, name := range strings.Split(os.Getenv(EnvPreserve), ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, set := os.LookupEnv(name); set {
			preserved[envKey(goos, name)] = true
		}
	}
	return preserved
}

// envKey normalizes a variable name for comparison: Windows treats names
// case-insensitively, other systems do not.
func envKey(goos, name string) string {
	if goos == "windows" {
		return strings.ToUpper(name)
	}
	return name
}

// skipFileKey reports whether an env file must not set key: the preserve
// list itself and the preserved variables.
func skipFileKey(goos string, preserved map[string]bool, key string) bool {
	normalized := envKey(goos, key)
	return normalized == envKey(goos, EnvPreserve) || preserved[normalized]
}

// LoadEnvFiles loads environment variables from .env files in order of priority.
// For each basePath, it first tries modular .github/env/*.env files (preferred),
// then falls back to legacy flat-file loading. With no basePaths, it uses the
// current working directory.
//
// Precedence: a file loaded later overrides a file loaded earlier. basePaths are
// loaded in the order given, so a later basePath wins over an earlier one. Within
// a basePath, modular files load in lexicographic order and legacy files from
// lowest to highest priority (see envFiles below). Callers passing a directory
// hierarchy should list the farthest directory first so the nearest one wins, as
// LoadStartupEnv does. Variables listed in MAGE_X_ENV_PRESERVE (see EnvPreserve)
// that were set when the process first loaded env files are left alone in every
// directory and file.
//
// A basePath whose modular files fail to load does not stop the others: every
// basePath is processed, and the errors are returned together via errors.Join.
// Missing legacy files are not errors.
func LoadEnvFiles(basePaths ...string) error {
	preserved := preservedVariables()

	// Default search paths if none provided
	if len(basePaths) == 0 {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		basePaths = []string{cwd}
	}

	// Legacy files to load in order of priority (lowest to highest)
	envFiles := []string{
		".github/.env.base",   // Base configuration (lowest priority)
		".env.base",           // Alternative base location
		".github/.env.custom", // Custom overrides in .github directory
		".env.custom",         // Custom overrides in root directory
		".env.local",          // Local development
		".env",                // Standard env file (highest priority)
	}

	var loadedCount int
	var errs []error
	for _, basePath := range basePaths {
		// Try modular .github/env/ directory first
		if envDir := findEnvDir(basePath); envDir != "" {
			// Keep going on error, so a broken directory cannot keep the others
			// (including the nearest one, which loads last) from loading
			if err := loadEnvDir(envDir, isCI(), preserved); err != nil {
				errs = append(errs, err)
				continue
			}
			loadedCount++
			continue
		}

		// Fall back to legacy flat-file loading
		for _, envFile := range envFiles {
			fullPath := filepath.Join(basePath, envFile)
			if err := loadEnvFilePreserving(fullPath, preserved); err == nil {
				loadedCount++
			}
		}
	}

	return errors.Join(errs...)
}

// LoadEnvDir loads all *.env files from the given directory in lexicographic order.
// When skipLocal is true, 99-local.env is skipped (intended for CI environments).
// Variables listed in MAGE_X_ENV_PRESERVE (see EnvPreserve) that were set when
// the process first loaded env files are left alone.
func LoadEnvDir(dirPath string, skipLocal bool) error {
	return loadEnvDir(dirPath, skipLocal, preservedVariables())
}

// loadEnvDir implements LoadEnvDir, leaving the preserved variables alone.
func loadEnvDir(dirPath string, skipLocal bool, preserved map[string]bool) error {
	info, err := os.Stat(dirPath)
	if err != nil {
		return fmt.Errorf("failed to access directory %s: %w", dirPath, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s: %w", dirPath, ErrNotDirectory)
	}

	pattern := filepath.Join(dirPath, "*.env")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return fmt.Errorf("failed to glob %s: %w", pattern, err)
	}

	if len(matches) == 0 {
		return fmt.Errorf("%s: %w", dirPath, ErrNoEnvFiles)
	}

	slices.Sort(matches)

	for _, file := range matches {
		if skipLocal && filepath.Base(file) == "99-local.env" {
			continue
		}
		if err := loadEnvFilePreserving(file, preserved); err != nil {
			return fmt.Errorf("failed to load %s: %w", file, err)
		}
	}

	return nil
}

// isCI returns true when running in a CI environment.
func isCI() bool {
	return os.Getenv("CI") == "true"
}

// hasEnvFiles checks if a directory exists and contains at least one .env file.
func hasEnvFiles(dirPath string) bool {
	info, err := os.Stat(dirPath)
	if err != nil || !info.IsDir() {
		return false
	}

	matches, err := filepath.Glob(filepath.Join(dirPath, "*.env"))
	if err != nil {
		return false
	}

	return len(matches) > 0
}

// findEnvDir checks for a .github/env/ directory under basePath that contains *.env files.
// Returns the path to the env directory, or empty string if not found.
func findEnvDir(basePath string) string {
	envDir := filepath.Join(basePath, ".github", "env")
	if hasEnvFiles(envDir) {
		return envDir
	}
	return ""
}

// processValue processes a raw value from an env file, handling quotes and inline comments.
// It also reports whether the value is subject to variable expansion: single-quoted values
// are literal, as in POSIX shells and dotenv, while double-quoted and unquoted values expand.
//
// A quoted value may be followed by whitespace and an inline comment. Neither quote style
// processes escape sequences: a backslash-escaped quote does not end a double-quoted value,
// but the backslash is kept.
func processValue(value string) (string, bool) {
	value = strings.TrimSpace(value)

	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') {
		quote := value[0]
		expand := quote == '"'

		// A closing quote followed by whitespace and "#" ends the value and starts a comment
		if end := closingQuote(value); end > 0 {
			rest := value[end+1:]
			if trimmed := strings.TrimLeft(rest, " \t"); trimmed != rest && strings.HasPrefix(trimmed, "#") {
				return value[1:end], expand
			}
		}

		// Otherwise the whole value must be wrapped in the quotes; inner quotes are kept
		if value[len(value)-1] == quote {
			return value[1 : len(value)-1], expand
		}
	}

	// For unquoted values, strip inline comments (# preceded by whitespace)
	if idx := strings.Index(value, " #"); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}
	if idx := strings.Index(value, "\t#"); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}

	return value, true
}

// closingQuote returns the index of the quote that closes the quoted value starting at
// value[0], or -1 if there is none. Inside double quotes a backslash escapes the next
// character, as in POSIX shells, so \" does not close the value; single quotes have no
// escapes.
func closingQuote(value string) int {
	quote := value[0]
	for i := 1; i < len(value); i++ {
		switch {
		case quote == '"' && value[i] == '\\':
			i++ // Skip the escaped character
		case value[i] == quote:
			return i
		}
	}
	return -1
}

// loadEnvFile loads a single env file, parsing variable expansions
func loadEnvFile(filePath string) error {
	return loadEnvFilePreserving(filePath, preservedVariables())
}

// loadEnvFilePreserving loads a single env file, parsing variable expansions.
// It never sets EnvPreserve itself or a variable in preserved, and records
// every variable it sets for LoadedFrom.
func loadEnvFilePreserving(filePath string, preserved map[string]bool) error {
	// #nosec G304 - filePath is constructed from known safe directories and env file names
	file, err := os.Open(filePath)
	if err != nil {
		return err // File doesn't exist or can't be read
	}
	defer func() {
		if cerr := file.Close(); cerr != nil {
			// Log close error but don't fail the operation
			_ = cerr
		}
	}()

	// Store loaded variables for expansion
	loaded := make(map[string]string)

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Parse KEY=VALUE format
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}

		key := strings.TrimSpace(parts[0])

		// Strip optional "export " prefix
		key = strings.TrimPrefix(key, "export ")
		key = strings.TrimSpace(key)

		// Skip empty keys after prefix stripping
		if key == "" {
			continue
		}

		// The preserve list comes only from the process environment, and a
		// preserved variable keeps its value; later expansions in this file
		// then read the process value too.
		if skipFileKey(runtime.GOOS, preserved, key) {
			continue
		}

		// Process value: handle quotes and inline comments
		value, expand := processValue(parts[1])

		// Expand variables in value (e.g., ${VAR} or $VAR) unless it is single-quoted
		if expand {
			value = expandVariables(value, loaded)
		}

		// Store in our local map for future expansions
		loaded[key] = value

		// Set environment variable (later files override earlier ones)
		if err := os.Setenv(key, value); err != nil {
			// Continue on error but could log if needed
			_ = err
			continue
		}
		recordFileSource(key, filePath)
	}

	return scanner.Err()
}

// expandVariables expands ${VAR} and $VAR references in a value.
//
// Each ${VAR} reference is replaced with the variable's value, looked up first in
// localVars and then in the process environment; an unset variable expands to an
// empty string. Substituted text is never expanded again, so a value holding a
// literal reference (such as one loaded from a single-quoted value) stays literal
// and a self-reference cannot loop forever. The bare $VAR form applies when the
// value, after ${VAR} expansion, starts with "$" and has no spaces, provided no
// ${VAR} reference inserted any text; the rest of the value is then taken as the
// variable name. So ${UNSET}$HOME expands HOME, while a $ that came from a
// substituted value is kept. A "$" anywhere else is kept.
func expandVariables(value string, localVars map[string]string) string {
	// Handle ${VAR} format, resuming the scan after each substitution
	inserted := false
	for pos := 0; ; {
		start := strings.Index(value[pos:], "${")
		if start == -1 {
			break
		}
		start += pos
		end := strings.Index(value[start:], "}")
		if end == -1 {
			break
		}
		end += start

		varName := value[start+2 : end]
		var replacement string

		// Check local vars first, then environment
		if localValue, exists := localVars[varName]; exists {
			replacement = localValue
		} else {
			replacement = os.Getenv(varName)
		}

		value = value[:start] + replacement + value[end+1:]
		pos = start + len(replacement)
		inserted = inserted || replacement != ""
	}

	// Handle $VAR format (simpler case), only when the value holds no substituted text
	if !inserted && strings.HasPrefix(value, "$") && !strings.Contains(value, " ") {
		varName := value[1:]
		if localValue, exists := localVars[varName]; exists {
			return localValue
		}
		return os.Getenv(varName)
	}

	return value
}

// LoadStartupEnv is a convenience function for loading env files at application startup.
// It looks for env files in the current directory and up to three parent directories,
// loading the farthest directory first so that the nearest directory's values win: a
// repository's own env files override those of any directory above it.
func LoadStartupEnv() error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	// Try current directory and up to 3 parent directories
	searchPaths := []string{cwd}
	currentPath := cwd
	for i := 0; i < 3; i++ {
		parentPath := filepath.Dir(currentPath)
		if parentPath == currentPath {
			break // Reached root
		}
		searchPaths = append(searchPaths, parentPath)
		currentPath = parentPath
	}

	// LoadEnvFiles lets later paths override earlier ones, so pass the farthest first
	slices.Reverse(searchPaths)

	return LoadEnvFiles(searchPaths...)
}
