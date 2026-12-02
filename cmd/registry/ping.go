package registry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/httpclient"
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

If no registry URL is provided, checks the default Bazel Central Registry (BCR).
The registry is an http:// or https:// URL, or a bare host name, which gets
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
	Status         string `json:"status"`
	ResponseTimeMs int64  `json:"response_time_ms"`
	Error          string `json:"error,omitempty"`
}

func runPing(cmd *cobra.Command, args []string) error {
	if err := cli.CheckCommandAllowed("ping"); err != nil {
		return err
	}
	if err := cli.CheckOfflineAllowed("registry ping"); err != nil {
		return err
	}

	ctx := cmdutil.CommandContext(cmd)

	// Determine registry URL
	registryURL, source := defaultRegistryURL, "the default registry"
	if globalRegistry := cli.GetRegistry(); globalRegistry != "" {
		registryURL, source = globalRegistry, "flag --registry or BZ_REGISTRY"
	}
	if len(args) > 0 {
		registryURL, source = args[0], "the registry argument"
	}

	registryURL, err := normalizeURL(source, registryURL)
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()

	// Perform the ping
	result := ping(ctx, registryURL)

	if pingFormat == cmdutil.FormatJSON {
		return printPingJSON(out, result)
	}
	return printPingText(out, result)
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

// bazelRegistryJSON is the standard marker file for BCR-compatible registries
const bazelRegistryJSON = "bazel_registry.json"

// ping performs the actual health check
func ping(ctx context.Context, registryURL string) pingResult {
	result := pingResult{
		Registry: httpclient.DisplayURL(registryURL),
	}

	// Create HTTP client with timeout
	client := &http.Client{
		Timeout: pingTimeout,
	}

	// Use bazel_registry.json as the health check endpoint
	// This is the standard marker file for BCR-compatible registries
	checkURL := registryURL + "/" + bazelRegistryJSON

	// Create request with context
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, checkURL, nil)
	if err != nil {
		result.Status = pingStatusError
		result.Error = fmt.Sprintf("failed to create request: %v", httpclient.RedactError(err))
		return result
	}

	// Measure response time
	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start)

	result.ResponseTimeMs = elapsed.Milliseconds()

	if err != nil {
		result.Status = pingStatusError
		result.Error = fmt.Sprintf("connection failed: %v", httpclient.RedactError(err))
		return result
	}

	// 405 means HEAD is not supported. Retry with GET before deciding status.
	if resp.StatusCode == http.StatusMethodNotAllowed {
		_ = resp.Body.Close()
		req, _ = http.NewRequestWithContext(ctx, http.MethodGet, checkURL, nil)
		start = time.Now()
		resp, err = client.Do(req)
		elapsed = time.Since(start)
		result.ResponseTimeMs = elapsed.Milliseconds()

		if err != nil {
			result.Status = pingStatusError
			result.Error = fmt.Sprintf("connection failed: %v", httpclient.RedactError(err))
			return result
		}
	}
	defer resp.Body.Close()

	// Check for successful response.
	// Accept 200 OK and 403 Forbidden (some registries block reads but are still "up").
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusForbidden {
		result.Status = pingStatusOK
		return result
	}

	result.Status = pingStatusError
	result.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
	return result
}

func printPingText(w io.Writer, result pingResult) error {
	fmt.Fprintf(w, "Registry: %s\n", result.Registry)

	if result.Status == pingStatusOK {
		fmt.Fprintf(w, "Status: OK\n")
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
