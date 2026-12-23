package registry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/httpclient"
	"github.com/albertocavalcante/bz/internal/registry"
)

var (
	pingFormat string
)

// HTTP client configuration for ping
const (
	pingTimeout = 10 * time.Second
)

// Ping status constants.
const (
	pingStatusOK    = "ok"
	pingStatusError = "error"
)

var pingCmd = &cobra.Command{
	Use:   "ping [registry-url]",
	Short: "Check registry availability",
	Long: `Check if a Bazel module registry is available and responding.

Performs a health check by making an HTTP request to the registry
and measuring the response time.

Without an argument it checks the effective registry, the one every bz command
uses, and prints where that value came from: --registry, BZ_REGISTRY, a config
file, or the default Bazel Central Registry (BCR). An argument names the
registry instead of BZ_REGISTRY and config files, but not together with
--registry. The registry is an http:// or https:// URL, or a bare host name, which gets
https://. A URL with a query or fragment, a file:// URL and a local path are
refused.

Examples:
  bz registry ping                          # Check default BCR
  bz registry ping https://my.registry      # Check specific registry
  bz registry ping --format=json            # Output as JSON`,
	Args:          cmdutil.AtMostOne("registry"),
	RunE:          runPing,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configurePingCmd() {
	cmdutil.AddFormatFlag(pingCmd, &pingFormat)
	Cmd.AddCommand(pingCmd)
}

// pingResult holds the result of a ping operation
type pingResult struct {
	Registry       string `json:"registry"`
	Source         string `json:"source"`
	Status         string `json:"status"`
	ResponseTimeMs int64  `json:"response_time_ms"`
	Error          string `json:"error,omitempty"`
	// Note is set for a reachable registry that lacks the optional
	// bazel_registry.json.
	Note string `json:"note,omitempty"`
}

func runPing(cmd *cobra.Command, args []string) error {
	if err := cli.CheckOfflineAllowed("registry ping"); err != nil {
		return err
	}

	ctx := cmdutil.CommandContext(cmd)

	registryURL, src, err := pingRegistry(args)
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	// Perform the ping
	result := ping(ctx, registryURL)
	result.Source = src

	if pingFormat == cmdutil.FormatJSON {
		return printPingJSON(out, result)
	}
	return printPingText(out, result)
}

// pingRegistry returns the registry to ping and the words naming where it
// came from. The argument beats BZ_REGISTRY and config files, but not a
// --registry given in the same command, which would contradict it.
func pingRegistry(args []string) (url, source string, err error) {
	if len(args) > 0 {
		if cli.Global.Registry != "" {
			return "", "", errors.New("the registry is given twice: as the argument and with --registry\n" +
				"help: drop one of them")
		}
		source = "the registry argument"
		url, err = normalizeURL(source, args[0])
		return url, source, err
	}
	url, src, err := cli.Registry()
	if err != nil {
		return "", "", err
	}
	url, err = normalizeURL(src.String(), url)
	return url, src.String(), err
}

// pingHelp is the help line for a registry ping cannot check.
const pingHelp = "help: give https://host[:port]/path, or a bare host name"

// normalizeURL checks the registry to ping with the rules for every
// registry value (bzconfig.NormalizeRegistry), after giving a bare host name
// the https:// scheme, and returns it without a trailing slash. Ping makes
// HTTP requests, so a file registry or local path is refused. Every error ends
// with ping's own help line, not the shared one that offers file forms.
func normalizeURL(source, raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if !strings.Contains(v, "://") && !strings.HasPrefix(v, "/") && !isWindowsDrivePath(v) {
		v = "https://" + v
	}
	v, err := bzconfig.NormalizeRegistry(source, v)
	if err != nil {
		msg, _, _ := strings.Cut(err.Error(), "\nhelp: ")
		return "", errors.New(msg + "\n" + pingHelp)
	}
	if !strings.HasPrefix(v, "https://") && !strings.HasPrefix(v, "http://") {
		return "", fmt.Errorf("invalid registry in %s: %q is not an http:// or https:// registry, and ping checks one over HTTP\n%s",
			source, bzconfig.DisplayPath(v), pingHelp)
	}
	return strings.TrimSuffix(v, "/"), nil
}

// isWindowsDrivePath reports whether p starts with a drive letter and a path
// separator (C:\reg, C:/reg).
func isWindowsDrivePath(p string) bool {
	return len(p) >= 3 && (p[1] == ':') && (p[2] == '\\' || p[2] == '/') && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z')
}

// pingMissingMarkerNote is shown for a reachable registry without the
// optional bazel_registry.json.
const pingMissingMarkerNote = "no " + registry.MarkerFile + " (optional)"

// ping performs the actual health check
func ping(ctx context.Context, registryURL string) pingResult {
	result := pingResult{
		Registry: httpclient.DisplayURL(registryURL),
	}

	probe := registry.Probe(ctx, registryURL, "", pingTimeout)
	result.ResponseTimeMs = probe.Elapsed.Milliseconds()

	switch {
	case probe.RequestErr != nil:
		result.Status = pingStatusError
		result.Error = fmt.Sprintf("failed to create request: %v", httpclient.RedactError(probe.RequestErr))
	case probe.Err != nil:
		result.Status = pingStatusError
		result.Error = fmt.Sprintf("connection failed: %v", httpclient.RedactError(probe.Err))
	case probe.Reachable:
		result.Status = pingStatusOK
		if probe.MarkerMissing {
			result.Note = pingMissingMarkerNote
		}
	default:
		result.Status = pingStatusError
		result.Error = fmt.Sprintf("HTTP %d", probe.StatusCode)
	}
	return result
}

func printPingText(w io.Writer, result pingResult) error {
	fmt.Fprintf(w, "Registry: %s (set by %s)\n", result.Registry, result.Source)

	if result.Status == pingStatusOK {
		fmt.Fprintf(w, "Status: OK\n")
		if result.Note != "" {
			fmt.Fprintf(w, "Note: %s\n", result.Note)
		}
	} else {
		fmt.Fprintf(w, "Status: ERROR\n")
		if result.Error != "" {
			fmt.Fprintf(w, "Error: %s\n", result.Error)
		}
	}

	fmt.Fprintf(w, "Response time: %dms\n", result.ResponseTimeMs)

	// Return error for non-ok status to set exit code
	if result.Status != pingStatusOK {
		return fmt.Errorf("registry unavailable: %s", result.Error)
	}
	return nil
}

func printPingJSON(w io.Writer, result pingResult) error {
	if err := cmdutil.WriteJSON(w, result); err != nil {
		return fmt.Errorf("failed to encode JSON: %w", err)
	}

	// Return error for non-ok status to set exit code
	if result.Status != pingStatusOK {
		return fmt.Errorf("registry unavailable: %s", result.Error)
	}
	return nil
}
