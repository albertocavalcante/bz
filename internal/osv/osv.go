// Package osv provides a client for querying the Open Source Vulnerabilities (OSV) API.
//
// OSV has no Bazel ecosystem: records are filed under upstream package names
// (https://ossf.github.io/osv-schema/#affectedpackage-field), so the caller must
// supply one; a Bazel module name is generally not an upstream package name.
package osv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/albertocavalcante/bz/internal/bzconfig"
)

// DefaultAPIURL is the default OSV API endpoint.
const DefaultAPIURL = "https://api.osv.dev/v1/query"

// HTTP client limits.
const (
	requestTimeout   = 30 * time.Second
	maxRedirects     = 10 // net/http's default
	maxResponseBytes = 32 << 20
	// maxErrorBodyShown bounds the part of an error response put in a message.
	maxErrorBodyShown = 512
)

// Severity levels for vulnerabilities.
type Severity string

const (
	SeverityCritical Severity = "CRITICAL"
	SeverityHigh     Severity = "HIGH"
	SeverityMedium   Severity = "MEDIUM"
	SeverityLow      Severity = "LOW"
	SeverityNone     Severity = "NONE" // a CVSS score of 0.0
	SeverityUnknown  Severity = "UNKNOWN"
)

// SeverityOrder returns the severity level as an integer for comparison.
// Higher values indicate more severe vulnerabilities.
func (s Severity) Order() int {
	switch s {
	case SeverityCritical:
		return 4
	case SeverityHigh:
		return 3
	case SeverityMedium:
		return 2
	case SeverityLow:
		return 1
	default:
		return 0
	}
}

// ParseSeverity converts a string to a Severity, case-insensitively.
func ParseSeverity(s string) Severity {
	switch strings.ToUpper(s) {
	case "CRITICAL":
		return SeverityCritical
	case "HIGH":
		return SeverityHigh
	case "MEDIUM":
		return SeverityMedium
	case "LOW":
		return SeverityLow
	default:
		return SeverityUnknown
	}
}

// Vulnerability represents a single security vulnerability from OSV.
type Vulnerability struct {
	ID       string   `json:"id"`
	Summary  string   `json:"summary"`
	Details  string   `json:"details"`
	Severity Severity `json:"severity"`
	Aliases  []string `json:"aliases,omitempty"`
	Fixed    string   `json:"fixed,omitempty"`
	Link     string   `json:"link,omitempty"`
	Affected []string `json:"affected_versions,omitempty"`
}

// QueryRequest represents a request to the OSV API.
type QueryRequest struct {
	Package Package `json:"package"`
	Version string  `json:"version,omitempty"`
}

// Package identifies a package for vulnerability lookup.
type Package struct {
	Name      string `json:"name"`
	Ecosystem string `json:"ecosystem"`
}

// QueryResponse represents the OSV API response.
type QueryResponse struct {
	Vulns []osvVuln `json:"vulns"`
}

// osvVuln is the internal representation matching the OSV API schema.
type osvVuln struct {
	ID         string        `json:"id"`
	Summary    string        `json:"summary"`
	Details    string        `json:"details"`
	Aliases    []string      `json:"aliases"`
	Severity   []osvSeverity `json:"severity"`
	Affected   []osvAffected `json:"affected"`
	References []osvRef      `json:"references"`
	// DatabaseSpecific is decoded only for databases whose format bz knows.
	DatabaseSpecific json.RawMessage `json:"database_specific"`
}

type osvSeverity struct {
	Type  string `json:"type"`
	Score string `json:"score"`
}

type osvAffected struct {
	Package struct {
		Name      string `json:"name"`
		Ecosystem string `json:"ecosystem"`
	} `json:"package"`
	Ranges   []osvRange    `json:"ranges"`
	Versions []string      `json:"versions"`
	Severity []osvSeverity `json:"severity"`
}

type osvRange struct {
	Type   string     `json:"type"`
	Events []osvEvent `json:"events"`
}

type osvEvent struct {
	Introduced string `json:"introduced,omitempty"`
	Fixed      string `json:"fixed,omitempty"`
}

type osvRef struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// Client is the interface for querying vulnerabilities.
type Client interface {
	// Query checks a package for known vulnerabilities.
	// name is the OSV package name within the given, non-empty ecosystem.
	Query(ctx context.Context, name, version, ecosystem string) ([]Vulnerability, error)
}

// HTTPClient implements Client using the OSV HTTP API.
type HTTPClient struct {
	apiURL     string
	httpClient *http.Client
}

// ClientOption configures an HTTPClient.
type ClientOption func(*HTTPClient)

// WithAPIURL sets a custom API URL.
func WithAPIURL(url string) ClientOption {
	return func(c *HTTPClient) {
		c.apiURL = url
	}
}

// WithHTTPClient sets a custom HTTP client.
func WithHTTPClient(hc *http.Client) ClientOption {
	return func(c *HTTPClient) {
		c.httpClient = hc
	}
}

// NewClient creates a new OSV API client.
func NewClient(opts ...ClientOption) *HTTPClient {
	c := &HTTPClient{
		apiURL: DefaultAPIURL,
		httpClient: &http.Client{
			Timeout:       requestTimeout,
			Transport:     newTransport(),
			CheckRedirect: sameOriginRedirect,
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// newTransport returns a transport private to one client. http.DefaultTransport
// is shared by the whole process and anything can flush it with
// CloseIdleConnections, failing in-flight requests. A default replaced by
// another RoundTripper cannot be cloned and is used as is, so the
// request-counting spy in cmd/offline_test.go keeps seeing the requests.
func newTransport() http.RoundTripper {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	return http.DefaultTransport
}

// sameOriginRedirect follows a redirect only within the scheme, host and port
// of the original request. api.osv.dev does not redirect, so anything else is
// a proxy or an attacker choosing where the package name and version go.
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if origin(req.URL) != origin(via[0].URL) {
		return fmt.Errorf("redirect leaves the OSV API origin: %s -> %s\n"+
			"note: only redirects within the same scheme, host and port are followed; api.osv.dev does not redirect\n"+
			"help: check for a proxy or captive portal on this network",
			quoteURL(via[0].URL.String()), quoteURL(req.URL.String()))
	}
	return nil
}

// origin returns scheme://host:port with the default port made explicit.
func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return strings.ToLower(u.Scheme) + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// displayURL redacts credentials and drops the query and fragment, which may
// hold secrets. A string that does not parse is cut at the first '?' or '#'.
func displayURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		if i := strings.IndexAny(raw, "?#"); i >= 0 {
			raw = raw[:i]
		}
		return bzconfig.RedactURL(raw)
	}
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = "", false, "", ""
	return bzconfig.RedactURL(u.String())
}

// quoteURL quotes a URL for a message; %q escapes the control and
// bidirectional characters a Location header from the network may carry.
func quoteURL(raw string) string {
	return fmt.Sprintf("%q", displayURL(raw))
}

// redactTransportError copies URL errors with display-safe URLs while
// preserving the cause for errors.Is and errors.As.
func redactTransportError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	return &url.Error{Op: urlErr.Op, URL: displayURL(urlErr.URL), Err: redactTransportError(urlErr.Err)}
}

// Query checks a package for known vulnerabilities. The ecosystem is required.
func (c *HTTPClient) Query(ctx context.Context, name, version, ecosystem string) ([]Vulnerability, error) {
	if ecosystem == "" {
		return nil, errors.New("ecosystem is required")
	}

	req := QueryRequest{
		Package: Package{
			Name:      name,
			Ecosystem: ecosystem,
		},
		Version: version,
	}

	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", redactTransportError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError(resp)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if len(data) > maxResponseBytes {
		return nil, fmt.Errorf("OSV API response exceeds the %d-byte limit", maxResponseBytes)
	}
	var queryResp QueryResponse
	if err := json.Unmarshal(data, &queryResp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return convertVulns(queryResp.Vulns, req.Package), nil
}

// statusError describes a non-200 response. The body is untrusted text of
// unbounded size, so at most maxErrorBodyShown bytes of it are shown, quoted.
func statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyShown+1))
	note := ""
	if len(body) > maxErrorBodyShown {
		body = body[:maxErrorBodyShown]
		note = fmt.Sprintf(" (body truncated to %d bytes)", maxErrorBodyShown)
	}
	return fmt.Errorf("OSV API returned status %d: %s%s", resp.StatusCode, escapeText(body), note)
}

// escapeText escapes control and bidirectional characters so remote text
// cannot drive the terminal; printable text is left as is.
func escapeText(b []byte) string {
	q := strconv.Quote(string(b))
	return q[1 : len(q)-1]
}

// convertVulns transforms OSV API vulnerabilities, found for pkg, to our internal format.
func convertVulns(vulns []osvVuln, pkg Package) []Vulnerability {
	result := make([]Vulnerability, 0, len(vulns))
	for i := range vulns {
		v := &vulns[i]
		vuln := Vulnerability{
			ID:      v.ID,
			Summary: v.Summary,
			Details: v.Details,
			Aliases: v.Aliases,
		}

		vuln.Severity = recordSeverity(v, pkg)

		// Find fixed version
		vuln.Fixed = findFixedVersion(v.Affected)

		// Find reference link
		for _, ref := range v.References {
			if ref.Type == "ADVISORY" || ref.Type == "WEB" {
				vuln.Link = ref.URL
				break
			}
		}
		if vuln.Link == "" && len(v.References) > 0 {
			vuln.Link = v.References[0].URL
		}

		result = append(result, vuln)
	}
	return result
}

// findFixedVersion extracts the fixed version from affected ranges.
func findFixedVersion(affected []osvAffected) string {
	for _, a := range affected {
		for _, r := range a.Ranges {
			for _, e := range r.Events {
				if e.Fixed != "" {
					return e.Fixed
				}
			}
		}
	}
	return ""
}
