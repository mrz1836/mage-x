package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/mrz1836/mage-x/pkg/mage/registry"
)

// DiscoveredCommand represents a custom command found in magefile.go
type DiscoveredCommand struct {
	Name         string // Full command name (e.g., "deploy" or "pipeline:ci") - normalized for lookups
	OriginalName string // Case-preserved original name for mage execution
	Description  string
	IsNamespace  bool
	Namespace    string
	Method       string
}

// CommandDiscovery handles discovery and caching of custom commands
type CommandDiscovery struct {
	commands   []DiscoveredCommand
	commandMap map[string]*DiscoveredCommand // Index for O(1) lookups by normalized name
	loaded     bool
	verbose    bool
	registry   *registry.Registry
	// running lists the overriding repo targets running in ancestor magex
	// processes, so verbose output says which built-ins run in their place
	running runningRepoTargets
	// notMain is set when the magefiles aren't in package main, so mage can't
	// run any of their targets and discovery lists none
	notMain *registry.MagefilePackageError
}

// NewCommandDiscovery creates a new command discovery instance
func NewCommandDiscovery(reg *registry.Registry) *CommandDiscovery {
	return &CommandDiscovery{
		verbose:  os.Getenv("MAGE_X_VERBOSE") == trueValue || os.Getenv("MAGEX_VERBOSE") == trueValue,
		registry: reg,
	}
}

// Discover finds all custom commands in magefile.go
//
// In verbose mode it reports what it found on stderr: discovery runs before
// every command, and its notes must not end up in what a piped command prints.
func (d *CommandDiscovery) Discover() error {
	if d.loaded {
		return nil // Already discovered
	}

	// Use the simplified loader to discover commands
	loader := registry.NewLoader(nil)
	commands, err := loader.DiscoverUserCommands(".")
	// Magefiles outside package main parse fine, but mage can't build them, so
	// they have no target magex could run: none overrides a built-in, and the
	// reason is kept for -v and the listings instead of warning on every run
	var pkgErr *registry.MagefilePackageError
	if errors.As(err, &pkgErr) {
		d.notMain = pkgErr
		d.commands = nil
		d.commandMap = map[string]*DiscoveredCommand{}
		d.loaded = true
		return nil
	}
	if err != nil {
		// In verbose mode or when debugging, show the actual error
		if d.verbose || os.Getenv("MAGEX_VERBOSE") == trueValue {
			fmt.Fprintf(os.Stderr, "Warning: Failed to discover custom commands: %v\n", err)
		}
		return fmt.Errorf("failed to discover commands: %w", err)
	}

	// Convert to our format
	d.commands = make([]DiscoveredCommand, 0, len(commands))
	for _, cmd := range commands {
		discovered := DiscoveredCommand{
			Description: cmd.Description,
			IsNamespace: cmd.IsNamespace,
			Namespace:   cmd.Namespace,
			Method:      cmd.Method,
		}

		// Set the command name based on type
		if cmd.IsNamespace && cmd.Method != "" {
			// Namespace method: Pipeline.CI -> pipeline:ci (normalized), preserve Pipeline:CI (original)
			discovered.Name = strings.ToLower(cmd.Namespace) + ":" + strings.ToLower(cmd.Method)
			discovered.OriginalName = cmd.Namespace + ":" + cmd.Method
		} else {
			// Simple function: Deploy -> deploy (normalized), preserve Deploy (original)
			discovered.Name = strings.ToLower(cmd.Name)
			discovered.OriginalName = cmd.Name
		}

		// Keep targets that share a built-in command's name: run executes them in
		// place of the built-in unless MAGE_X_PREFER_BUILTINS=true (see repoOverride)
		if d.registry == nil {
			d.commands = append(d.commands, discovered)
			continue
		}

		// Skip functions that look like namespace wrappers (e.g., BuildDefault -> build:default)
		if d.isLikelyNamespaceWrapper(discovered.Name) {
			if d.verbose {
				fmt.Fprintf(os.Stderr, "Skipping '%s' - appears to be a namespace wrapper function\n", discovered.Name)
			}
			continue
		}

		if d.verbose && isBuiltin(d.registry, discovered.Name) {
			switch {
			case preferBuiltins():
				fmt.Fprintf(os.Stderr, "Repo target '%s' is shadowed by the built-in command (%s=true)\n", discovered.Name, EnvPreferBuiltins)
			case d.running.covers(builtinNames(d.registry, discovered.Name)):
				fmt.Fprintf(os.Stderr, "Repo target '%s' is running and called magex, which runs the built-in command (%s)\n", discovered.Name, EnvRepoTargetActive)
			default:
				fmt.Fprintf(os.Stderr, "Repo target '%s' overrides the built-in command (set %s=true to run the built-in)\n", discovered.Name, EnvPreferBuiltins)
			}
		}

		d.commands = append(d.commands, discovered)
	}

	// Build index for O(1) lookups
	d.commandMap = make(map[string]*DiscoveredCommand, len(d.commands))
	for i := range d.commands {
		d.commandMap[d.commands[i].Name] = &d.commands[i]
	}

	d.loaded = true

	if d.verbose && len(d.commands) > 0 {
		fmt.Fprintf(os.Stderr, "Discovered %d custom commands:\n", len(d.commands))
		for _, cmd := range d.commands {
			fmt.Fprintf(os.Stderr, "  • %s - %s\n", cmd.Name, cmd.Description)
		}
	}

	return nil
}

// HasCommand checks if a command exists in the discovered commands
func (d *CommandDiscovery) HasCommand(name string) bool {
	if err := d.Discover(); err != nil {
		return false
	}

	name = strings.ToLower(name)
	_, found := d.commandMap[name]
	return found
}

// GetCommand returns information about a discovered command
func (d *CommandDiscovery) GetCommand(name string) (*DiscoveredCommand, bool) {
	if err := d.Discover(); err != nil {
		return nil, false
	}

	name = strings.ToLower(name)
	cmd, found := d.commandMap[name]
	return cmd, found
}

// ListCommands returns all discovered commands
func (d *CommandDiscovery) ListCommands() ([]DiscoveredCommand, error) {
	if err := d.Discover(); err != nil {
		return nil, err
	}
	return d.commands, nil
}

// GetCommandsForHelp returns commands formatted for help display
func (d *CommandDiscovery) GetCommandsForHelp() []string {
	if err := d.Discover(); err != nil {
		return nil
	}

	helpLines := make([]string, 0, len(d.commands))
	for _, cmd := range d.commands {
		desc := cmd.Description
		if desc == "" {
			desc = "Custom command"
		}
		helpLines = append(helpLines, fmt.Sprintf("  %-20s %s (custom)", cmd.Name, desc))
	}
	return helpLines
}

// isLikelyNamespaceWrapper checks if a function name looks like a namespace wrapper
// e.g., BuildDefault, TestUnit, LintFix correspond to build:default, test:unit, lint:fix
func (d *CommandDiscovery) isLikelyNamespaceWrapper(funcName string) bool {
	if d.registry == nil {
		return false
	}

	// Check common patterns: NamespaceMethod -> namespace:method
	lower := strings.ToLower(funcName)

	// Try to split CamelCase into namespace:method patterns
	commonNamespaces := []string{
		"build", "test", "lint", "format", "deps", "git", "release", "docs",
		"tools", "generate", "mod", "help", "version", "install",
		"configure", "init", "bench", "vet", "aws",
	}

	for _, ns := range commonNamespaces {
		if strings.HasPrefix(lower, ns) && len(lower) > len(ns) {
			// Extract the method part
			method := lower[len(ns):]

			// Check if namespace:method exists as built-in
			candidate := ns + ":" + method
			if _, exists := d.registry.Get(candidate); exists {
				return true
			}

			// Also check just the namespace (for Default methods)
			if _, exists := d.registry.Get(ns); exists && method == "default" {
				return true
			}
		}
	}

	return false
}

// Clear clears the discovery cache (useful for testing)
func (d *CommandDiscovery) Clear() {
	d.commands = nil
	d.notMain = nil
	d.loaded = false
}
