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

	"github.com/magefile/mage/mg"

	"github.com/mrz1836/mage-x/pkg/common/env"
	"github.com/mrz1836/mage-x/pkg/mage/registry"
)

// EnvPreferBuiltins names the environment variable that, when true, makes magex
// run its built-in command even when the repository's magefile defines a target
// of the same name. It restores the precedence magex used before repo targets
// could override built-in commands.
const EnvPreferBuiltins = "MAGE_X_PREFER_BUILTINS"

// EnvRepoTargetActive names the environment variable through which magex tells
// the processes a repo target starts which built-in commands that target
// overrides: a comma-separated list of the commands' normalized names, the
// names of commands overridden by ancestor targets first.
//
// A magex started inside such a target runs the built-in for a command on the
// list instead of delegating to the repo target again, so a target can wrap
// the built-in it overrides by calling `magex <same command>` without
// recursing. Other commands still follow the normal precedence.
//
// magex reads it once at startup, before loading env files, and sets it only
// in the environment of the mage process it delegates to, so env files can
// neither set nor clear it.
const EnvRepoTargetActive = "MAGEX_REPO_TARGET_ACTIVE"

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
// command needs.
type overrideTool struct {
	name    string // executable to look up: a name on PATH, or a path
	missing error  // sentinel error reported when it is not found
	install string // how to install it
}

// overrideTools lists what running a repo target needs: mage, which builds and
// runs the magefile, and the go command mage compiles it with, which is the
// one MAGEFILE_GOCMD names when it is set, as mage reads it (mg.GoCmd).
//
// Delegation falls back to `go run` without mage, but that cannot run a
// standard magefile, which has no main function, so an override requires mage
// itself.
func overrideTools() []overrideTool {
	goTool := overrideTool{name: mg.GoCmd(), missing: ErrGoCommandNotFound, install: goInstallHint}
	if os.Getenv(mg.GoCmdEnv) != "" {
		goTool.install = fmt.Sprintf("%s, or point %s at an installed go", goInstallHint, mg.GoCmdEnv)
	}
	return []overrideTool{
		{name: "mage", missing: ErrMageNotFound, install: mageInstallHint},
		goTool,
	}
}

// runningRepoTargets holds the names of the built-in commands whose overriding
// repo targets are running in ancestor magex processes, as EnvRepoTargetActive
// passes them down.
type runningRepoTargets []string

// inheritedRepoTargets returns the running repo targets EnvRepoTargetActive
// names in the environment magex started with. run calls it before loading env
// files, which would otherwise be able to set or clear the variable.
func inheritedRepoTargets() runningRepoTargets {
	return parseRunningRepoTargets(os.Getenv(EnvRepoTargetActive))
}

// parseRunningRepoTargets parses an EnvRepoTargetActive value: comma-separated
// names, matched case-insensitively, with blanks and repeats dropped.
func parseRunningRepoTargets(value string) runningRepoTargets {
	var names runningRepoTargets
	for _, name := range strings.Split(value, ",") {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// covers reports whether a running repo target overrides the built-in command
// with any of names.
func (r runningRepoTargets) covers(names []string) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		return slices.Contains(r, name)
	})
}

// with returns the EnvRepoTargetActive value for the processes of a repo target
// that overrides the built-in command with names: r, then those of names it
// lacks.
func (r runningRepoTargets) with(names []string) string {
	all := slices.Clone(r)
	for _, name := range names {
		if !slices.Contains(all, name) {
			all = append(all, name)
		}
	}
	return strings.Join(all, ",")
}

// verboseOutput reports whether -v or MAGEX_VERBOSE / MAGE_X_VERBOSE asks for
// verbose output.
func verboseOutput() bool {
	magexVerbose, _ := env.ParseBool("MAGEX_VERBOSE")
	mageXVerbose, _ := env.ParseBool("MAGE_X_VERBOSE")
	return magexVerbose || mageXVerbose
}

// noteRunningRepoTarget says on stderr, in verbose mode, that the built-in
// command named command runs because a repo target overriding it is running,
// and has called magex to run the built-in it wraps.
func noteRunningRepoTarget(reg *registry.Registry, running runningRepoTargets, command string) {
	if verboseOutput() && running.covers(builtinNames(reg, command)) {
		fmt.Fprintf(os.Stderr, "magex: running the built-in %q for the repo target that overrides it (%s)\n",
			command, EnvRepoTargetActive)
	}
}

// noteMagefileNotMain says on stderr, in verbose mode, that the magefiles
// aren't in package main, so mage can't run their targets and none overrides a
// built-in. Without -v it stays quiet, as magex did before repo targets could
// override built-ins.
func noteMagefileNotMain(discovery *CommandDiscovery) {
	if discovery.notMain != nil && verboseOutput() {
		fmt.Fprintf(os.Stderr, "magex: magefile package is %q, not \"main\"; mage cannot run its targets, so built-ins run\n",
			discovery.notMain.Package)
	}
}

// printMagefileNotMain ends a command listing with a notice that the
// repository's custom targets can't run, when its magefiles aren't in package
// main. It prints nothing otherwise.
func printMagefileNotMain(discovery *CommandDiscovery) {
	if discovery.notMain == nil {
		return
	}
	fmt.Printf("\n⚠️  Custom targets can't run: %s declares package %q, but mage builds magefiles only in package main\n",
		discovery.notMain.File, discovery.notMain.Package)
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
	return builtinNames(reg, name) != nil
}

// builtinNames returns every name of the built-in command or namespace that
// name refers to, name itself first, so that all spellings of one command can
// be matched: for each registered command name resolves to, its full name and
// its aliases. name can resolve to two commands, as "build" does: Get returns
// the top-level build command, which shadows "build" as an alias of
// build:default. Returns nil when name is not a built-in.
func builtinNames(reg *registry.Registry, name string) []string {
	names := []string{name}
	add := func(n string) {
		if n = strings.ToLower(n); !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	addCommand := func(cmd *registry.Command) {
		add(cmd.FullName())
		for _, alias := range cmd.Aliases {
			add(alias)
		}
	}

	cmd, isCommand := reg.Get(name)
	if isCommand {
		addCommand(cmd)
	}
	if target, isAlias := reg.AliasTarget(name); isAlias {
		if aliased, ok := reg.Get(target); ok {
			addCommand(aliased)
		}
	}
	if !isCommand && !isNamespace(reg, name) {
		return nil
	}
	return names
}

// repoOverride returns the repo target that runs in place of the built-in
// command named command, which normalizeCommandName has already normalized.
//
// A repo target overrides a built-in when all of these hold:
//   - MAGE_X_PREFER_BUILTINS is not true
//   - command is a built-in command, alias, or namespace
//   - no repo target overriding that built-in is already running in an
//     ancestor magex (running, from EnvRepoTargetActive), so a target that
//     calls `magex <same command>` gets the built-in instead of itself
//   - the repository has a magefile.go or magefiles/ directory
//   - discovery found a target whose normalized name is a name of that
//     built-in (see builtinNames): command itself first, then full names and
//     aliases, so `magex build` and `magex build:default` both run a repo
//     Build.Default, and both run a top-level Build target
//
// Notes:
//   - The lookup reads the index discovery built when run started, by parsing
//     the files mage would build without compiling them, so it adds no
//     discovery pass.
//   - A repository without a magefile pays for one environment lookup, one
//     registry lookup, and the stat calls of HasMagefile.
//   - Commands that are not built-ins are left to handleCommandError, which
//     already delegates them to the repo when no built-in exists.
func repoOverride(reg *registry.Registry, discovery *CommandDiscovery, running runningRepoTargets, command string) (*DiscoveredCommand, bool) {
	if preferBuiltins() {
		return nil, false
	}
	names := builtinNames(reg, command)
	if names == nil || running.covers(names) || !HasMagefile() {
		return nil, false
	}
	for _, name := range names {
		if target, found := discovery.GetCommand(name); found {
			return target, true
		}
	}
	return nil, false
}

// overriddenBuiltins returns, sorted, the names of the repo targets in
// customCommands that override a built-in command, or nil when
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

// overrideWarning returns the line that says the repo target named target runs
// in place of a built-in command, and how to run the built-in instead.
func overrideWarning(target string) string {
	return fmt.Sprintf("⚠️  magex: repo target %q overrides the built-in command (set %s=true to run the built-in)",
		target, EnvPreferBuiltins)
}

// preferBuiltinsHint tells the user how to run the built-in command named
// command instead of the repo target. Env files magex loads override the
// process environment, so setting the variable in one always works, while
// prefixing the command works only when no env file sets it. 90-project.env
// comes first because it applies in CI too: magex skips 99-local.env when
// CI=true, and reads .env only in a repository without .github/env/.
func preferBuiltinsHint(command string) string {
	return fmt.Sprintf("Or run the built-in instead: set %[1]s=true in .github/env/90-project.env"+
		" (.github/env/99-local.env for this machine only, skipped in CI; .env in a repository without .github/env/);\n"+
		"   prefixing the command (%[1]s=true magex %[2]s) works only when no env file sets %[1]s",
		EnvPreferBuiltins, command)
}

// checkOverrideTools verifies that every tool needed to run the repo target
// named target, which overrides the built-in command of that name, can be
// found.
//
// Parameters:
// - target: the repo target's normalized name, used in the error message
// - lookPath: finds an executable on PATH, or checks a path; exec.LookPath outside tests
//
// Returns:
//   - nil when every tool is found, otherwise an error wrapping the missing
//     tool's sentinel (ErrMageNotFound or ErrGoCommandNotFound) that says how to
//     install it and how to run the built-in instead
func checkOverrideTools(target string, lookPath func(file string) (string, error)) error {
	for _, tool := range overrideTools() {
		if _, err := lookPath(tool.name); err != nil {
			return fmt.Errorf("repo target %q overrides the built-in command but cannot run: %w\n"+
				"   Install %s: %s\n"+
				"   %s",
				target, tool.missing, tool.name, tool.install, preferBuiltinsHint(target))
		}
	}
	return nil
}

// runRepoOverride runs target, a repo target that overrides a built-in
// command, and returns the exit code.
//
// This function performs the following steps:
//   - Checks that mage and the go command are available, failing with an actionable error if not
//   - Prints the override warning as one line on stderr, keeping stdout clean
//   - Delegates to the repo target through tryCustomCommand, with -t and the
//     arguments, setting EnvRepoTargetActive to active for the mage process
//
// Parameters:
// - active: the EnvRepoTargetActive value for the target's processes, naming the overridden built-in
//
// Notes:
//   - It never falls back to the built-in: a repo target that cannot run fails,
//     and the error says how to choose the built-in instead.
func runRepoOverride(ctx context.Context, target *DiscoveredCommand, active string, commandArgs []string, discovery *CommandDiscovery, timeout time.Duration) int {
	if err := checkOverrideTools(target.Name, exec.LookPath); err != nil {
		fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		return 1
	}
	fmt.Fprintln(os.Stderr, overrideWarning(target.Name))

	// A magex the target starts then runs the built-in for this command
	ctx = withDelegateEnv(ctx, EnvRepoTargetActive+"="+active)
	exitCode, err := tryCustomCommand(ctx, target.Name, commandArgs, discovery, timeout)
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
// is empty. When a repo target runs in place of the built-in command the help
// describes, it first says so, and that the built-in help below won't run.
func showHelp(reg *registry.Registry, discovery *CommandDiscovery, running runningRepoTargets, name string) {
	if name != "" {
		if target, overridden := repoOverride(reg, discovery, running, normalizeCommandName(name)); overridden {
			fmt.Printf("%s\n", overrideWarning(target.Name))
			runs := "   magex runs the repo target " + target.OriginalName
			if target.Description != "" {
				runs += ": " + target.Description
			}
			fmt.Printf("%s\n", runs)
			fmt.Printf("   The help below describes the built-in command, which does not run while the repo target overrides it.\n")
		}
	}
	showUnifiedHelp(name)
}
