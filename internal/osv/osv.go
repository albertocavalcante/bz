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
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/albertocavalcante/bz/internal/httpclient"
)

// DefaultAPIURL is the default OSV API endpoint.
const DefaultAPIURL = "https://api.osv.dev/v1/query"

// HTTP client limits.
const (
	requestTimeout   = 30 * time.Second
	maxResponseBytes = 32 << 20
	// maxErrorBodyShown bounds the part of an error response put in a message.
	maxErrorBodyShown = 512
	// One query, across all its pages, is bounded in pages, time and bytes.
	// Measured on 2026-12-01: Debian:12 linux@6.1.38-1 is 65 MB in 6 pages
	// and 46 s, the largest answer that fits; Ubuntu's linux package is over
	// 1.8 GB in more than 30 pages, which no limit here could hold.
	maxPages      = 100
	maxQueryTime  = 5 * time.Minute
	maxQueryBytes = 256 << 20
)

// errTooLarge marks a response that does not fit the bytes left to read.
var errTooLarge = errors.New("response too large")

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
	Link     string   `json:"link,omitempty"`
	// Affected and Ranges are the queried package's affected versions and
	// ranges, which decide whether a version is affected
	// (https://ossf.github.io/osv-schema/#evaluation).
	Affected []string `json:"affected_versions,omitempty"`
	Ranges   []Range  `json:"ranges,omitempty"`
}

// QueryRequest represents a request to the OSV API.
type QueryRequest struct {
	Package   Package `json:"package"`
	Version   string  `json:"version,omitempty"`
	PageToken string  `json:"page_token,omitempty"`
}

// Package identifies a package for vulnerability lookup.
type Package struct {
	Name      string `json:"name"`
	Ecosystem string `json:"ecosystem"`
}

// QueryResponse represents the OSV API response.
type QueryResponse struct {
	Vulns         []osvVuln `json:"vulns"`
	NextPageToken string    `json:"next_page_token,omitempty"`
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
	Package  Package       `json:"package"`
	Ranges   []Range       `json:"ranges"`
	Versions []string      `json:"versions"`
	Severity []osvSeverity `json:"severity"`
}

// Range is an affected range: a timeline of events in versions of its Type
// (https://ossf.github.io/osv-schema/#affectedranges-field).
type Range struct {
	Type   string  `json:"type"`
	Events []Event `json:"events"`
}

// Event is one point of a range's timeline; exactly one field is set.
type Event struct {
	Introduced   string `json:"introduced,omitempty"`
	Fixed        string `json:"fixed,omitempty"`
	LastAffected string `json:"last_affected,omitempty"`
	Limit        string `json:"limit,omitempty"`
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
	// queryTime and queryBytes bound one query across its pages.
	queryTime  time.Duration
	queryBytes int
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
		apiURL:     DefaultAPIURL,
		queryTime:  maxQueryTime,
		queryBytes: maxQueryBytes,
		httpClient: &http.Client{
			Timeout:       requestTimeout,
			Transport:     httpclient.Transport(),
			CheckRedirect: redirectPolicy.CheckRedirect,
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// redirectPolicy is the OSV client's redirect rule. The default endpoint is
// https and does not redirect, so a redirect is a proxy or an attacker choosing
// where the package name and version go. The error stays one line (no Help)
// because bz audit prints it once per module.
var redirectPolicy = httpclient.RedirectPolicy{Subject: "OSV API"}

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

	// OSV paginates a long answer, by size or after 20 seconds, so even an
	// empty page may be followed by more
	// (https://google.github.io/osv.dev/post-v1-query/#pagination).
	qctx, cancel := context.WithTimeout(ctx, c.queryTime)
	defer cancel()
	var vulns []osvVuln
	seen := map[string]bool{}
	read := 0
	for pages := 0; pages < maxPages; pages++ {
		limit := min(maxResponseBytes, c.queryBytes-read)
		page, n, err := c.queryPage(qctx, req, limit)
		switch {
		case errors.Is(err, errTooLarge) && limit < maxResponseBytes:
			return nil, fmt.Errorf("OSV API answer exceeds the %d-byte limit across its %d pages; the results would be incomplete", c.queryBytes, pages+1)
		case errors.Is(err, errTooLarge):
			return nil, fmt.Errorf("OSV API response exceeds the %d-byte limit (a proxy or captive portal may be answering)", maxResponseBytes)
		case err != nil && ctx.Err() == nil && errors.Is(qctx.Err(), context.DeadlineExceeded):
			return nil, fmt.Errorf("OSV API answer did not finish within %s, after %d of its pages; the results would be incomplete", c.queryTime, pages)
		case err != nil:
			return nil, err
		}
		read += n
		vulns = append(vulns, page.Vulns...)
		if page.NextPageToken == "" {
			return convertVulns(vulns, req.Package), nil
		}
		if seen[page.NextPageToken] {
			return nil, errors.New("OSV API repeated a page token, so its answer would never end")
		}
		seen[page.NextPageToken] = true
		req.PageToken = page.NextPageToken
	}
	return nil, fmt.Errorf("OSV API answered with more than %d pages; the results would be incomplete", maxPages)
}

// queryPage sends one page of a query and reads at most limit bytes of it.
// It returns the page and the bytes read.
func (c *HTTPClient) queryPage(ctx context.Context, req QueryRequest, limit int) (QueryResponse, int, error) {
	var queryResp QueryResponse
	body, err := json.Marshal(req)
	if err != nil {
		return queryResp, 0, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiURL, bytes.NewReader(body))
	if err != nil {
		return queryResp, 0, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return queryResp, 0, fmt.Errorf("send request: %w", httpclient.RedactError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return queryResp, 0, statusError(resp)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return queryResp, 0, fmt.Errorf("read response: %w", err)
	}
	if len(data) > limit {
		return queryResp, 0, errTooLarge
	}
	if err := json.Unmarshal(data, &queryResp); err != nil {
		return queryResp, 0, fmt.Errorf("decode response: %w", err)
	}
	return queryResp, len(data), nil
}

// statusError describes a non-200 response. The body is untrusted text of
// unbounded size, so at most maxErrorBodyShown bytes of it are shown, cut at a character
// boundary. The text is returned as received: whoever prints the error escapes it
// for their output (bz audit does, for the terminal and for JSON).
func statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyShown+1))
	note := ""
	if len(body) > maxErrorBodyShown {
		cut := maxErrorBodyShown
		// A character is at most UTFMax bytes: back off at most that far, so
		// a body that is not UTF-8 is cut where it is rather than emptied.
		for i := 0; i < utf8.UTFMax-1 && !utf8.RuneStart(body[cut]); i++ {
			cut--
		}
		body = body[:cut]
		note = fmt.Sprintf(" (body truncated to %d bytes)", cut)
	}
	body = bytes.TrimRight(body, " \t\r\n")
	return fmt.Errorf("OSV API returned status %d: %s%s", resp.StatusCode, body, note)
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

		for _, a := range v.Affected {
			if a.Package == pkg {
				vuln.Affected = append(vuln.Affected, a.Versions...)
				vuln.Ranges = append(vuln.Ranges, a.Ranges...)
			}
		}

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
