// magex is a drop-in replacement for mage that includes all MAGE-X commands built-in
// Users can run MAGE-X commands without any magefile.go, achieving true "Write Once, Mage Everywhere"
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/mrz1836/mage-x/pkg/common/env"
	"github.com/mrz1836/mage-x/pkg/common/fileops"
	"github.com/mrz1836/mage-x/pkg/mage"
	"github.com/mrz1836/mage-x/pkg/mage/embed"
	"github.com/mrz1836/mage-x/pkg/mage/registry"
	"github.com/mrz1836/mage-x/pkg/mage/runtimectx"
	"github.com/mrz1836/mage-x/pkg/utils"
)

const banner = `
███╗   ███╗ █████╗  ██████╗ ███████╗      ██╗  ██╗
████╗ ████║██╔══██╗██╔════╝ ██╔════╝      ╚██╗██╔╝
██╔████╔██║███████║██║  ███╗█████╗  █████╗ ╚███╔╝
██║╚██╔╝██║██╔══██║██║   ██║██╔══╝  ╚════╝ ██╔██╗
██║ ╚═╝ ██║██║  ██║╚██████╔╝███████╗      ██╔╝ ██╗
╚═╝     ╚═╝╚═╝  ╚═╝ ╚═════╝ ╚══════╝      ╚═╝  ╚═╝
   🪄 MAGE-X - Write Once, Mage Everywhere
`

const (
	noDescription  = "No description available"
	trueValue      = "true"
	maxSuggestions = 5 // Maximum number of command suggestions to show

	// updateCheckWaitTimeout is the maximum time to wait for the background update check
	// before completing the CLI. Chosen to be short enough to not noticeably delay the CLI
	// but long enough for most network responses to complete.
	updateCheckWaitTimeout = 500 * time.Millisecond
)

// BuildInfo contains version and build information
type BuildInfo struct {
	Version   string
	Commit    string
	BuildDate string
	BuildTime string
}

// Build-time variables populated via ldflags during build
// These are intentionally left as simple strings for ldflags injection
//
//nolint:gochecknoglobals // Required for ldflags injection
var (
	version   = "dev"
	commit    = "unknown"
	buildDate = "unknown"
	buildTime = "unknown"
)

// getBuildInfo returns the build information struct.
//
// Version is resolved via mage.ResolveVersion so both supported install methods
// report correctly: a goreleaser binary uses its ldflags stamp, a `go install`
// build reports its module version (from build info), and a local build is
// "dev". Commit/BuildDate/BuildTime come straight from ldflags.
func getBuildInfo() BuildInfo {
	return BuildInfo{
		Version:   mage.ResolveVersion(version),
		Commit:    commit,
		BuildDate: buildDate,
		BuildTime: buildTime,
	}
}

// isValidBuildValue checks if a build value has been properly injected via ldflags
// Returns false for empty strings or default "unknown" values
func isValidBuildValue(value string) bool {
	return value != "" && value != "unknown"
}

// ErrMagefileExists is returned when trying to initialize a magefile that already exists
var (
	ErrMagefileExists = errors.New("magefile.go already exists")
)

// Flags holds all command line flags
type Flags struct {
	Clean     *bool
	Compile   *string
	Debug     *bool
	Force     *bool
	Help      *bool
	HelpLong  *bool
	Init      *bool
	List      *bool
	ListLong  *bool
	Namespace *bool
	Search    *string
	Timeout   *string
	Verbose   *bool
	Version   *bool
}

// initFlags initializes all command line flags
func initFlags() *Flags {
	return &Flags{
		Clean:     flag.Bool("clean", false, "clean MAGE-X cache and temporary files"),
		Compile:   flag.String("compile", "", "compile a magefile for use with mage"),
		Debug:     flag.Bool("debug", false, "enable debug output"),
		Force:     flag.Bool("f", false, "force operation"),
		Help:      flag.Bool("h", false, "show help"),
		HelpLong:  flag.Bool("help", false, "show help"),
		Init:      flag.Bool("init", false, "initialize a new magefile with MAGE-X imports"),
		List:      flag.Bool("l", false, "list available commands"),
		ListLong:  flag.Bool("list", false, "list available commands (verbose)"),
		Namespace: flag.Bool("n", false, "show commands organized by namespace"),
		Search:    flag.String("search", "", "search for commands"),
		Timeout:   flag.String("t", "", "timeout for command execution"),
		Verbose:   flag.Bool("v", false, "verbose output"),
		Version:   flag.Bool("version", false, "show version"),
	}
}

// tryCustomCommand attempts to execute a custom command via delegation.
// A timeout of 0 means no timeout — the command runs until completion or signal.
// Returns exit code and error (0 on success or command not found)
func tryCustomCommand(ctx context.Context, command string, commandArgs []string, discovery *CommandDiscovery, timeout time.Duration) (int, error) {
	// Check if we have a magefile with this command
	if !HasMagefile() {
		return 0, nil
	}

	// Check if this is a discovered custom command and get the original name
	originalCommand := command
	if discoveredCmd, found := discovery.GetCommand(command); found {
		// Use the case-preserved original name for mage execution
		originalCommand = discoveredCmd.OriginalName
	}

	result := DelegateToMageWithTimeout(ctx, originalCommand, timeout, commandArgs...)
	if result.Err != nil {
		return result.ExitCode, result.Err
	}
	return 0, nil
}

// run executes the main application logic and returns an exit code
// The context is used for graceful shutdown handling
func run(ctx context.Context, args []string) int {
	// Create a new FlagSet for this run to avoid conflicts in tests
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)

	// Initialize flags on the new FlagSet
	flags := &Flags{
		Clean:     fs.Bool("clean", false, "clean MAGE-X cache and temporary files"),
		Compile:   fs.String("compile", "", "compile a magefile for use with mage"),
		Debug:     fs.Bool("debug", false, "enable debug output"),
		Force:     fs.Bool("f", false, "force operation"),
		Help:      fs.Bool("h", false, "show help"),
		HelpLong:  fs.Bool("help", false, "show help"),
		Init:      fs.Bool("init", false, "initialize a new magefile with MAGE-X imports"),
		List:      fs.Bool("l", false, "list available commands"),
		ListLong:  fs.Bool("list", false, "list available commands (verbose)"),
		Namespace: fs.Bool("n", false, "show commands organized by namespace"),
		Search:    fs.String("search", "", "search for commands"),
		Timeout:   fs.String("t", "", "timeout for command execution"),
		Verbose:   fs.Bool("v", false, "verbose output"),
		Version:   fs.Bool("version", false, "show version"),
	}

	// Custom usage function
	fs.Usage = showUsage

	// Parse command line arguments
	if err := fs.Parse(args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "Error parsing flags: %v\n", err)
		return 1
	}

	// Read which overriding repo targets are running in ancestor magex
	// processes before env files load, so they can neither set nor clear it
	running := inheritedRepoTargets()

	// Load environment variables from .env files (early startup hook)
	// This loads .github/.env.base and other env files before tool version checks
	if err := env.LoadStartupEnv(); err != nil && *flags.Debug {
		fmt.Printf("Debug: Could not load env files: %v\n", err)
	}

	// Set environment variables based on flags (ignore errors as these are non-critical)
	if *flags.Verbose {
		if err := os.Setenv("MAGEX_VERBOSE", trueValue); err != nil {
			fmt.Printf("Warning: Could not set MAGEX_VERBOSE: %v\n", err)
		}
		if err := os.Setenv("MAGE_X_VERBOSE", "1"); err != nil {
			fmt.Printf("Warning: Could not set MAGE_X_VERBOSE: %v\n", err)
		}
	}
	if *flags.Debug {
		if err := os.Setenv("MAGEX_DEBUG", "true"); err != nil {
			fmt.Printf("Warning: Could not set MAGEX_DEBUG: %v\n", err)
		}
		if err := os.Setenv("MAGE_X_DEBUG", "1"); err != nil {
			fmt.Printf("Warning: Could not set MAGE_X_DEBUG: %v\n", err)
		}
	}

	// Register the binary's resolved version with the mage package so the
	// update surface and passive banner report it correctly. ResolveVersion
	// makes a `go install`ed binary aware of its module version and falls back
	// to "dev" for a local build.
	mage.RegisterBinaryVersion(getBuildInfo().Version)

	// Start background update check (non-blocking)
	// This runs in a goroutine and checks for new versions of MAGE-X
	updateResultChan := mage.StartBackgroundUpdateCheck(ctx)

	// Initialize the command registry early (needed for help)
	reg := registry.Global()
	embed.RegisterAll(reg)

	// Initialize command discovery for custom commands
	discovery := NewCommandDiscovery(reg)
	discovery.running = running
	// Always try to discover commands early, regardless of verbose mode
	// This ensures custom commands are available for listing and execution
	if err := discovery.Discover(); err != nil {
		// Always warn about discovery issues so users know why their commands may not work
		fmt.Fprintf(os.Stderr, "Warning: failed to discover custom commands: %v\n", err)
		if *flags.Debug {
			fmt.Fprintf(os.Stderr, "  This may affect custom command availability from magefile.go or magefiles/\n")
		}
		// Continue even if discovery fails - we can still run built-in commands
	}
	noteMagefileNotMain(discovery)

	// Get arguments early for help processing
	cmdArgs := fs.Args()

	// Handle special flags
	if *flags.Version {
		showVersion()
		return 0
	}

	// Handle help - support both general and command-specific help
	if *flags.Help || *flags.HelpLong {
		if len(cmdArgs) > 0 {
			// Command-specific help: magex -h build
			showHelp(reg, discovery, running, cmdArgs[0])
		} else {
			// General help: magex -h
			showUnifiedHelp("")
		}
		return 0
	}

	// Handle help command: magex help [command]
	if len(cmdArgs) > 0 && cmdArgs[0] == "help" {
		if len(cmdArgs) > 1 {
			showHelp(reg, discovery, running, cmdArgs[1])
		} else {
			showUnifiedHelp("")
		}
		return 0
	}

	if *flags.Init {
		if err := initMagefile(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		return 0
	}

	if *flags.Clean {
		cleanCache()
		return 0
	}

	// Handle list commands
	if *flags.List || *flags.ListLong {
		if *flags.Namespace {
			listByNamespace(reg, discovery)
		} else {
			listCommands(reg, discovery, *flags.ListLong)
		}
		return 0
	}

	// Handle search
	if *flags.Search != "" {
		searchCommands(reg, discovery, *flags.Search)
		return 0
	}

	// Handle namespace listing
	if *flags.Namespace {
		listByNamespace(reg, discovery)
		return 0
	}

	// Handle compilation request
	if *flags.Compile != "" {
		compileForMage(*flags.Compile)
		return 0
	}

	// Process command execution (cmdArgs already defined above)
	if len(cmdArgs) == 0 {
		// No command specified, show available commands
		fmt.Print(banner)
		utils.Println("\n📋 Available Commands (run 'magex -l' for full list):")
		showQuickList(reg, discovery)
		utils.Println("\n💡 Run 'magex <command>' to execute a command")
		utils.Println("   Run 'magex -h' for help")
		return 0
	}

	// Execute the command
	command := cmdArgs[0]
	commandArgs := cmdArgs[1:]

	// Convert mage-style namespace:method to our format
	command = normalizeCommandName(command)

	// Intercept `-h` / `--help` after a command name so agents who try the
	// GNU-style `magex test:run --help` see the help page instead of
	// accidentally executing the command (which silently ignored unknown args).
	if hasHelpFlag(commandArgs) {
		showHelp(reg, discovery, running, command)
		return 0
	}

	// Check for cancellation before executing command
	if ctx.Err() != nil {
		fmt.Fprintln(os.Stderr, "Operation canceled")
		return 130 // Standard exit code for SIGINT
	}

	// Show banner in verbose mode
	if *flags.Verbose {
		fmt.Print(banner)
	}

	var exitCode int
	// Parse -t flag into a duration for custom command timeout
	var delegateTimeout time.Duration
	if flags.Timeout != nil && *flags.Timeout != "" {
		var parseErr error
		delegateTimeout, parseErr = time.ParseDuration(*flags.Timeout)
		if parseErr != nil {
			fmt.Fprintf(os.Stderr, "❌ Error: invalid timeout %q: %v\n", *flags.Timeout, parseErr)
			return 1
		}
	}

	// A repo target with the same name as a built-in command runs in its place,
	// unless MAGE_X_PREFER_BUILTINS=true or that target is the one calling
	// magex now. Otherwise the built-in runs, and a command magex doesn't know
	// falls through to the repo's magefile.
	if target, overridden := repoOverride(reg, discovery, running, command); overridden {
		active := running.with(builtinNames(reg, command))
		exitCode = runRepoOverride(ctx, target, active, commandArgs, discovery, delegateTimeout)
	} else {
		noteRunningRepoTarget(reg, running, command)
		if err := reg.Execute(command, commandArgs...); err != nil {
			exitCode = handleCommandError(ctx, reg, command, commandArgs, discovery, delegateTimeout, err)
		}
	}

	// Check for update notification after command execution
	// Skip showing banner for update commands to avoid displaying stale data
	// right after the user just performed an update action. The cache is cleared
	// during an in-place/go-install update, so the next CLI invocation will show
	// correct data.
	if !strings.HasPrefix(command, "update:") && command != "update" && command != "upgrade" {
		// Wait briefly for the background check to complete
		select {
		case result := <-updateResultChan:
			if result != nil && result.UpdateAvailable {
				mage.ShowUpdateBanner(result)
			}
		case <-time.After(updateCheckWaitTimeout):
			// Update check didn't complete in time, skip notification
		}
	}

	return exitCode
}

// handleCommandError handles errors from command execution, including
// unknown commands which may be namespace names or custom magefile commands.
func handleCommandError(ctx context.Context, reg *registry.Registry, command string, commandArgs []string, discovery *CommandDiscovery, timeout time.Duration, err error) int {
	// Only try custom command if built-in command doesn't exist
	// Don't try custom commands when built-in command fails during execution
	if !errors.Is(err, registry.ErrUnknownCommand) {
		fmt.Fprintf(os.Stderr, "❌ Error: %v\n", err)
		return 1
	}

	// Check if command is a namespace name - show namespace help
	if isNamespace(reg, command) {
		showNamespaceHelp(reg, command)
		return 0
	}

	// Check if we have a magefile before trying custom command
	if !HasMagefile() {
		// No magefile and no built-in command - command not found
		fmt.Fprintf(os.Stderr, "❌ Error: %v\n", err)
		return 1
	}

	exitCode, customErr := tryCustomCommand(ctx, command, commandArgs, discovery, timeout)
	return customCommandExitCode(exitCode, customErr)
}

// customCommandExitCode reports the result of a delegated custom command: it
// prints err to stderr, unless the command was interrupted, and returns the
// command's exit code, which is 0 when err is nil.
func customCommandExitCode(exitCode int, err error) int {
	if err == nil {
		// tryCustomCommand only returns a nil error on success
		return 0
	}
	// An interrupted command isn't a failure: the cancel banner and the
	// command's own output already tell the user what happened
	if errors.Is(err, ErrCommandCanceled) && !errors.Is(err, ErrMagefileRestoreFailed) {
		return exitCode
	}
	fmt.Fprintf(os.Stderr, "❌ %v\n", err)
	return exitCode
}

// Signal-classification constants for cancelledBy. Translated to standard
// shell exit codes (128 + signal number) when main() returns.
const (
	cancelledByNone    int32 = 0
	cancelledBySIGINT  int32 = 1
	cancelledBySIGTERM int32 = 2

	exitCodeSIGINT  = 130 // 128 + 2 (SIGINT)
	exitCodeSIGTERM = 143 // 128 + 15 (SIGTERM)
)

// signalCancelError is the cause of the root context's cancellation when magex
// gets a signal. A delegated custom command reads it (see canceledBySignal) to
// tell a terminal's Ctrl-C, which has already reached every process in the
// foreground group, from a SIGTERM sent to magex alone.
type signalCancelError struct {
	sig os.Signal
}

// Error describes the signal that canceled the context.
func (e signalCancelError) Error() string {
	return "canceled by signal: " + e.sig.String()
}

// canceledBySignal reports whether ctx was canceled because magex got sig.
func canceledBySignal(ctx context.Context, sig os.Signal) bool {
	var cause signalCancelError
	return errors.As(context.Cause(ctx), &cause) && cause.sig == sig
}

// installSignalHandler wires sigCh to a goroutine that, on the first signal,
// prints a single banner and invokes cancel with a signalCancelError naming the
// signal; on a second signal, restores the OS default handler and calls
// exit(130) as a force-quit escape hatch.
//
// Extracted from main() for testability; the goroutine returns when sigCh is
// closed (test seam: signal.Stop closes nothing; tests close their own channel).
func installSignalHandler(sigCh <-chan os.Signal, cancelledBy *atomic.Int32, cancel context.CancelCauseFunc, exit func(int), stderr io.Writer) <-chan struct{} {
	done := make(chan struct{})
	var bannerOnce sync.Once
	go func() {
		defer close(done)
		first, ok := <-sigCh
		if !ok {
			return
		}
		if first == syscall.SIGTERM {
			cancelledBy.Store(cancelledBySIGTERM)
		} else {
			cancelledBy.Store(cancelledBySIGINT)
		}
		bannerOnce.Do(func() {
			_, _ = fmt.Fprintln(stderr, "\n⚠  Canceled by user (Ctrl+C) — stopping...") //nolint:errcheck // banner on shutdown path; nothing to do if write fails
		})
		cancel(signalCancelError{sig: first})

		// Second signal → force exit. Restore OS default so a third Ctrl+C
		// kills even if os.Exit itself is slow.
		if _, ok := <-sigCh; ok {
			signal.Reset(os.Interrupt, syscall.SIGTERM)
			_, _ = fmt.Fprintln(stderr, "⚠  Force exit.") //nolint:errcheck // force-exit banner; about to os.Exit
			exit(exitCodeSIGINT)
		}
	}()
	return done
}

// forceExitHooks holds cleanup that must happen even when a second signal
// force-exits magex: os.Exit skips deferred calls, so work a defer would
// normally finish, such as putting a renamed magefile.go back, registers here
// too. A hook may run at the same time as the defer it backs up, or after it,
// so it must be safe to run more than once. A nil *forceExitHooks ignores
// hooks, so code running without main's (tests, library use) needs no special
// case.
type forceExitHooks struct {
	mu     sync.Mutex
	nextID int
	hooks  map[int]func()
}

// add registers fn to run on a forced exit, and returns a function that
// unregisters it.
func (h *forceExitHooks) add(fn func()) (remove func()) {
	if h == nil {
		return func() {}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hooks == nil {
		h.hooks = make(map[int]func())
	}
	id := h.nextID
	h.nextID++
	h.hooks[id] = fn
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.hooks, id)
	}
}

// run calls the registered hooks, in no particular order.
func (h *forceExitHooks) run() {
	if h == nil {
		return
	}
	h.mu.Lock()
	hooks := make([]func(), 0, len(h.hooks))
	for _, fn := range h.hooks {
		hooks = append(hooks, fn)
	}
	h.mu.Unlock()
	for _, fn := range hooks {
		fn()
	}
}

// wrapExit returns an exit function that runs the hooks, then calls exit.
func (h *forceExitHooks) wrapExit(exit func(int)) func(int) {
	return func(code int) {
		h.run()
		exit(code)
	}
}

// forceExitHooksKey is the context key under which main stores its forceExitHooks.
type forceExitHooksKey struct{}

// withForceExitHooks returns a copy of ctx that carries h.
func withForceExitHooks(ctx context.Context, h *forceExitHooks) context.Context {
	return context.WithValue(ctx, forceExitHooksKey{}, h)
}

// forceExitHooksFrom returns the hooks ctx carries, or nil if it carries none.
func forceExitHooksFrom(ctx context.Context) *forceExitHooks {
	h, ok := ctx.Value(forceExitHooksKey{}).(*forceExitHooks)
	if !ok {
		return nil
	}
	return h
}

func main() {
	// The cause records which signal canceled the context, if one did
	rootCtx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	// Commands register cleanup that a forced exit must still do; they reach
	// these hooks through the context
	exitHooks := &forceExitHooks{}
	rootCtx = withForceExitHooks(rootCtx, exitHooks)
	runtimectx.SetRoot(rootCtx)

	// Buffered (size 2) so a fast double-tap is never dropped between
	// the first read and the second.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	var cancelledBy atomic.Int32
	_ = installSignalHandler(sigCh, &cancelledBy, cancel, exitHooks.wrapExit(os.Exit), os.Stderr)

	code := run(rootCtx, os.Args)

	// Override exit code only if we actually canceled — a command that
	// finished naturally before the signal keeps its real exit code.
	switch cancelledBy.Load() {
	case cancelledBySIGINT:
		code = exitCodeSIGINT
	case cancelledBySIGTERM:
		code = exitCodeSIGTERM
	}
	os.Exit(code)
}

// showUsage displays custom usage information
func showUsage() {
	// Use the unified help system for consistent output
	// Registry should already be initialized by main()
	showUnifiedHelp("")
}

// showVersion displays version information with awesome formatting
func showVersion() {
	// Show the banner first
	fmt.Print(banner)

	// Initialize registry to get command count
	reg := registry.Global()
	embed.RegisterAll(reg)
	metadata := reg.Metadata()

	// Get build information
	info := getBuildInfo()

	// Version header
	utils.Println("\nVersion Information")
	utils.Println(strings.Repeat("─", 50))

	// Core version info
	fmt.Printf("  Version:      %s\n", info.Version)

	// Build information if available (check if values were injected via ldflags)
	if isValidBuildValue(info.Commit) {
		// Show first 7 chars of commit like git does
		shortCommit := info.Commit
		if len(info.Commit) > 7 {
			shortCommit = info.Commit[:7]
		}
		fmt.Printf("  Commit:       %s\n", shortCommit)
	}

	if isValidBuildValue(info.BuildDate) {
		fmt.Printf("  Build Date:   %s\n", info.BuildDate)
	}

	if isValidBuildValue(info.BuildTime) {
		fmt.Printf("  Build Time:   %s\n", info.BuildTime)
	}

	// Platform information
	fmt.Printf("  Platform:     %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Printf("  Go Version:   %s\n", runtime.Version())

	// Capabilities
	utils.Println("\n Capabilities")
	utils.Println(strings.Repeat("─", 50))
	fmt.Printf("  Commands:     %d built-in commands\n", metadata.TotalCommands)
	fmt.Printf("  Namespaces:   %d specialized namespaces\n", metadata.TotalNamespaces)
	fmt.Printf("  AI Features:  %d commands across %d namespaces\n", metadata.AICommands, metadata.AINamespaces)

	// Quick start hint
	utils.Println("\n Quick Start")
	utils.Println(strings.Repeat("─", 50))
	utils.Println("  magex help       Show comprehensive help")
	utils.Println("  magex build      Build your project")
	utils.Println("  magex test       Run tests")

	// Footer
	utils.Println("\n Learn More")
	utils.Println(strings.Repeat("─", 50))
	utils.Println("  https://github.com/mrz1836/mage-x")
}

// showUnifiedHelp displays the comprehensive unified help system
func showUnifiedHelp(command string) {
	reg := registry.Global()
	embed.RegisterAll(reg)

	if command == "" {
		showGeneralHelp(reg)
	} else {
		showCommandHelp(reg, command)
	}
}

// showGeneralHelp displays the main help with all commands categorized
func showGeneralHelp(reg *registry.Registry) {
	// Show banner
	fmt.Print(banner)
	utils.Println("\n📚 Universal Build Automation for Go")

	// Show usage
	showUsageSection()

	// Show quick start
	showQuickStartSection()

	// Show options
	showOptionsSection()

	// Show categorized commands
	showCategorizedCommands(reg)

	// Show tips and footer
	showTipsAndFooter()
}

// showUsageSection displays usage information
func showUsageSection() {
	fmt.Printf("\n📋 Usage: magex [options] [command] [arguments...]\n")
	count := registry.Global().Metadata().TotalCommands
	fmt.Printf("\nMAGE-X is a drop-in replacement for Mage with %d built-in commands.\n", count)
	fmt.Printf("Zero configuration needed - works immediately in any Go project!\n")
}

// showQuickStartSection displays quick start commands
func showQuickStartSection() {
	fmt.Printf("\n🎯 Quick Start:\n")
	fmt.Printf("  magex build      # Build your project\n")
	fmt.Printf("  magex test       # Run tests\n")
	fmt.Printf("  magex lint       # Check code quality\n")
	fmt.Printf("  magex release    # Create a release\n")
}

// showOptionsSection displays command line options
func showOptionsSection() {
	fmt.Printf("\n⚡ Common Options:\n")
	fmt.Printf("  -h, --help       Show this comprehensive help\n")
	fmt.Printf("  -l, --list       List all commands (simple format)\n")
	fmt.Printf("  -n, --namespace  Show commands by namespace\n")
	fmt.Printf("  -v, --verbose    Verbose output\n")
	fmt.Printf("  --version        Show version information\n")
	fmt.Printf("  -search <term>   Search for specific commands\n")
	fmt.Printf("  -init            Create a magefile with MAGE-X imports\n")
	fmt.Printf("  -clean           Clean MAGE-X cache and temporary files\n")
	fmt.Printf("  -debug           Enable debug output\n")
}

// showCategorizedCommands displays all commands organized by category
func showCategorizedCommands(reg *registry.Registry) {
	categorized := reg.CategorizedCommands()
	categoryOrder := reg.CategoryOrder()
	metadata := reg.Metadata()

	totalCommands := metadata.TotalCommands
	fmt.Printf("\n📋 Available Commands (%d total):\n", totalCommands)

	for _, category := range categoryOrder {
		commands, exists := categorized[category]
		if !exists || len(commands) == 0 {
			continue
		}

		categoryInfo := metadata.CategoryInfo[category]
		if categoryInfo.Name == "" {
			categoryInfo.Name = cases.Title(language.English).String(category)
		}
		if categoryInfo.Icon == "" {
			categoryInfo.Icon = "📋"
		}

		fmt.Printf("\n%s %s:\n", categoryInfo.Icon, categoryInfo.Name)

		for _, cmd := range commands {
			// Show command name and description
			cmdName := cmd.FullName()
			if len(cmd.Aliases) > 0 {
				cmdName = cmd.Aliases[0] // Use primary alias if available
			}

			description := cmd.Description
			if description == "" {
				description = noDescription
			}

			// Truncate long descriptions
			if len(description) > 60 {
				description = description[:57] + "..."
			}

			// Show deprecated warning
			if cmd.Deprecated != "" {
				fmt.Printf("  %-20s ⚠️  DEPRECATED: %s\n", cmdName, cmd.Deprecated)
			} else {
				fmt.Printf("  %-20s %s\n", cmdName, description)
			}
		}
	}
}

// showTipsAndFooter displays tips and documentation links
func showTipsAndFooter() {
	fmt.Printf("\n💡 Tips:\n")
	fmt.Printf("  • Use 'magex -h <command>' for detailed command help\n")
	fmt.Printf("  • Use 'magex -n' to see commands organized by namespace\n")
	fmt.Printf("  • Use 'magex -search <term>' to find specific commands\n")
	fmt.Printf("  • Add VERBOSE=true for detailed output\n")
	fmt.Printf("  • Create magefile.go to add custom commands\n")

	fmt.Printf("\n📖 More Help:\n")
	fmt.Printf("  • Documentation: https://github.com/mrz1836/mage-x\n")
	fmt.Printf("  • Examples: magex -search example\n")
	fmt.Printf("  • Configuration: magex configure:show\n")
}

// showCommandHelp displays detailed help for a specific command
func showCommandHelp(reg *registry.Registry, commandName string) {
	// First check if this is a namespace request
	namespaces := reg.Namespaces()
	for _, namespace := range namespaces {
		if strings.EqualFold(namespace, commandName) {
			showNamespaceHelp(reg, namespace)
			return
		}
	}

	// Check for specific command
	cmd, exists := reg.Get(commandName)
	if !exists {
		// Try to find similar commands
		suggestions := reg.Search(commandName)
		fmt.Printf("❌ Unknown command '%s'\n", commandName)
		if len(suggestions) > 0 {
			fmt.Printf("\n🔍 Did you mean:\n")
			for i, suggestion := range suggestions {
				if i >= maxSuggestions {
					break
				}
				fmt.Printf("  • %s - %s\n", suggestion.FullName(), suggestion.Description)
			}
		}
		return
	}

	// Show detailed command information
	fmt.Printf("\n📖 Command Help: %s\n", cmd.FullName())
	fmt.Printf("\n%s\n", strings.Repeat("=", 50))

	// Description
	if cmd.Description != "" {
		fmt.Printf("\n📝 Description:\n  %s\n", cmd.Description)
	}

	if cmd.LongDescription != "" {
		fmt.Printf("\n📚 Detailed Description:\n  %s\n", cmd.LongDescription)
	}

	// Usage
	usage := cmd.Usage
	if usage == "" {
		usage = fmt.Sprintf("magex %s [options]", cmd.FullName())
	}
	fmt.Printf("\n🔧 Usage:\n  %s\n", usage)

	// Category and namespace
	if cmd.Category != "" {
		fmt.Printf("\n📂 Category: %s\n", cmd.Category)
	}
	if cmd.Namespace != "" {
		fmt.Printf("🏷️  Namespace: %s\n", cmd.Namespace)
	}

	// Aliases
	if len(cmd.Aliases) > 0 {
		fmt.Printf("\n🔗 Aliases:\n")
		for _, alias := range cmd.Aliases {
			fmt.Printf("  • %s\n", alias)
		}
	}

	// Options
	if len(cmd.Options) > 0 {
		fmt.Printf("\n⚙️  Options:\n")
		for _, opt := range cmd.Options {
			requiredText := ""
			if opt.Required {
				requiredText = " (required)"
			}
			defaultText := ""
			if opt.Default != "" {
				defaultText = fmt.Sprintf(" [default: %s]", opt.Default)
			}
			fmt.Printf("  %-20s %s%s%s\n", opt.Name, opt.Description, requiredText, defaultText)
		}
	}

	// Examples
	if len(cmd.Examples) > 0 {
		fmt.Printf("\n💡 Examples:\n")
		for _, example := range cmd.Examples {
			fmt.Printf("  %s\n", example)
		}
	}

	// Dependencies
	if len(cmd.Dependencies) > 0 {
		fmt.Printf("\n🔗 Dependencies:\n")
		for _, dep := range cmd.Dependencies {
			fmt.Printf("  • %s\n", dep)
		}
	}

	// See also
	if len(cmd.SeeAlso) > 0 {
		fmt.Printf("\n🔍 See Also:\n")
		for _, related := range cmd.SeeAlso {
			fmt.Printf("  • magex %s\n", related)
		}
	}

	// Tags
	if len(cmd.Tags) > 0 {
		fmt.Printf("\n🏷️  Tags: %s\n", strings.Join(cmd.Tags, ", "))
	}

	// Version information
	if cmd.Since != "" {
		fmt.Printf("\n📅 Since: MAGE-X %s\n", cmd.Since)
	}

	// Deprecation warning
	if cmd.Deprecated != "" {
		fmt.Printf("\n⚠️  WARNING: This command is deprecated\n")
		fmt.Printf("   %s\n", cmd.Deprecated)
	}
}

// isNamespace checks if the given name is a registered namespace
func isNamespace(reg *registry.Registry, name string) bool {
	for _, ns := range reg.Namespaces() {
		if strings.EqualFold(ns, name) {
			return true
		}
	}
	return false
}

// showNamespaceHelp displays help for all commands in a namespace
func showNamespaceHelp(reg *registry.Registry, namespace string) {
	commands := reg.ListByNamespace(namespace)
	if len(commands) == 0 {
		fmt.Printf("❌ No commands found in namespace '%s'\n", namespace)
		return
	}

	// Show namespace help header
	fmt.Printf("\n📖 Namespace Help: %s\n", namespace)
	fmt.Printf("\n%s\n", strings.Repeat("=", 50))

	// Get namespace info if available
	metadata := reg.Metadata()
	titleCaser := cases.Title(language.English)
	categoryInfo, hasInfo := metadata.CategoryInfo[titleCaser.String(namespace)]
	if hasInfo && categoryInfo.Description != "" {
		fmt.Printf("\n📝 Description:\n  %s\n", categoryInfo.Description)
	}

	fmt.Printf("\n🔧 Available Commands in %s namespace (%d commands):\n", namespace, len(commands))

	// Display commands in the namespace
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	for _, cmd := range commands {
		fullName := cmd.FullName()
		description := cmd.Description
		if description == "" {
			description = noDescription
		}

		// Truncate long descriptions
		if len(description) > 70 {
			description = description[:67] + "..."
		}

		if _, err := fmt.Fprintf(w, "  %s\t%s\n", fullName, description); err != nil { // #nosec G705 -- fullName and description come from internal command definitions
			fmt.Printf("Warning: failed to write namespace help: %v\n", err)
		}
	}
	if err := w.Flush(); err != nil {
		fmt.Printf("Warning: failed to flush namespace help: %v\n", err)
	}

	// Show usage examples
	fmt.Printf("\n💡 Usage Examples:\n")
	for i, cmd := range commands {
		if i >= 3 { // Show max 3 examples
			fmt.Printf("  ... and %d more commands\n", len(commands)-i)
			break
		}
		fmt.Printf("  magex %s\n", cmd.FullName())
	}

	// Show general help hint
	fmt.Printf("\n🔍 For detailed help on any command:\n")
	fmt.Printf("  magex -h %s:<command>\n", namespace)
	fmt.Printf("  Example: magex -h %s:%s\n", namespace, commands[0].Method)
}

// listCommands displays all available commands
func listCommands(reg *registry.Registry, discovery *CommandDiscovery, verbose bool) {
	commands := reg.List()
	customCommands, err := discovery.ListCommands()
	if err != nil {
		customCommands = nil // Use empty slice on error
	}

	total := len(commands) + len(customCommands)
	if total == 0 {
		utils.Println("No commands available")
		return
	}

	fmt.Printf("🎯 Available Commands (%d built-in + %d custom = %d total):\n", len(commands), len(customCommands), total)

	if verbose {
		listCommandsVerbose(commands, customCommands)
	} else {
		listCommandsSimple(commands, customCommands)
	}
	printOverriddenBuiltins(reg, customCommands)
	printMagefileNotMain(discovery)

	utils.Println("\n💡 Run 'magex <command>' to execute a command")
}

// listCommandsVerbose displays commands with descriptions
func listCommandsVerbose(commands []*registry.Command, customCommands []DiscoveredCommand) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)

	// List built-in commands
	for _, cmd := range commands {
		desc := cmd.Description
		if desc == "" {
			desc = noDescription
		}
		if cmd.Deprecated != "" {
			desc = fmt.Sprintf("⚠️  DEPRECATED: %s", cmd.Deprecated)
		}
		if _, err := fmt.Fprintf(w, "  %s\t%s\n", cmd.FullName(), desc); err != nil {
			// Print error is non-critical but log for debugging
			fmt.Fprintf(os.Stderr, "warning: failed to write command entry: %v\n", err)
		}
	}

	// List custom commands
	for _, cmd := range customCommands {
		desc := cmd.Description
		if desc == "" {
			desc = "Custom command"
		}
		desc += " (custom)"
		if _, err := fmt.Fprintf(w, "  %s\t%s\n", cmd.Name, desc); err != nil {
			// Print error is non-critical but log for debugging
			fmt.Fprintf(os.Stderr, "warning: failed to write custom command entry: %v\n", err)
		}
	}

	if err := w.Flush(); err != nil {
		// Flush error is non-critical but log for debugging
		fmt.Fprintf(os.Stderr, "warning: failed to flush output: %v\n", err)
	}
}

// listCommandsSimple displays commands in a simple grid format
func listCommandsSimple(commands []*registry.Command, customCommands []DiscoveredCommand) {
	allCommands := make([]string, 0, len(commands)+len(customCommands))

	// Add built-in commands
	for _, cmd := range commands {
		allCommands = append(allCommands, cmd.FullName())
	}

	// Add custom commands with marker
	for _, cmd := range customCommands {
		allCommands = append(allCommands, cmd.Name+"*")
	}

	// Display in grid format
	for i, name := range allCommands {
		fmt.Printf("  %-25s", name)
		if (i+1)%3 == 0 {
			utils.Println("")
		}
	}
	if len(allCommands)%3 != 0 {
		utils.Println("")
	}
	if len(customCommands) > 0 {
		utils.Println("\n* Custom commands from magefile.go")
	}
}

// listByNamespace displays commands organized by namespace
func listByNamespace(reg *registry.Registry, discovery *CommandDiscovery) {
	utils.Println("Available commands with namespaces:")

	// List built-in namespaced commands
	namespaces := reg.Namespaces()
	for _, ns := range namespaces {
		commands := reg.ListByNamespace(ns)
		if len(commands) == 0 {
			continue
		}

		for _, cmd := range commands {
			method := cmd.Method
			if method == "default" || method == "Default" {
				fmt.Printf("  %s:\n", ns)
			} else {
				fmt.Printf("  %s:%s\n", ns, method)
			}
		}
	}

	// List custom commands
	customCommands, err := discovery.ListCommands()
	if err != nil {
		customCommands = nil // Use empty slice on error
	}
	if len(customCommands) > 0 {
		utils.Println("\n  Custom commands:")
		for _, cmd := range customCommands {
			if cmd.IsNamespace {
				fmt.Printf("  %s (custom namespace)\n", cmd.Name)
			} else {
				fmt.Printf("  %s (custom)\n", cmd.Name)
			}
		}
	}
	printOverriddenBuiltins(reg, customCommands)
	printMagefileNotMain(discovery)
}

// searchCommands searches for commands matching a query with enhanced results
func searchCommands(reg *registry.Registry, discovery *CommandDiscovery, query string) {
	matches := reg.Search(query)
	customCommands, err := discovery.ListCommands()
	if err != nil {
		customCommands = nil // Use empty slice on error
	}

	// Search custom commands too
	var customMatches []DiscoveredCommand
	for _, cmd := range customCommands {
		if strings.Contains(strings.ToLower(cmd.Name), strings.ToLower(query)) ||
			strings.Contains(strings.ToLower(cmd.Description), strings.ToLower(query)) {
			customMatches = append(customMatches, cmd)
		}
	}

	if len(matches) == 0 && len(customMatches) == 0 {
		handleNoSearchResults(reg, customCommands, query)
		return
	}

	totalFound := len(matches) + len(customMatches)
	fmt.Printf("\n🔍 Search Results for '%s' (%d found):\n", query, totalFound)
	fmt.Printf("%s\n", strings.Repeat("-", 50))

	// Group by category for better organization
	categorized := make(map[string][]*registry.Command)
	for _, cmd := range matches {
		category := cmd.Category
		if category == "" {
			category = "other"
		}
		categorized[category] = append(categorized[category], cmd)
	}

	metadata := reg.Metadata()
	for _, category := range reg.CategoryOrder() {
		commands, exists := categorized[category]
		if !exists || len(commands) == 0 {
			continue
		}

		categoryInfo := metadata.CategoryInfo[category]
		if categoryInfo.Name == "" {
			categoryInfo.Name = cases.Title(language.English).String(category)
		}
		if categoryInfo.Icon == "" {
			categoryInfo.Icon = "📋"
		}

		fmt.Printf("\n%s %s:\n", categoryInfo.Icon, categoryInfo.Name)

		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		for _, cmd := range commands {
			desc := cmd.Description
			if desc == "" {
				desc = noDescription
			}
			// Highlight the matched term
			highlightedName := highlightMatch(cmd.FullName(), query)
			highlightedDesc := highlightMatch(desc, query)
			if _, err := fmt.Fprintf(w, "  %s\t%s\n", highlightedName, highlightedDesc); err != nil {
				// Print error is non-critical, continue
				_ = err
			}
		}
		if err := w.Flush(); err != nil {
			// Flush error is non-critical, continue
			_ = err
		}
	}

	// Display custom commands if any matched
	if len(customMatches) > 0 {
		fmt.Printf("\n🏠 Custom Commands:\n")
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		for _, cmd := range customMatches {
			desc := cmd.Description
			if desc == "" {
				desc = "Custom command"
			}
			// Highlight the matched term
			highlightedName := highlightMatch(cmd.Name, query)
			highlightedDesc := highlightMatch(desc, query)
			if _, err := fmt.Fprintf(w, "  %s\t%s (custom)\n", highlightedName, highlightedDesc); err != nil {
				// Print error is non-critical, continue
				_ = err
			}
		}
		if err := w.Flush(); err != nil {
			// Flush error is non-critical, continue
			_ = err
		}
	}

	fmt.Printf("\n💡 Tips:\n")
	fmt.Printf("  • Use 'magex -h <command>' for detailed help on any command\n")
	fmt.Printf("  • Use 'magex -n' to browse commands by namespace\n")
	fmt.Printf("  • Try broader search terms for more results\n")
}

// handleNoSearchResults handles the case when no search results are found
func handleNoSearchResults(reg *registry.Registry, customCommands []DiscoveredCommand, query string) {
	// Try fuzzy search for similar commands
	allCommands := reg.List()
	var fuzzyMatches []*registry.Command
	for _, cmd := range allCommands {
		if fuzzyMatch(cmd.FullName(), query) {
			fuzzyMatches = append(fuzzyMatches, cmd)
		}
	}

	// Fuzzy search custom commands too
	var fuzzyCustomMatches []DiscoveredCommand
	for _, cmd := range customCommands {
		if fuzzyMatch(cmd.Name, query) {
			fuzzyCustomMatches = append(fuzzyCustomMatches, cmd)
		}
	}

	fmt.Printf("❌ No exact commands found matching '%s'\n", query)
	if len(fuzzyMatches) > 0 || len(fuzzyCustomMatches) > 0 {
		fmt.Printf("\n🔍 Did you mean:\n")
		for i, cmd := range fuzzyMatches {
			if i >= maxSuggestions {
				break
			}
			fmt.Printf("  • %s - %s\n", cmd.FullName(), cmd.Description)
		}
		for i, cmd := range fuzzyCustomMatches {
			if i >= maxSuggestions {
				break
			}
			fmt.Printf("  • %s - %s (custom)\n", cmd.Name, cmd.Description)
		}
	}
}

// fuzzyMatch performs simple fuzzy matching
func fuzzyMatch(text, pattern string) bool {
	text = strings.ToLower(text)
	pattern = strings.ToLower(pattern)

	// Check for partial matches, transpositions, etc.
	if strings.Contains(text, pattern) {
		return true
	}

	// Simple edit distance check
	return editDistance(text, pattern) <= 2 && len(pattern) > 2
}

// editDistance calculates the Levenshtein distance between two strings
// using dynamic programming for O(m*n) time complexity instead of O(3^n) recursive.
func editDistance(s1, s2 string) int {
	m, n := len(s1), len(s2)
	if m == 0 {
		return n
	}
	if n == 0 {
		return m
	}

	// Create DP table with dimensions (m+1) x (n+1)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
		dp[i][0] = i // Base case: distance from s1[0..i] to empty string
	}
	for j := 0; j <= n; j++ {
		dp[0][j] = j // Base case: distance from empty string to s2[0..j]
	}

	// Fill in the DP table
	for i := 1; i <= m; i++ {
		for j := 1; j <= n; j++ {
			if s1[i-1] == s2[j-1] {
				dp[i][j] = dp[i-1][j-1] // Characters match, no operation needed
			} else {
				// Take minimum of insert, delete, replace operations
				minOp := dp[i-1][j] // Delete
				if dp[i][j-1] < minOp {
					minOp = dp[i][j-1] // Insert
				}
				if dp[i-1][j-1] < minOp {
					minOp = dp[i-1][j-1] // Replace
				}
				dp[i][j] = 1 + minOp
			}
		}
	}
	return dp[m][n]
}

// highlightMatch highlights the matched term (simple approach for CLI)
func highlightMatch(text, pattern string) string {
	pattern = strings.ToLower(pattern)
	lowerText := strings.ToLower(text)
	if idx := strings.Index(lowerText, pattern); idx >= 0 {
		return text[:idx] + "[" + text[idx:idx+len(pattern)] + "]" + text[idx+len(pattern):]
	}
	return text
}

// showQuickList shows a quick list of common commands
func showQuickList(reg *registry.Registry, discovery *CommandDiscovery) {
	// Show the most common/useful commands
	commonCommands := []string{
		"build", "test", "lint", "format", "clean",
		"deps", "release", "docker", "help",
	}

	utils.Println("")
	for _, name := range commonCommands {
		if cmd, exists := reg.Get(name); exists {
			fmt.Printf("  %-15s - %s\n", name, truncate(cmd.Description, 50))
		}
	}

	// Show custom commands if any
	customCommands, err := discovery.ListCommands()
	if err != nil {
		customCommands = nil // Use empty slice on error
	}
	if len(customCommands) > 0 {
		utils.Println("\n  Custom commands:")
		for i, cmd := range customCommands {
			if i >= maxSuggestions {
				fmt.Printf("  ... and %d more (run 'magex -l' to see all)\n", len(customCommands)-maxSuggestions)
				break
			}
			desc := cmd.Description
			if desc == "" {
				desc = "Custom command"
			}
			fmt.Printf("  %-15s - %s\n", cmd.Name, truncate(desc, 50))
		}
	}
}

// initMagefile creates a new magefile with MAGE-X imports
func initMagefile() error {
	content := `//go:build mage
// +build mage

package main

import (
	// Import MAGE-X for automatic command registration
	_ "github.com/mrz1836/mage-x/pkg/mage/auto"
)

// Custom commands can be added here alongside MAGE-X built-ins

// Deploy is a custom deployment command
func Deploy() error {
	// Your custom deployment logic here
	return nil
}

// The MAGE-X auto import above provides all standard commands:
// - build, test, lint, format, clean
// - release, docker, deps, tools
// - and 80+ more commands across 24 namespaces
//
// Run 'magex -l' to see all available commands
`

	filename := "magefile.go"

	// Check if file already exists
	if _, err := os.Stat(filename); err == nil {
		fmt.Printf("❌ Error: %s already exists\n", filename)
		utils.Println("💡 Tip: Remove or rename the existing file first")
		return fmt.Errorf("%w: %s", ErrMagefileExists, filename)
	}

	// Write the file
	if err := os.WriteFile(filename, []byte(content), fileops.PermFileSensitive); err != nil {
		fmt.Printf("❌ Error creating magefile: %v\n", err)
		return fmt.Errorf("failed to create magefile: %w", err)
	}

	fmt.Printf("✅ Created %s with MAGE-X imports\n", filename)
	utils.Println("🚀 You can now:")
	utils.Println("   • Run 'magex -l' to see all available commands")
	utils.Println("   • Add custom commands to magefile.go")
	utils.Println("   • Run 'magex build' to build your project")
	return nil
}

// cleanCache cleans MAGE-X cache and temporary files
func cleanCache() {
	utils.Header("Cleaning MAGE-X Cache")

	// Clean directories
	dirs := []string{
		".mage",
		".mage-x",
		filepath.Join(os.TempDir(), "magex-plugin-*"),
	}

	for _, dir := range dirs {
		matches, err := filepath.Glob(dir)
		if err != nil {
			fmt.Printf("⚠️  Failed to glob pattern %s: %v\n", dir, err)
			continue
		}
		for _, match := range matches {
			if err := os.RemoveAll(match); err != nil {
				fmt.Printf("⚠️  Failed to remove %s: %v\n", match, err)
			} else {
				fmt.Printf("✅ Removed %s\n", match)
			}
		}
	}

	utils.Success("Cache cleaned")
}

// compileForMage generates a traditional magefile from MAGE-X commands
func compileForMage(output string) {
	fmt.Printf("🔧 Compiling MAGE-X commands to %s...\n", output)

	// This would generate a magefile.go with all MAGE-X commands
	// as wrapper functions that can be used with standard mage

	// For now, we'll create a simple example
	content := `//go:build mage
// +build mage

package main

// This file was auto-generated by MAGE-X
// It provides all MAGE-X commands for use with standard mage

import "github.com/mrz1836/mage-x/pkg/mage"

// Build commands
func Build() error { var b mage.Build; return b.Default() }
func BuildAll() error { var b mage.Build; return b.All() }
func BuildLinux() error { var b mage.Build; return b.Linux() }
func BuildDarwin() error { var b mage.Build; return b.Darwin() }
func BuildWindows() error { var b mage.Build; return b.Windows() }

// Test commands
func Test() error { var t mage.Test; return t.Default() }
func TestUnit() error { var t mage.Test; return t.Unit() }
func TestRace() error { var t mage.Test; return t.Race() }
func TestCover() error { var t mage.Test; return t.Cover() }

// Add more commands as needed...
`

	if err := os.WriteFile(output, []byte(content), fileops.PermFileSensitive); err != nil { // #nosec G703 -- output path is controlled by the CLI flag
		fmt.Printf("❌ Error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("✅ Generated %s\n", output)
	utils.Println("📝 You can now use this file with standard mage")
}

// Helper functions

// normalizeCommandName converts various command formats to our standard
func normalizeCommandName(name string) string {
	// Convert namespace:method to namespace:method (already our format)
	// Convert namespace.method to namespace:method
	// Convert namespace-method to namespace:method

	name = strings.ReplaceAll(name, ".", ":")
	name = strings.ReplaceAll(name, "-", ":")

	return strings.ToLower(name)
}

// hasHelpFlag reports whether the post-command args contain a bare -h or
// --help. magex commands take key=value parameters, never dash-flags, so any
// dash-flag in this position is almost certainly an agent / user asking for
// help. Intercepting it prevents the command from running with unrecognized
// args silently dropped — which previously turned `magex test:run --help`
// into a full test-suite run.
func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "-help" {
			return true
		}
	}
	return false
}

// truncate truncates a string to a maximum length
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}
