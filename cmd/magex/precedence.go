package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/mrz1836/mage-x/pkg/common/env"
	"github.com/mrz1836/mage-x/pkg/mage/registry"
)

// EnvPreferBuiltins names the environment variable that, when true, makes magex
// run its built-in command even when the repository's magefile defines a target
// of the same name. It restores the precedence magex used before repo targets
// could override built-in commands.
const EnvPreferBuiltins = "MAGE_X_PREFER_BUILTINS"

const (
	// mageInstallHint tells the user how to install mage, which runs repo targets.
	mageInstallHint = "go install github.com/magefile/mage@latest"
	// goInstallHint tells the user how to install the Go toolchain mage compiles magefiles with.
	goInstallHint = "https://go.dev/doc/install"
)

// ErrMageNotFound is returned when a repo target overrides a built-in command
// but the mage binary needed to run it is not on PATH.
var ErrMageNotFound = errors.New("mage is not installed (not found on PATH)")

// overrideTool is a program that running a repo target in place of a built-in
// command needs on PATH.
type overrideTool struct {
	name    string // executable looked up on PATH
	missing error  // sentinel error reported when it is not found
	install string // how to install it
}

// overrideTools lists what running a repo target needs: mage, which builds and
// runs the magefile, and the go toolchain mage compiles it with. Delegation
// falls back to `go run` without mage, but that cannot run a standard magefile,
// which has no main function, so an override requires mage itself.
func overrideTools() []overrideTool {
	return []overrideTool{
		{name: "mage", missing: ErrMageNotFound, install: mageInstallHint},
		{name: "go", missing: ErrGoCommandNotFound, install: goInstallHint},
	}
}

// preferBuiltins reports whether MAGE_X_PREFER_BUILTINS asks magex to run its
// built-in commands ahead of repo targets. It accepts the spellings
// env.ParseBool recognizes (true/1/yes/on, false/0/no/off); an unset, empty, or
// unrecognized value keeps the default, where repo targets win.
func preferBuiltins() bool {
	prefer, ok := env.ParseBool(EnvPreferBuiltins)
	return ok && prefer
}

// isBuiltin reports whether magex handles name itself: as a registered command,
// one of its aliases, or a namespace whose help magex shows.
func isBuiltin(reg *registry.Registry, name string) bool {
	if _, ok := reg.Get(name); ok {
		return true
	}
	return isNamespace(reg, name)
}

// overridesBuiltin reports whether a repo target runs in place of the built-in
// command named command, which normalizeCommandName has already normalized.
//
// A repo target overrides a built-in when all of these hold:
//   - MAGE_X_PREFER_BUILTINS is not true
//   - command is a built-in command, alias, or namespace
//   - the repository has a magefile.go or magefiles/ directory
//   - discovery found a target whose normalized name equals command, such as
//     Deps.Update for deps:update or a top-level Generate for generate
//
// Notes:
//   - The lookup reads the index discovery built when run started, by parsing
//     the magefile without compiling it, so it adds no discovery pass.
//   - A repository without a magefile pays for one environment lookup, one
//     registry lookup, and the stat calls of HasMagefile.
//   - Commands that are not built-ins are left to handleCommandError, which
//     already delegates them to the repo when no built-in exists.
func overridesBuiltin(reg *registry.Registry, discovery *CommandDiscovery, command string) bool {
	if preferBuiltins() || !isBuiltin(reg, command) || !HasMagefile() {
		return false
	}
	_, found := discovery.GetCommand(command)
	return found
}

// overriddenBuiltins returns, sorted, the names of the built-in commands that
// the repo targets in customCommands override, or nil when
// MAGE_X_PREFER_BUILTINS is true.
func overriddenBuiltins(reg *registry.Registry, customCommands []DiscoveredCommand) []string {
	if preferBuiltins() {
		return nil
	}
	names := make([]string, 0, len(customCommands))
	for _, cmd := range customCommands {
		if isBuiltin(reg, cmd.Name) {
			names = append(names, cmd.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	return names
}

// overrideWarning returns the line that says a repo target runs in place of the
// built-in command named command, and how to run the built-in instead.
func overrideWarning(command string) string {
	return fmt.Sprintf("⚠️  magex: repo target %q overrides the built-in command (set %s=true to run the built-in)",
		command, EnvPreferBuiltins)
}

// checkOverrideTools verifies that every tool needed to run the repo target
// overriding the built-in command named command is on PATH.
//
// Parameters:
// - command: the normalized command name, used in the error message
// - lookPath: finds an executable on PATH; exec.LookPath outside tests
//
// Returns:
//   - nil when every tool is found, otherwise an error wrapping the missing
//     tool's sentinel (ErrMageNotFound or ErrGoCommandNotFound) that says how to
//     install it and how to run the built-in instead
func checkOverrideTools(command string, lookPath func(file string) (string, error)) error {
	for _, tool := range overrideTools() {
		if _, err := lookPath(tool.name); err != nil {
			return fmt.Errorf("repo target %q overrides the built-in command but cannot run: %w\n"+
				"   Install %s: %s\n"+
				"   Or run the built-in instead: %s=true magex %s",
				command, tool.missing, tool.name, tool.install, EnvPreferBuiltins, command)
		}
	}
	return nil
}

// runRepoOverride runs the repo target that overrides the built-in command
// named command, and returns the exit code.
//
// This function performs the following steps:
//   - Checks that mage and go are on PATH, failing with an actionable error if not
//   - Prints the override warning as one line on stderr, keeping stdout clean
//   - Delegates to the repo target through tryCustomCommand, with -t and the arguments
//
// Notes:
//   - It never falls back to the built-in: a repo target that cannot run fails,
//     and the error says how to choose the built-in instead.
func runRepoOverride(ctx context.Context, command string, commandArgs []string, discovery *CommandDiscovery, timeout time.Duration) int {
	if err := checkOverrideTools(command, exec.LookPath); err != nil {
		fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		return 1
	}
	fmt.Fprintln(os.Stderr, overrideWarning(command))

	exitCode, err := tryCustomCommand(ctx, command, commandArgs, discovery, timeout)
	return customCommandExitCode(exitCode, err)
}

// printOverriddenBuiltins ends a command listing by naming the built-in
// commands that repo targets override, so the listing doesn't suggest the
// built-in runs. It prints nothing when no built-in is overridden.
func printOverriddenBuiltins(reg *registry.Registry, customCommands []DiscoveredCommand) {
	names := overriddenBuiltins(reg, customCommands)
	if len(names) == 0 {
		return
	}
	fmt.Printf("\n⚠️  Repo targets override these built-in commands: %s\n", strings.Join(names, ", "))
	fmt.Printf("   Set %s=true to run the built-ins instead\n", EnvPreferBuiltins)
}

// showHelp displays the unified help for name, or the general help when name
// is empty, and adds the override warning when a repo target runs in place of
// the built-in command the help describes.
func showHelp(reg *registry.Registry, discovery *CommandDiscovery, name string) {
	showUnifiedHelp(name)
	if name == "" {
		return
	}
	if command := normalizeCommandName(name); overridesBuiltin(reg, discovery, command) {
		fmt.Printf("\n%s\n", overrideWarning(command))
	}
}
