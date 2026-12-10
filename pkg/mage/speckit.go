package mage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/magefile/mage/mg"

	"github.com/mrz1836/mage-x/pkg/common/fileops"
	"github.com/mrz1836/mage-x/pkg/utils"
)

// Static errors for err113 compliance
var (
	errUVNotInstalled          = errors.New("uv package manager not installed")
	errSpecifyNotInstalled     = errors.New("specify CLI not installed")
	errConstitutionNotFound    = errors.New("constitution file not found")
	errBackupFailed            = errors.New("failed to backup constitution")
	errVersionParseFailed      = errors.New("failed to parse spec-kit version")
	errSpeckitInstallFailed    = errors.New("failed to install speckit prerequisites")
	errSpeckitAlreadyInstalled = errors.New("spec-kit already installed - use upgrade command")
	errCommandFailed           = errors.New("command failed")
	errCheckFailed             = errors.New("check failed")
)

// Speckit namespace for spec-kit CLI management tasks
type Speckit mg.Namespace

// Install installs spec-kit prerequisites (uv, uvx, specify-cli) with verbose output
func (Speckit) Install() error {
	utils.Header("Installing Spec-Kit Prerequisites")

	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to get config: %w", err)
	}

	// Check for existing constitution file - install is for fresh projects only
	constitutionPath := getSpeckitConstitutionPath(config)
	if _, err := os.Stat(constitutionPath); err == nil {
		utils.Error("Existing spec-kit installation detected: %s", constitutionPath)
		utils.Info("The install command is intended for fresh projects only")
		utils.Info("Use 'magex speckit:upgrade' to upgrade an existing installation")
		return errSpeckitAlreadyInstalled
	}

	// Step 1: Check for uv
	utils.Info("Step 1/4: Checking for uv package manager...")
	if !utils.CommandExists(CmdUV) {
		utils.Warn("uv package manager not found")
		utils.Info("Install uv with: curl -LsSf https://astral.sh/uv/install.sh | sh")
		utils.Info("Or visit: https://docs.astral.sh/uv/getting-started/installation/")
		return errUVNotInstalled
	}
	utils.Success("uv package manager found")

	// Step 2: Check for uvx (included with uv)
	utils.Info("Step 2/4: Checking for uvx command runner...")
	if !utils.CommandExists(CmdUVX) {
		utils.Warn("uvx command runner not found")
		utils.Info("uvx should be included with uv installation")
		utils.Info("Try reinstalling uv: curl -LsSf https://astral.sh/uv/install.sh | sh")
		return errUVNotInstalled
	}
	utils.Success("uvx command runner found")

	// Resolve the latest official release tag once and reuse it across both
	// the CLI install and the project init so the templates match the CLI
	// even if a new release ships mid-flow.
	tag, source, resolveErr := resolveLatestSpeckitTag(resolveSpeckitOwnerRepo(config), resolveSpeckitGitURL(config))
	if resolveErr != nil {
		utils.Error("Failed to resolve latest spec-kit release: %v", resolveErr)
		return resolveErr
	}
	utils.Info("Resolved spec-kit %s via %s", tag, source)

	// Step 3: Install/update specify-cli
	utils.Info("Step 3/4: Installing/updating specify-cli...")
	if err := installSpeckitCLI(config, tag); err != nil {
		utils.Error("Failed to install specify-cli: %v", err)
		return fmt.Errorf("%w: %w", errSpeckitInstallFailed, err)
	}
	utils.Success("specify-cli installed successfully")

	// Step 4: Initialize project configuration
	utils.Info("Step 4/4: Initializing project configuration...")
	if err := upgradeSpeckitProjectConfig(config, tag); err != nil {
		utils.Error("Failed to initialize project: %v", err)
		return fmt.Errorf("failed to initialize speckit project: %w", err)
	}
	utils.Success("Project configuration initialized")

	utils.Success("Spec-Kit fully installed and configured!")
	utils.Info("")
	utils.Info("You can now use spec-kit commands:")
	utils.Info("  specify check        - Verify installation")
	utils.Info("  specify constitution - Manage project constitution")
	utils.Info("  magex speckit:check  - Check installation status")
	return nil
}

// Check verifies that spec-kit is installed and working correctly
func (Speckit) Check() error {
	utils.Header("Checking Spec-Kit Installation")

	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to get config: %w", err)
	}

	// Check prerequisites
	utils.Info("Checking prerequisites...")
	if prereqErr := checkSpeckitPrerequisites(); prereqErr != nil {
		return prereqErr
	}
	utils.Success("All required tools are installed")

	// Get version
	utils.Info("Getting spec-kit version...")
	speckitVersion, versionErr := getSpeckitVersion(config)
	if versionErr != nil {
		utils.Error("Failed to get version: %v", versionErr)
		return versionErr
	}
	utils.Success("Spec-kit version: %s", speckitVersion)

	// Best-effort: surface staleness against the latest official release.
	// Failure here is non-fatal — `speckit:check` should still pass when
	// offline or rate-limited.
	if latestTag, source, resolveErr := resolveLatestSpeckitTag(resolveSpeckitOwnerRepo(config), resolveSpeckitGitURL(config)); resolveErr == nil {
		utils.Info("Latest official release: %s (via %s)", latestTag, source)
		warnIfSpeckitVersionMismatch(speckitVersion, latestTag)
	} else {
		utils.Warn("Could not check for newer releases: %v", resolveErr)
	}

	// Verify with specify check
	utils.Info("Running specify check...")
	if verifyErr := verifySpeckitInstallation(); verifyErr != nil {
		utils.Error("Verification failed: %v", verifyErr)
		return verifyErr
	}
	utils.Success("Spec-kit is working correctly")

	// Check constitution
	constitutionPath := getSpeckitConstitutionPath(config)
	if _, err := os.Stat(constitutionPath); err != nil {
		utils.Warn("Constitution file not found: %s", constitutionPath)
		utils.Info("Run 'specify init' to initialize spec-kit in your project")
	} else {
		utils.Success("Constitution file exists: %s", constitutionPath)
	}

	return nil
}

// Upgrade safely upgrades spec-kit with automatic constitution backup and version tracking
//
//nolint:gocognit // Orchestration function with multiple sequential steps
func (Speckit) Upgrade() error {
	utils.Header("Spec-Kit Automated Upgrade")

	config, err := GetConfig()
	if err != nil {
		return fmt.Errorf("failed to get config: %w", err)
	}

	// Step 1: Check prerequisites
	utils.Info("Step 1/10: Checking prerequisites...")
	if prereqErr := checkSpeckitPrerequisites(); prereqErr != nil {
		return prereqErr
	}
	utils.Success("Prerequisites verified")

	// Step 2: Get current version
	utils.Info("Step 2/10: Getting current spec-kit version...")
	oldVersion, versionErr := getSpeckitVersion(config)
	if versionErr != nil {
		utils.Warn("Could not determine current version: %v", versionErr)
		oldVersion = statusUnknown
	} else {
		utils.Success("Current version: %s", oldVersion)
	}

	// Step 3: Backup constitution
	utils.Info("Step 3/10: Backing up constitution file...")
	backupPath, backupErr := backupSpeckitConstitution(config)
	if backupErr != nil {
		if errors.Is(backupErr, errConstitutionNotFound) {
			utils.Warn("Constitution file not found, skipping backup")
			backupPath = ""
		} else {
			utils.Error("Constitution backup failed: %v", backupErr)
			return backupErr
		}
	} else {
		utils.Success("Constitution backed up to: %s", backupPath)
	}

	// Resolve the latest official release tag once and pass it through to
	// every install/init step so the CLI and project files end up on the
	// same release even if a new version ships mid-flow.
	tag, source, resolveErr := resolveLatestSpeckitTag(resolveSpeckitOwnerRepo(config), resolveSpeckitGitURL(config))
	if resolveErr != nil {
		utils.Error("Failed to resolve latest spec-kit release: %v", resolveErr)
		return resolveErr
	}
	utils.Info("Resolved spec-kit %s via %s", tag, source)

	// Steps 4-7: Perform upgrade actions
	newVersion, err := performSpeckitUpgradeActions(config, tag)
	if err != nil {
		return fmt.Errorf("failed to perform upgrade actions: %w", err)
	}

	// Step 8: Restore constitution (if we had a backup)
	if backupPath != "" {
		utils.Info("Step 8/10: Restoring constitution from backup...")
		if err := restoreSpeckitConstitution(config, backupPath); err != nil {
			utils.Error("Failed to restore constitution: %v", err)
			utils.Warn("Your constitution is safely backed up at: %s", backupPath)
			// Continue to version update
		} else {
			utils.Success("Constitution restored successfully")
		}
	} else {
		utils.Info("Step 8/10: Skipping restore (no backup needed)")
	}

	// Step 9: Update version file
	utils.Info("Step 9/10: Updating version tracking file...")
	if err := updateSpeckitVersionFile(config, oldVersion, newVersion, backupPath); err != nil {
		utils.Warn("Failed to update version file: %v", err)
	} else {
		utils.Success("Version tracking file updated")
	}

	// Step 10: Clean old backups
	utils.Info("Step 10/10: Cleaning old constitution backups...")
	if err := cleanOldSpeckitBackups(config); err != nil {
		utils.Warn("Failed to clean old backups: %v", err)
	} else {
		utils.Success("Old backups cleaned (keeping last %d)", config.Speckit.BackupsToKeep)
	}

	// Summary
	printSpeckitUpgradeSummary(oldVersion, newVersion, backupPath)

	return nil
}

// checkSpeckitPrerequisites verifies that required tools are installed
func checkSpeckitPrerequisites() error {
	if !utils.CommandExists(CmdUV) {
		utils.Error("uv package manager not found")
		utils.Info("Install with: curl -LsSf https://astral.sh/uv/install.sh | sh")
		return errUVNotInstalled
	}

	if !utils.CommandExists(CmdUVX) {
		utils.Error("uvx command runner not found")
		utils.Info("uvx should be included with uv installation")
		return errUVNotInstalled
	}

	if !utils.CommandExists(CmdSpecify) {
		utils.Error("specify CLI not found")
		utils.Info("Install with: uv tool install specify-cli")
		return errSpecifyNotInstalled
	}

	return nil
}

// speckitVersionPattern captures a leading "v"-prefixed semver from a string.
var speckitVersionPattern = regexp.MustCompile(`v\d+\.\d+\.\d+(?:[-+.][\w.]+)?`)

// getSpeckitVersion returns the installed spec-kit version. Prefers the
// official `specify --version` output (added upstream in the version
// callback) and falls back to parsing `uv tool list` if specify is missing
// or returns nothing parseable.
func getSpeckitVersion(config *Config) (string, error) {
	if utils.CommandExists(CmdSpecify) {
		if out, err := GetRunner().RunCmdOutput(CmdSpecify, "--version"); err == nil {
			if v := speckitVersionPattern.FindString(out); v != "" {
				return v, nil
			}
		}
	}
	return getSpeckitVersionFromUVList(config)
}

// getSpeckitVersionFromUVList parses `uv tool list` for the configured CLI's
// version. Used as a fallback when `specify --version` is unavailable.
func getSpeckitVersionFromUVList(config *Config) (string, error) {
	output, err := GetRunner().RunCmdOutput(CmdUV, "tool", "list")
	if err != nil {
		return "", fmt.Errorf("failed to run uv tool list: %w", err)
	}

	cliName := resolveSpeckitCLIName(config)

	// Parse output: specify-cli v0.0.20
	re := regexp.MustCompile(regexp.QuoteMeta(cliName) + `\s+(v[\d.]+)`)
	matches := re.FindStringSubmatch(output)
	if matches == nil {
		return "", errVersionParseFailed
	}

	return matches[1], nil
}

// warnIfSpeckitVersionMismatch surfaces a non-fatal warning when the
// installed CLI version differs from the expected release tag. Common cause:
// the caller still has the unofficial PyPI `specify-cli` installed (which
// uses a different version stream) instead of the GitHub release.
func warnIfSpeckitVersionMismatch(installed, expected string) {
	if installed == "" || expected == "" || installed == statusUnknown {
		return
	}
	if installed == expected {
		return
	}
	utils.Warn("Installed spec-kit version (%s) does not match latest official release (%s)", installed, expected)
	utils.Info("If you previously installed the unofficial PyPI 'specify-cli' package, run 'magex speckit:upgrade' to switch to the official GitHub source.")
}

// getSpeckitConstitutionPath returns the configured constitution path
func getSpeckitConstitutionPath(config *Config) string {
	if config.Speckit.ConstitutionPath != "" {
		return config.Speckit.ConstitutionPath
	}
	return DefaultSpeckitConstitutionPath
}

// installSpeckitCLI installs the specify-cli tool from the official spec-kit
// git repository at the given release tag. The `--force` flag self-heals
// users who already have a same-named (but unofficial) PyPI package
// installed by switching the source to git.
func installSpeckitCLI(config *Config, tag string) error {
	return installOrReinstallSpeckitFromTag(config, tag)
}

// installOrReinstallSpeckitFromTag is the single canonical install path used
// by both the install and upgrade flows. Matches upstream's documented
// command: uv tool install specify-cli --force --from git+<repo>@<tag>.
func installOrReinstallSpeckitFromTag(config *Config, tag string) error {
	if err := validateSpeckitTag(tag); err != nil {
		return err
	}

	cliName := resolveSpeckitCLIName(config)
	gitURL := resolveSpeckitGitURL(config)
	fromSpec := speckitFromSpec(gitURL, tag)

	utils.Info("Installing %s %s from %s", cliName, tag, fromSpec)
	return GetRunner().RunCmd(CmdUV, "tool", "install", "--force", "--from", fromSpec, cliName)
}

// verifySpeckitInstallation runs 'specify check' to verify the installation
func verifySpeckitInstallation() error {
	return GetRunner().RunCmd(CmdSpecify, "check")
}

// backupSpeckitConstitution creates a timestamped backup of the constitution file
func backupSpeckitConstitution(config *Config) (string, error) {
	constitutionPath := getSpeckitConstitutionPath(config)

	// Check if constitution exists
	if _, err := os.Stat(constitutionPath); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("%w: %s", errConstitutionNotFound, constitutionPath)
		}
		return "", fmt.Errorf("failed to stat constitution: %w", err)
	}

	// Get backup directory
	backupDir := config.Speckit.BackupDir
	if backupDir == "" {
		backupDir = DefaultSpeckitBackupDir
	}

	// Create backup directory if it doesn't exist
	if err := os.MkdirAll(backupDir, fileops.PermDir); err != nil { //nolint:gosec // G301: project directory, readable like the rest of the repository
		return "", fmt.Errorf("failed to create backup directory: %w", err)
	}

	// Generate backup filename with timestamp
	timestamp := time.Now().Format("20060102.150405")
	backupFilename := fmt.Sprintf("constitution.backup.%s.md", timestamp)
	backupPath := filepath.Join(backupDir, backupFilename)

	// Read constitution
	//nolint:gosec // G304: constitutionPath comes from config, not user input
	data, err := os.ReadFile(constitutionPath)
	if err != nil {
		return "", fmt.Errorf("failed to read constitution: %w", err)
	}

	// Write backup
	if err := os.WriteFile(backupPath, data, fileops.PermFile); err != nil { // #nosec G306 G703 -- the backup is a repository file, readable like the constitution it copies; backupPath is constructed from validated config
		return "", fmt.Errorf("%w: %w", errBackupFailed, err)
	}

	return backupPath, nil
}

// restoreSpeckitConstitution copies the backup file back to the constitution path
func restoreSpeckitConstitution(config *Config, backupPath string) error {
	constitutionPath := getSpeckitConstitutionPath(config)

	// Read backup
	//nolint:gosec // G304: Backup path is generated internally
	data, err := os.ReadFile(backupPath)
	if err != nil {
		return fmt.Errorf("failed to read backup: %w", err)
	}

	// Ensure the directory exists
	constitutionDir := filepath.Dir(constitutionPath)
	if err := os.MkdirAll(constitutionDir, fileops.PermDir); err != nil { //nolint:gosec // G301: project directory, readable like the rest of the repository
		return fmt.Errorf("failed to create constitution directory: %w", err)
	}

	// Write to constitution path
	if err := os.WriteFile(constitutionPath, data, fileops.PermFile); err != nil { // #nosec G306 G703 -- the constitution is a repository file that stays readable; constitutionPath is constructed from validated config
		return fmt.Errorf("failed to write constitution: %w", err)
	}

	return nil
}

// performSpeckitUpgradeActions handles the core upgrade steps (CLI upgrade, verification, config upgrade).
// The tag is resolved once by the caller and threaded through so the CLI and
// project init use the same release.
func performSpeckitUpgradeActions(config *Config, tag string) (string, error) {
	// Step 4: Upgrade uv tool
	utils.Info("Step 4/10: Upgrading spec-kit CLI to %s...", tag)
	if err := upgradeSpeckitUVTool(config, tag); err != nil {
		utils.Error("Failed to upgrade spec-kit CLI: %v", err)
		return "", err
	}
	utils.Success("Spec-kit CLI upgraded")

	// Step 5: Verify installation
	utils.Info("Step 5/10: Verifying spec-kit installation...")
	if err := verifySpeckitInstallation(); err != nil {
		utils.Warn("Verification warning: %v", err)
	} else {
		utils.Success("Spec-kit installation verified")
	}

	// Step 6: Get new version
	utils.Info("Step 6/10: Getting new spec-kit version...")
	newVersion, versionErr := getSpeckitVersion(config)
	if versionErr != nil {
		utils.Warn("Could not determine new version: %v", versionErr)
		newVersion = statusUnknown
	} else {
		utils.Success("New version: %s", newVersion)
		warnIfSpeckitVersionMismatch(newVersion, tag)
	}

	// Step 7: Upgrade project configuration
	utils.Info("Step 7/10: Upgrading project configuration...")
	if configErr := upgradeSpeckitProjectConfig(config, tag); configErr != nil {
		utils.Error("Failed to upgrade project configuration: %v", configErr)
		return "", configErr
	}
	utils.Success("Project configuration upgraded")

	return newVersion, nil
}

// upgradeSpeckitUVTool reinstalls the spec-kit CLI at the resolved release
// tag. `uv tool upgrade` cannot switch the install source, so a tag-pinned
// `uv tool install --force --from git+...@<tag>` is the only reliable way
// to both bump versions and migrate users off the unofficial PyPI package.
func upgradeSpeckitUVTool(config *Config, tag string) error {
	return installOrReinstallSpeckitFromTag(config, tag)
}

// upgradeSpeckitProjectConfig refreshes the project's spec-kit files
// (slash commands, scripts, templates) by running `uvx specify init` from
// the same release tag the CLI was just installed at. Matches upstream's
// documented form: uvx --from git+...@<tag> specify init --here --force --integration <agent>.
func upgradeSpeckitProjectConfig(config *Config, tag string) error {
	if err := validateSpeckitTag(tag); err != nil {
		return err
	}

	gitURL := resolveSpeckitGitURL(config)
	integration := resolveSpeckitIntegration(config)
	fromSpec := speckitFromSpec(gitURL, tag)

	args := []string{
		"--from",
		fromSpec,
		CmdSpecify,
		"init",
		"--here",
		"--force",
		"--integration",
		integration,
	}

	// Reuse a gh-issued token when no env token is set so uvx's git fetch
	// shares the higher 5000-req/hr authenticated limit.
	if os.Getenv("GH_TOKEN") == "" && os.Getenv("GITHUB_TOKEN") == "" {
		if ghToken := getGitHubTokenFromGH(); ghToken != "" {
			utils.Info("Using GitHub CLI authentication for higher rate limits")
			os.Setenv("GH_TOKEN", ghToken) //nolint:errcheck,gosec // Best effort, G104 acknowledged
			defer os.Unsetenv("GH_TOKEN")  //nolint:errcheck // Cleanup
		} else {
			utils.Warn("GitHub CLI not available - using unauthenticated access (60 requests/hour)")
			utils.Info("Install gh CLI and run 'gh auth login' for higher rate limits")
		}
	}

	return GetRunner().RunCmd(CmdUVX, args...)
}

// getGitHubTokenFromGH attempts to get a GitHub token from the gh CLI
func getGitHubTokenFromGH() string {
	// Check if gh is available
	if !utils.CommandExists("gh") {
		return ""
	}

	// Try to get the auth token
	output, err := GetRunner().RunCmdOutput("gh", "auth", "token")
	if err != nil {
		return ""
	}

	return strings.TrimSpace(output)
}

// updateSpeckitVersionFile writes version tracking information to the version file
func updateSpeckitVersionFile(config *Config, oldVersion, newVersion, backupPath string) error {
	versionFile := config.Speckit.VersionFile
	if versionFile == "" {
		versionFile = DefaultSpeckitVersionFile
	}

	// Ensure the directory exists
	versionDir := filepath.Dir(versionFile)
	if err := os.MkdirAll(versionDir, fileops.PermDir); err != nil { //nolint:gosec // G301: project directory, readable like the rest of the repository
		return fmt.Errorf("failed to create version file directory: %w", err)
	}

	timestamp := time.Now().Format(time.RFC3339)
	content := fmt.Sprintf(`version=%s
last_upgrade=%s
constitution_backup=%s
previous_version=%s
upgrade_method=automated
`, newVersion, timestamp, backupPath, oldVersion)

	if err := os.WriteFile(versionFile, []byte(content), fileops.PermFile); err != nil { //nolint:gosec // G306: a repository file, readable like the other speckit files
		return fmt.Errorf("failed to write version file: %w", err)
	}

	return nil
}

// cleanOldSpeckitBackups removes old constitution backups, keeping only the most recent N
//
//nolint:gocognit,gocyclo // File management with multiple conditional checks
func cleanOldSpeckitBackups(config *Config) error {
	backupDir := config.Speckit.BackupDir
	if backupDir == "" {
		backupDir = DefaultSpeckitBackupDir
	}

	backupsToKeep := config.Speckit.BackupsToKeep
	if backupsToKeep <= 0 {
		backupsToKeep = DefaultSpeckitBackupsToKeep
	}

	// Check if backup directory exists
	if _, err := os.Stat(backupDir); err != nil {
		if os.IsNotExist(err) {
			return nil // No backups to clean
		}
		return fmt.Errorf("failed to stat backup directory: %w", err)
	}

	// Read backup directory
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return fmt.Errorf("failed to read backup directory: %w", err)
	}

	// Filter for constitution backup files
	var backups []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasPrefix(entry.Name(), "constitution.backup.") && strings.HasSuffix(entry.Name(), ".md") {
			backups = append(backups, entry.Name())
		}
	}

	// Sort backups by name (timestamp-based names sort chronologically)
	slices.Sort(backups)

	// Delete old backups if we have more than backupsToKeep
	if len(backups) <= backupsToKeep {
		return nil // Nothing to clean
	}

	toDelete := len(backups) - backupsToKeep
	for i := range toDelete {
		backupPath := filepath.Join(backupDir, backups[i])
		if err := os.Remove(backupPath); err != nil {
			utils.Warn("Failed to delete old backup: %s", backups[i])
		}
	}

	return nil
}

// printSpeckitUpgradeSummary prints the upgrade summary
func printSpeckitUpgradeSummary(oldVersion, newVersion, backupPath string) {
	utils.Info("")
	utils.Success("Spec-Kit upgrade complete!")
	utils.Info("")
	utils.Info("Version: %s -> %s", oldVersion, newVersion)
	if backupPath != "" {
		utils.Info("Constitution backup: %s", backupPath)
	}
	utils.Warn("Review .specify/memory/constitution.md for any changes")
	utils.Info("")
}
