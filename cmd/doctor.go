package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/display"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

// Status constants for DoctorCheck.
const (
	statusPass    = "pass"
	statusFail    = "fail"
	statusWarn    = "warn"
	statusSkipped = "skipped"
)

var (
	doctorFormat string
)

// defaultDoctorRegistryURL is the default registry to check, can be overridden for testing.
var defaultDoctorRegistryURL = registry.DefaultBCR

// CommandRunner interface for running external commands (allows mocking in tests).
type CommandRunner interface {
	LookPath(name string) (string, error)
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// RealCommandRunner implements CommandRunner using os/exec.
type RealCommandRunner struct{}

// LookPath finds an executable in PATH.
func (r *RealCommandRunner) LookPath(name string) (string, error) {
	return exec.LookPath(name)
}

// Run executes a command and returns its output. BAZELISK_SKIP_WRAPPER keeps
// Bazelisk from running the workspace's tools/bazel script, which an untrusted
// checkout controls; Bazelisk reads the environment before any .bazeliskrc
// (bazelisk v1.31.0, core/core.go, maybeDelegateToWrapperFromDir).
func (r *RealCommandRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "BAZELISK_SKIP_WRAPPER=1")
	output, err := cmd.CombinedOutput()
	return string(output), err
}

// commandRunner is the global command runner, can be overridden for testing.
var commandRunner CommandRunner = &RealCommandRunner{}

// DoctorCheck represents the result of a single check.
type DoctorCheck struct {
	Name       string `json:"name"`
	Status     string `json:"status"` // "pass", "fail", "warn" or "skipped"
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

// DoctorResult represents the complete doctor output.
type DoctorResult struct {
	Checks       []DoctorCheck `json:"checks"`
	IssueCount   int           `json:"issue_count"`
	WarningCount int           `json:"warning_count"`
}

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Args:  cmdutil.NoArgs,
	Short: "Check Bazel/bzlmod setup and diagnose common issues",
	Long: `Performs health checks on your Bazel/bzlmod setup and provides
suggestions for fixing any issues found.

Checks performed:
  - Bazel installation and version: "bazel --version", which Bazelisk may
    answer by downloading the selected release (not run in offline mode).
    Bazelisk never runs the workspace's tools/bazel wrapper; Bazel's packaged
    launcher (for example from apt) still runs it.
  - bz configuration: the config files and BZ_* variables load
  - MODULE.bazel, searched upward from the current directory; its directory
    is the workspace root for the next checks
  - .bazelversion in the workspace root (a warning when missing)
  - Bzlmod status from the workspace .bazelrc and the files it imports
  - Registry connectivity (skipped in offline mode or with an invalid
    configuration)

Examples:
  bz doctor
  bz doctor --format=json`,
	RunE:          runDoctor,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configureDoctorCmd() {
	cmdutil.AddFormatFlag(doctorCmd, &doctorFormat)
	rootCmd.AddCommand(doctorCmd)
}

func runDoctor(cmd *cobra.Command, args []string) error {
	ctx := cmdutil.CommandContext(cmd)

	out := cmd.OutOrStdout()

	// Print header (non-JSON only)
	if doctorFormat != cmdutil.FormatJSON {
		fmt.Fprintln(out, "Checking Bazel setup...")
		fmt.Fprintln(out)
	}

	bazelCheck, bazelVersion := checkBazelInstalled(ctx, out)
	configCheck := checkConfig(out)
	moduleCheck, root := checkModuleBazel(out)
	versionFileCheck, pinned := checkBazelVersion(out, root)
	if bazelVersion == "" {
		bazelVersion = pinned
	}
	checks := []DoctorCheck{
		bazelCheck,
		configCheck,
		moduleCheck,
		versionFileCheck,
		checkBzlmodEnabled(out, root, bazelVersion),
		checkRegistryConnectivity(ctx, out),
	}

	result := DoctorResult{Checks: checks}
	for i := range checks {
		switch checks[i].Status {
		case statusFail:
			result.IssueCount++
		case statusWarn:
			result.WarningCount++
		}
	}

	// Output results
	if doctorFormat == cmdutil.FormatJSON {
		return printDoctorJSON(out, result)
	}
	return printDoctorText(out, result)
}

// checkConfig reports a configuration that fails to load as a failed check,
// so doctor can diagnose the problem that stops every other command.
func checkConfig(out io.Writer) DoctorCheck {
	check := DoctorCheck{Name: "config"}
	cfg, err := cli.Effective()
	if err != nil {
		check.Status = statusFail
		msg, help, _ := strings.Cut(formatError(err), "\nhelp: ")
		check.Message = "configuration: " + msg
		check.Suggestion = help
		if doctorFormat != cmdutil.FormatJSON {
			printCheckFail(out, check.Message, check.Suggestion)
		}
		return check
	}
	check.Status = statusPass
	check.Message = "Configuration loaded; network mode " + string(cfg.Network.Mode)
	if src := cfg.Source(bzconfig.KeyMode); src.Layer != bzconfig.LayerDefault {
		check.Message += " (set by " + src.String() + ")"
	}
	if ignored := cli.IgnoredSystemConfig(); ignored != "" {
		check.Message += fmt.Sprintf(" (%s is not read: bz reads no system config on Windows)", bzconfig.DisplayPath(ignored))
		check.Suggestion = "move its settings to your user config " + bzconfig.DisplayPath(cli.UserConfigPath())
	}
	if doctorFormat != cmdutil.FormatJSON {
		printCheckPass(out, check.Message)
		if check.Suggestion != "" {
			fmt.Fprintf(out, "  %s %s\n", suggestionArrow(), check.Suggestion)
		}
	}
	return check
}

// checkBazelInstalled tells a missing bazel apart from one that fails, and
// shows why it failed: under Bazelisk an unknown .bazelversion makes
// "bazel --version" fail although bazel is installed. In offline mode bazel is
// not run, because Bazelisk can download the release it selects.
func checkBazelInstalled(ctx context.Context, out io.Writer) (DoctorCheck, string) {
	check := DoctorCheck{Name: "bazel_installed"}
	defer func() { printCheck(out, check) }()

	path, err := commandRunner.LookPath("bazel")
	if err != nil {
		check.Status = statusFail
		check.Message = "Bazel not found in PATH"
		check.Suggestion = "Install Bazelisk (https://github.com/bazelbuild/bazelisk), which provides the bazel command, or Bazel (https://bazel.build/install)"
		return check, ""
	}
	if offline, err := cli.EffectivelyOffline(); err != nil || offline {
		check.Status = statusSkipped
		check.Message = fmt.Sprintf("Bazel found at %s (version not checked: running bazel can download a release through Bazelisk, and the network mode is offline or unknown)", bzconfig.DisplayPath(path))
		return check, ""
	}

	output, err := commandRunner.Run(ctx, path, "--version")
	if err != nil {
		check.Status = statusFail
		check.Message = "bazel --version failed: " + lastLine(output, err)
		check.Suggestion = "Run 'bazel --version' to see the full error; with Bazelisk, check that .bazelversion names a Bazel release"
		return check, ""
	}

	version, err := parseBazelVersion(output)
	if err != nil {
		check.Status = statusFail
		check.Message = "Could not parse the Bazel version from: " + lastLine(output, nil)
		check.Suggestion = "Run 'bazel --version' manually to check"
		return check, ""
	}

	check.Status = statusPass
	check.Message = fmt.Sprintf("Bazel installed (%s)", version)
	return check, version
}

// lastLine returns the last non-empty line of a command's output for a
// message, escaped, or the error when there is no output. Bazelisk logs
// progress such as "Downloading ..." before the error that ends its output.
func lastLine(output string, err error) string {
	lines := strings.Split(output, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return display.Escape(line)
		}
	}
	if err != nil {
		return display.Escape(err.Error())
	}
	return "(no output)"
}

// checkModuleBazel searches upward for MODULE.bazel, like the other commands,
// and returns its directory as the workspace root ("." when there is none).
func checkModuleBazel(out io.Writer) (DoctorCheck, string) {
	check := DoctorCheck{Name: "module_bazel"}
	defer func() { printCheck(out, check) }()

	path, err := module.Find()
	if err != nil {
		check.Status = statusFail
		check.Message = display.Escape(err.Error())
		check.Suggestion = "Run 'bz init' to create one"
		return check, "."
	}
	check.Status = statusPass
	check.Message = "MODULE.bazel found (" + bzconfig.DisplayPath(path) + ")"
	return check, filepath.Dir(path)
}

// checkBazelVersion reads root/.bazelversion and returns the pinned version.
// A missing file is only a warning: Bazelisk then uses the latest release.
func checkBazelVersion(out io.Writer, root string) (DoctorCheck, string) {
	check := DoctorCheck{Name: "bazelversion_file"}
	defer func() { printCheck(out, check) }()

	path := filepath.Join(root, ".bazelversion")
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		check.Status = statusWarn
		check.Message = ".bazelversion not found in " + bzconfig.DisplayPath(root)
		check.Suggestion = "Bazelisk uses the latest Bazel release without it; add .bazelversion to pin one"
		return check, ""
	}
	if err != nil {
		check.Status = statusFail
		check.Message = "Could not read " + bzconfig.DisplayPath(path) + ": " + display.Escape(errors.Unwrap(err).Error())
		check.Suggestion = "Check the file's permissions"
		return check, ""
	}

	version, _, _ := strings.Cut(strings.TrimSpace(string(content)), "\n")
	version = strings.TrimSpace(version)
	if version == "" {
		check.Status = statusWarn
		check.Message = ".bazelversion is empty"
		check.Suggestion = "Bazelisk uses the latest Bazel release; write a version such as 7.4.1 to pin one"
		return check, ""
	}
	check.Status = statusPass
	check.Message = fmt.Sprintf(".bazelversion found (%s)", display.Escape(version))
	return check, version
}

// checkBzlmodEnabled reports what the workspace .bazelrc says about Bzlmod
// for builds, and falls back to the Bazel version's default. Bazel 9 ignores
// --enable_bzlmod (9.0.0 lists it as a no-op in
// bazel/rules/BazelRulesModule.java). User, system and --bazelrc files are not
// read.
func checkBzlmodEnabled(out io.Writer, root, bazelVersion string) DoctorCheck {
	check := DoctorCheck{Name: "bzlmod_enabled"}
	defer func() { printCheck(out, check) }()

	major := majorVersion(bazelVersion)
	setting, err := readBzlmodSetting(root, hostPlatform(runtime.GOOS))
	switch {
	case err != nil:
		check.Status = statusFail
		check.Message = "Cannot evaluate the workspace .bazelrc: " + err.Error()
		check.Suggestion = "Bazel reports the same problem; fix the file it names"
	case major >= 9:
		check.Status = statusPass
		check.Message = "Bzlmod enabled (always on in Bazel 9+)"
		if setting.set && !setting.enabled {
			check.Message = "Bzlmod enabled (always on in Bazel 9+; the setting at " + setting.where + " has no effect)"
		}
	case setting.uncertain != "":
		check.Status = statusWarn
		check.Message = "Bzlmod status unknown: " + setting.uncertain
		check.Suggestion = "Run 'bazel info --announce_rc' to see the options Bazel applies"
	case setting.set && setting.enabled:
		check.Status = statusPass
		check.Message = "Bzlmod enabled by " + setting.where
	case setting.set && major < 0:
		check.Status = statusWarn
		check.Message = "Bzlmod disabled by " + setting.where + " unless Bazel is 9 or newer, which ignores it; the Bazel version is not known"
	case setting.set:
		check.Status = statusFail
		check.Message = "Bzlmod disabled by " + setting.where
		check.Suggestion = "Remove the option that disables Bzlmod from that line"
	case major >= 7: // 7.0.0 made it the default (BuildLanguageOptions.java)
		check.Status = statusPass
		check.Message = "Bzlmod enabled (default in Bazel 7+; the workspace .bazelrc does not set it)"
	case major >= 0:
		check.Status = statusFail
		check.Message = fmt.Sprintf("Bzlmod not enabled: Bazel %s needs --enable_bzlmod", display.Escape(bazelVersion))
		check.Suggestion = "Add 'common --enable_bzlmod' to .bazelrc"
	default:
		check.Status = statusWarn
		check.Message = "Bzlmod status unknown: the Bazel version is not known and the workspace .bazelrc does not set --enable_bzlmod"
	}
	return check
}

func checkRegistryConnectivity(ctx context.Context, out io.Writer) DoctorCheck {
	check := DoctorCheck{
		Name: "registry_connectivity",
	}

	// Without a valid configuration the registry and mode are unknown, so
	// doctor must not reach out to a default one.
	offline, err := cli.EffectivelyOffline()
	if err != nil {
		check.Status = statusSkipped
		check.Message = "Registry connectivity (skipped: configuration is invalid)"
		if doctorFormat != cmdutil.FormatJSON {
			printCheckSkipped(out, check.Message)
		}
		return check
	}

	if offline {
		check.Status = statusSkipped
		check.Message = "Registry connectivity (skipped - offline mode)"
		if doctorFormat != cmdutil.FormatJSON {
			printCheckSkipped(out, check.Message)
		}
		return check
	}

	// Create HTTP client with timeout
	client := &http.Client{
		Timeout: 10 * time.Second,
	}

	// Ping the registry
	url := defaultDoctorRegistryURL + "/bazel_registry.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		check.Status = statusFail
		check.Message = "Registry unreachable"
		check.Suggestion = "Check your internet connection"
		if doctorFormat != cmdutil.FormatJSON {
			printCheckFail(out, check.Message, check.Suggestion)
		}
		return check
	}

	resp, err := client.Do(req)
	if err != nil {
		check.Status = statusFail
		check.Message = "Registry unreachable"
		check.Suggestion = "Check your internet connection"
		if doctorFormat != cmdutil.FormatJSON {
			printCheckFail(out, check.Message, check.Suggestion)
		}
		return check
	}
	defer resp.Body.Close()

	// Accept 200 OK and 403 Forbidden (some registries block HEAD requests but are still "up")
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusForbidden {
		// Extract hostname from registry URL
		registryHost := strings.TrimPrefix(defaultDoctorRegistryURL, "https://")
		registryHost = strings.TrimPrefix(registryHost, "http://")
		registryHost = strings.Split(registryHost, "/")[0]

		check.Status = statusPass
		check.Message = fmt.Sprintf("Registry reachable (%s)", registryHost)
		if doctorFormat != cmdutil.FormatJSON {
			printCheckPass(out, check.Message)
		}
		return check
	}

	check.Status = statusFail
	check.Message = fmt.Sprintf("Registry returned HTTP %d", resp.StatusCode)
	check.Suggestion = "The registry may be temporarily unavailable"
	if doctorFormat != cmdutil.FormatJSON {
		printCheckFail(out, check.Message, check.Suggestion)
	}
	return check
}

// printCheck prints a check in text mode.
func printCheck(out io.Writer, check DoctorCheck) {
	if doctorFormat == cmdutil.FormatJSON {
		return
	}
	switch check.Status {
	case statusPass:
		printCheckPass(out, check.Message)
	case statusSkipped:
		printCheckSkipped(out, check.Message)
	case statusWarn:
		fmt.Fprintf(out, "%s %s\n", cli.Warning("!"), check.Message)
		if check.Suggestion != "" {
			fmt.Fprintf(out, "  %s %s\n", suggestionArrow(), check.Suggestion)
		}
	default:
		printCheckFail(out, check.Message, check.Suggestion)
	}
}

func printCheckPass(out io.Writer, message string) {
	fmt.Fprintf(out, "%s %s\n", passSymbol(), message)
}

func printCheckFail(out io.Writer, message, suggestion string) {
	fmt.Fprintf(out, "%s %s\n", failSymbol(), message)
	if suggestion != "" {
		fmt.Fprintf(out, "  %s %s\n", suggestionArrow(), suggestion)
	}
}

func printCheckSkipped(out io.Writer, message string) {
	fmt.Fprintf(out, "%s %s\n", skippedSymbol(), message)
}

func skippedSymbol() string {
	return cli.Warning("\u2298") // Circled division slash / "skipped" symbol
}

func passSymbol() string {
	return cli.Success("\u2713") // Green checkmark
}

func failSymbol() string {
	return cli.Error("\u2717") // Red X mark
}

func suggestionArrow() string {
	return cli.Info("\u2192") // Blue right arrow
}

func printDoctorText(out io.Writer, result DoctorResult) error {
	fmt.Fprintln(out)
	if result.IssueCount == 0 && result.WarningCount == 0 {
		fmt.Fprintln(out, cli.Success("All checks passed!"))
		return nil
	}
	if result.IssueCount == 0 {
		fmt.Fprintln(out, cli.Success("No issues found ("+countNoun(result.WarningCount, "warning")+")"))
		return nil
	}

	fmt.Fprintln(out, cli.Warning(issuesFoundMessage(result.IssueCount)))
	return cmdutil.AlreadyReported(errors.New(issuesFoundMessage(result.IssueCount)))
}

func printDoctorJSON(out io.Writer, result DoctorResult) error {
	if err := cmdutil.WriteJSON(out, result); err != nil {
		return fmt.Errorf("failed to encode JSON: %w", err)
	}

	if result.IssueCount > 0 {
		return errors.New(issuesFoundMessage(result.IssueCount))
	}
	return nil
}

// issuesFoundMessage returns the singular or plural "N issue(s) found" text.
func issuesFoundMessage(n int) string {
	return countNoun(n, "issue") + " found"
}

func countNoun(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// parseBazelVersion extracts the version from bazel --version output.
func parseBazelVersion(output string) (string, error) {
	output = strings.TrimSpace(output)
	if output == "" {
		return "", fmt.Errorf("empty output")
	}

	// Try pattern "bazel X.Y.Z" or "Build label: X.Y.Z"
	patterns := []string{
		`bazel\s+(\d+\.\d+\.\d+(?:-[a-zA-Z0-9]+)?)`,
		`Build label:\s*(\d+\.\d+\.\d+(?:-[a-zA-Z0-9]+)?)`,
	}

	for _, pattern := range patterns {
		re := regexp.MustCompile(pattern)
		matches := re.FindStringSubmatch(output)
		if len(matches) >= 2 {
			return matches[1], nil
		}
	}

	return "", fmt.Errorf("could not parse version from output: %s", output)
}

// majorVersion returns the major number of a version such as "7.4.1", or -1
// for a version without one, such as "latest" in .bazelversion.
func majorVersion(version string) int {
	major, _, _ := strings.Cut(version, ".")
	n, err := strconv.Atoi(major)
	if err != nil || n < 0 {
		return -1
	}
	return n
}
