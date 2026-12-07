package mage

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
)

const (
	// magexCommandName is the name of the magex binary and the command name
	// that settings use to ask for it.
	magexCommandName = "magex"

	// magexMainPackage is the main package path recorded in the build info of
	// every magex binary, whether built by goreleaser, go install, or go build.
	magexMainPackage = "github.com/mrz1836/mage-x/cmd/magex"
)

// errMagexNotFound is returned when no magex binary can be found to run.
var errMagexNotFound = errors.New("magex executable not found")

// magexExecutable returns the magex binary to start as a child process.
//
// This function performs the following steps:
// - Returns the running executable when its build info names magex's main
// package, so the parent and the child are the same magex version
// - Otherwise looks magex up on PATH. That covers a compiled magefile or any
// other program that uses this package as a library: its executable does not
// understand magex commands, so it must not be started in magex's place
//
// Returns:
// - The path of the magex binary
// - An error wrapping errMagexNotFound when the running program is not magex
// (or cannot be located) and magex is not on PATH
func magexExecutable() (string, error) {
	return findMagexExecutable(debug.ReadBuildInfo, os.Executable, exec.LookPath)
}

// findMagexExecutable implements magexExecutable with its dependencies.
func findMagexExecutable(
	buildInfo func() (*debug.BuildInfo, bool),
	executable func() (string, error),
	lookPath func(string) (string, error),
) (string, error) {
	reason := "the running program is not magex"
	if info, ok := buildInfo(); ok && info.Path == magexMainPackage {
		exe, err := executable()
		if err == nil {
			return filepath.Clean(exe), nil
		}
		reason = fmt.Sprintf("the running magex binary cannot be located (%v)", err)
	}

	path, err := lookPath(magexCommandName)
	if err != nil {
		return "", fmt.Errorf("%w: %s, and magex is not on PATH: %w", errMagexNotFound, reason, err)
	}
	return path, nil
}
