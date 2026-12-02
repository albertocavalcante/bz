package osv

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSeverity_Order(t *testing.T) {
	t.Parallel()
	tests := []struct {
		severity Severity
		order    int
	}{
		{SeverityCritical, 4},
		{SeverityHigh, 3},
		{SeverityMedium, 2},
		{SeverityLow, 1},
		{SeverityNone, 0},
		{SeverityUnknown, 0},
	}

	for _, tt := range tests {
		t.Run(string(tt.severity), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.order, tt.severity.Order())
		})
	}
}

func TestParseSeverity(t *testing.T) {
	t.Parallel()
	tests := []struct {
		input    string
		expected Severity
	}{
		{"critical", SeverityCritical},
		{"CRITICAL", SeverityCritical},
		{"Critical", SeverityCritical},
		{"high", SeverityHigh},
		{"HIGH", SeverityHigh},
		{"medium", SeverityMedium},
		{"MEDIUM", SeverityMedium},
		{"low", SeverityLow},
		{"LOW", SeverityLow},
		{"unknown", SeverityUnknown},
		{"", SeverityUnknown},
		{"foo", SeverityUnknown},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expected, ParseSeverity(tt.input))
		})
	}
}

func TestScoreToSeverity(t *testing.T) {
	t.Parallel()
	tests := []struct {
		score    float64
		expected Severity
	}{
		{10.0, SeverityCritical},
		{9.0, SeverityCritical},
		{8.9, SeverityHigh},
		{7.0, SeverityHigh},
		{6.9, SeverityMedium},
		{4.0, SeverityMedium},
		{3.9, SeverityLow},
		{0.1, SeverityLow},
		{0.0, SeverityNone},
	}

	for _, tt := range tests {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expected, scoreToSeverity(tt.score))
		})
	}
}

func TestHTTPClient_Query(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		response    QueryResponse
		statusCode  int
		wantVulns   int
		wantErr     bool
		errContains string
	}{
		{
			name: "no vulnerabilities",
			response: QueryResponse{
				Vulns: nil,
			},
			statusCode: http.StatusOK,
			wantVulns:  0,
		},
		{
			name: "single vulnerability",
			response: QueryResponse{
				Vulns: []osvVuln{
					{
						ID:      "GHSA-1234-5678-9abc",
						Summary: "Test vulnerability",
						Details: "This is a test vulnerability",
						Severity: []osvSeverity{
							{Type: "CVSS_V3", Score: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"},
						},
						Affected: []osvAffected{
							{
								Ranges: []Range{
									{
										Events: []Event{
											{Introduced: "0"},
											{Fixed: "1.0.1"},
										},
									},
								},
							},
						},
						References: []osvRef{
							{Type: "ADVISORY", URL: "https://example.com/advisory"},
						},
					},
				},
			},
			statusCode: http.StatusOK,
			wantVulns:  1,
		},
		{
			name: "multiple vulnerabilities",
			response: QueryResponse{
				Vulns: []osvVuln{
					{
						ID:      "GHSA-1111-2222-3333",
						Summary: "First vulnerability",
					},
					{
						ID:      "GHSA-4444-5555-6666",
						Summary: "Second vulnerability",
					},
				},
			},
			statusCode: http.StatusOK,
			wantVulns:  2,
		},
		{
			name:        "server error",
			statusCode:  http.StatusInternalServerError,
			wantErr:     true,
			errContains: "500",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// Verify request
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

				// Verify request body
				var req QueryRequest
				err := json.NewDecoder(r.Body).Decode(&req)
				require.NoError(t, err)
				assert.Equal(t, "test-module", req.Package.Name)
				assert.Equal(t, "Go", req.Package.Ecosystem) // Now expects Go since we specify it
				assert.Equal(t, "1.0.0", req.Version)

				w.WriteHeader(tt.statusCode)
				if tt.statusCode == http.StatusOK {
					json.NewEncoder(w).Encode(tt.response)
				}
			}))
			defer server.Close()

			client := NewClient(WithAPIURL(server.URL))
			// Explicitly specify ecosystem since "test-module" is not in the mapping
			vulns, err := client.Query(context.Background(), "test-module", "1.0.0", "Go")

			if tt.wantErr {
				require.Error(t, err)
				if tt.errContains != "" {
					assert.Contains(t, err.Error(), tt.errContains)
				}
				return
			}

			require.NoError(t, err)
			assert.Len(t, vulns, tt.wantVulns)
		})
	}
}

func TestHTTPClient_Query_ParsesVulnerabilityDetails(t *testing.T) {
	t.Parallel()
	response := QueryResponse{
		Vulns: []osvVuln{
			{
				ID:      "GHSA-test-1234-5678",
				Summary: "Remote code execution vulnerability",
				Details: "A detailed description of the vulnerability",
				Aliases: []string{"CVE-2024-1234"},
				Severity: []osvSeverity{
					{Type: "CVSS_V3", Score: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"},
				},
				Affected: []osvAffected{
					{
						Package: Package{Name: "other-module", Ecosystem: "Go"},
						Ranges:  []Range{{Type: "SEMVER", Events: []Event{{Introduced: "0"}}}},
					},
					{
						Package:  Package{Name: "test-module", Ecosystem: "Go"},
						Versions: []string{"0.5.0", "1.0.0"},
						Ranges: []Range{
							{
								Type: "SEMVER",
								Events: []Event{
									{Introduced: "0.5.0"},
									{Fixed: "1.2.3"},
								},
							},
						},
					},
				},
				References: []osvRef{
					{Type: "ADVISORY", URL: "https://github.com/security/advisories/GHSA-test"},
					{Type: "WEB", URL: "https://example.com/details"},
				},
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	client := NewClient(WithAPIURL(server.URL))
	vulns, err := client.Query(context.Background(), "test-module", "1.0.0", "Go")

	require.NoError(t, err)
	require.Len(t, vulns, 1)

	v := vulns[0]
	assert.Equal(t, "GHSA-test-1234-5678", v.ID)
	assert.Equal(t, "Remote code execution vulnerability", v.Summary)
	assert.Equal(t, "A detailed description of the vulnerability", v.Details)
	assert.Equal(t, []string{"CVE-2024-1234"}, v.Aliases)
	assert.Equal(t, SeverityCritical, v.Severity)
	assert.Equal(t, []string{"0.5.0", "1.0.0"}, v.Affected)
	assert.Equal(t, []Range{{Type: "SEMVER", Events: []Event{{Introduced: "0.5.0"}, {Fixed: "1.2.3"}}}}, v.Ranges)
	assert.Equal(t, "https://github.com/security/advisories/GHSA-test", v.Link)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// recordingClient answers every request with an empty result and records its URL.
func recordingClient(gotURL *string) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		*gotURL = r.URL.String()
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}, nil
	})}
}

func TestQuery_UsesTheConfiguredURLAndHTTPClient(t *testing.T) {
	t.Parallel()
	var gotURL string

	_, err := NewClient(WithAPIURL("https://custom.osv.test/api"), WithHTTPClient(recordingClient(&gotURL))).
		Query(context.Background(), "pkg", "1.0.0", "Go")

	require.NoError(t, err)
	assert.Equal(t, "https://custom.osv.test/api", gotURL)
}

// Without options a client queries the public OSV API, and each request has a
// timeout of its own.
func TestNewClient_Defaults(t *testing.T) {
	t.Parallel()
	var gotURL string

	_, err := NewClient(WithHTTPClient(recordingClient(&gotURL))).Query(context.Background(), "pkg", "1.0.0", "Go")

	require.NoError(t, err)
	assert.Equal(t, "https://api.osv.dev/v1/query", gotURL)
	assert.Equal(t, requestTimeout, NewClient().httpClient.Timeout)
}

func TestHTTPClient_Query_SendsPackageAsGiven(t *testing.T) {
	t.Parallel()
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()

	_, err := NewClient(WithAPIURL(server.URL)).Query(context.Background(), "rules_go", "0.50.0", "PyPI")

	require.NoError(t, err)
	assert.JSONEq(t, `{"package":{"name":"rules_go","ecosystem":"PyPI"},"version":"0.50.0"}`, got)
}

func TestHTTPClient_Query_RequiresEcosystem(t *testing.T) {
	t.Parallel()

	_, err := NewClient(WithAPIURL("http://127.0.0.1:1")).Query(context.Background(), "rules_go", "0.50.0", "")

	require.EqualError(t, err, "ecosystem is required")
}

func TestParseEcosystem(t *testing.T) {
	t.Parallel()
	const tail = "bz's list is from the OSV schema of 2026-11-24 (see https://ossf.github.io/osv-schema/#affectedpackage-field); if the spelling is right and OSV added it since, pass --ecosystem-unverified"
	tests := []struct {
		name, in, want, wantErr string
	}{
		{"canonical", "Go", "Go", ""},
		{"lowercase", "go", "Go", ""},
		{"mixed case", "PYPI", "PyPI", ""},
		{"crates", "CRATES.IO", "crates.io", ""},
		{"release suffix kept", "debian:12", "Debian:12", ""},
		{"typo", "Mavn", "", `unknown OSV ecosystem "Mavn": did you mean "Maven"? ` + tail},
		{"unknown", "bazel", "", `unknown OSV ecosystem "bazel": ` + tail},
		{"long value is truncated", strings.Repeat("x", 100), "", `unknown OSV ecosystem "` + strings.Repeat("x", 64) + `…": ` + tail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseEcosystem(tt.in)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// OSV may cut an answer into pages, even after an empty first page.
func TestHTTPClient_Query_FollowsPages(t *testing.T) {
	t.Parallel()
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		switch {
		case !strings.Contains(string(b), "page_token"):
			fmt.Fprint(w, `{"next_page_token":"p2"}`)
		case strings.Contains(string(b), `"page_token":"p2"`):
			fmt.Fprint(w, `{"vulns":[{"id":"A"}],"next_page_token":"p3"}`)
		default:
			fmt.Fprint(w, `{"vulns":[{"id":"B"}]}`)
		}
	}))
	defer server.Close()

	vulns, err := NewClient(WithAPIURL(server.URL)).Query(context.Background(), "pkg", "1.0", "Go")

	require.NoError(t, err)
	ids := make([]string, 0, len(vulns))
	for _, v := range vulns {
		ids = append(ids, v.ID)
	}
	assert.Equal(t, []string{"A", "B"}, ids)
	assert.Equal(t, []string{
		`{"package":{"name":"pkg","ecosystem":"Go"},"version":"1.0"}`,
		`{"package":{"name":"pkg","ecosystem":"Go"},"version":"1.0","page_token":"p2"}`,
		`{"package":{"name":"pkg","ecosystem":"Go"},"version":"1.0","page_token":"p3"}`,
	}, bodies)
}

func TestHTTPClient_Query_StopsAfterMaxPages(t *testing.T) {
	t.Parallel()
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		fmt.Fprintf(w, `{"vulns":[{"id":"A"}],"next_page_token":"p%d"}`, hits)
	}))
	defer server.Close()

	vulns, err := NewClient(WithAPIURL(server.URL)).Query(context.Background(), "pkg", "1.0", "Go")

	require.EqualError(t, err, "OSV API answered with more than 100 pages; the results would be incomplete")
	assert.Nil(t, vulns)
	assert.Equal(t, 100, hits)
}

func TestHTTPClient_Query_StopsOnARepeatedPageToken(t *testing.T) {
	t.Parallel()
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		fmt.Fprint(w, `{"next_page_token":"again"}`)
	}))
	defer server.Close()

	_, err := NewClient(WithAPIURL(server.URL)).Query(context.Background(), "pkg", "1.0", "Go")

	require.EqualError(t, err, "OSV API repeated a page token, so its answer would never end")
	assert.Equal(t, 2, hits)
}

func TestHTTPClient_Query_BoundsBytesAcrossPages(t *testing.T) {
	t.Parallel()
	var hits int
	padding := strings.Repeat(" ", 400<<10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		fmt.Fprintf(w, `{"vulns":[{"id":"A"}],"next_page_token":"p%d"}%s`, hits, padding)
	}))
	defer server.Close()
	c := NewClient(WithAPIURL(server.URL))
	c.queryBytes = 1 << 20

	_, err := c.Query(context.Background(), "pkg", "1.0", "Go")

	require.EqualError(t, err, "OSV API answer exceeds the 1 MiB limit on page 3; the results would be incomplete")
	assert.Equal(t, 3, hits)
}

// stallingServer answers the first page and then holds every later request
// open until the client gives up on it.
func stallingServer(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, _ := io.ReadAll(r.Body); strings.Contains(string(b), "page_token") {
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, `{"next_page_token":"p2"}`)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestHTTPClient_Query_BoundsTimeAcrossPages(t *testing.T) {
	t.Parallel()
	c := NewClient(WithAPIURL(stallingServer(t)))
	c.queryTime = 100 * time.Millisecond

	start := time.Now()
	_, err := c.Query(context.Background(), "pkg", "1.0", "Go")

	require.EqualError(t, err, "OSV API answer did not finish within 100ms, after 1 of its pages; the results would be incomplete")
	assert.Less(t, time.Since(start), time.Second, "the time limit must cut the page request short")
}

// A caller's cancellation or deadline is reported as such, not as bz's limit.
func TestHTTPClient_Query_ReportsTheCallersContext(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		want error
		ctx  func() (context.Context, context.CancelFunc)
	}{
		{"cancelled", context.Canceled, func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(100*time.Millisecond, cancel)
			return ctx, cancel
		}},
		{"deadline", context.DeadlineExceeded, func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 100*time.Millisecond)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := tt.ctx()
			defer cancel()

			_, err := NewClient(WithAPIURL(stallingServer(t))).Query(ctx, "pkg", "1.0", "Go")

			require.ErrorIs(t, err, tt.want)
			assert.NotContains(t, err.Error(), "did not finish")
		})
	}
}
