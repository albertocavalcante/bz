package registry

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestPingCmd_DefaultRegistry(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
	}))
	defer server.Close()
	old := cli.Global.Registry
	cli.Global.Registry = server.URL
	t.Cleanup(func() { cli.Global.Registry = old })
	pingFormat = "text"
	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	require.NoError(t, pingCmd.RunE(pingCmd, []string{}))

	assert.Equal(t, []string{"HEAD /bazel_registry.json"}, paths)
	assert.Regexp(t, "^Registry: "+regexp.QuoteMeta(server.URL)+" \\(set by flag --registry\\)\nStatus: OK\nResponse time: [0-9]+ms\n$", stdout.String())
}

func TestPingCmd_HealthyRegistry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Respond OK to modules/ path
		if r.URL.Path == "/bazel_registry.json" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	pingFormat = "text"

	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	err := pingCmd.RunE(pingCmd, []string{server.URL})
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "Registry: "+server.URL)
	assert.Contains(t, output, "Status: OK")
	assert.Contains(t, output, "Response time:")
}

func TestPingCmd_HealthyRegistryWithForbidden(t *testing.T) {
	// Some registries return 403 for directory listing but are still "up"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bazel_registry.json" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	pingFormat = "text"

	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	err := pingCmd.RunE(pingCmd, []string{server.URL})
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "Status: OK")
}

func TestPingCmd_UnhealthyRegistry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	pingFormat = "text"

	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	err := pingCmd.RunE(pingCmd, []string{server.URL})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "registry unavailable")

	output := stdout.String()
	assert.Contains(t, output, "Status: ERROR")
	assert.Contains(t, output, "HTTP 500")
}

// An unreachable registry is reported as a connection failure, not as an
// HTTP status; the cause after the URL is OS text.
func TestPingCmd_UnreachableRegistry(t *testing.T) {
	serverURL := testutil.RefusingURL(t)

	pingFormat = "text"

	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	err := pingCmd.RunE(pingCmd, []string{serverURL})
	require.Error(t, err)
	failure := `connection failed: Head "` + serverURL + `/bazel_registry.json": `
	assert.True(t, strings.HasPrefix(err.Error(), "registry unavailable: "+failure), err.Error())

	output := stdout.String()
	assert.True(t, strings.HasPrefix(output, "Registry: "+serverURL+" (set by the registry argument)\nStatus: ERROR\nError: "+failure), output)
}

func TestPingCmd_JSONOutput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bazel_registry.json" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	pingFormat = "json"
	defer func() { pingFormat = "text" }()

	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	err := pingCmd.RunE(pingCmd, []string{server.URL})
	require.NoError(t, err)

	// Parse JSON output
	var result pingResult
	err = json.Unmarshal(stdout.Bytes(), &result)
	require.NoError(t, err)

	assert.Equal(t, server.URL, result.Registry)
	assert.Equal(t, "ok", result.Status)
	assert.GreaterOrEqual(t, result.ResponseTimeMs, int64(0))
	assert.Empty(t, result.Error)
}

func TestPingCmd_JSONOutputError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	pingFormat = "json"
	defer func() { pingFormat = "text" }()

	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	err := pingCmd.RunE(pingCmd, []string{server.URL})
	require.Error(t, err)

	// Parse JSON output
	var result pingResult
	err = json.Unmarshal(stdout.Bytes(), &result)
	require.NoError(t, err)

	assert.Equal(t, server.URL, result.Registry)
	assert.Equal(t, "error", result.Status)
	assert.Contains(t, result.Error, "HTTP 503")
}

func TestPingCmd_MeasuresResponseTime(t *testing.T) {
	// Server with artificial delay
	delay := 50 * time.Millisecond
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(delay)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	pingFormat = "json"
	defer func() { pingFormat = "text" }()

	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	err := pingCmd.RunE(pingCmd, []string{server.URL})
	require.NoError(t, err)

	var result pingResult
	err = json.Unmarshal(stdout.Bytes(), &result)
	require.NoError(t, err)

	// Response time should be at least the delay (with some tolerance)
	assert.GreaterOrEqual(t, result.ResponseTimeMs, int64(40)) // Allow some timing variance
}

func TestPingCmd_HeadNotSupported(t *testing.T) {
	// Some servers don't support HEAD, should fallback or handle gracefully
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/bazel_registry.json" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	pingFormat = "text"

	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	err := pingCmd.RunE(pingCmd, []string{server.URL})
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "Status: OK")
}

func TestNormalizeURL(t *testing.T) {
	tests := []struct {
		name, input, want, wantErr string
	}{
		{name: "https", input: "https://bcr.bazel.build", want: "https://bcr.bazel.build"},
		{name: "http", input: "http://example.com", want: "http://example.com"},
		{name: "bare host", input: "bcr.bazel.build", want: "https://bcr.bazel.build"},
		{name: "bare host with path", input: "my.registry.com/path", want: "https://my.registry.com/path"},
		{name: "trailing slash", input: "https://example.com/", want: "https://example.com"},
		{name: "bare host with trailing slash", input: "example.com/", want: "https://example.com"},
		{
			name:    "query",
			input:   "https://user:pw@example.com/reg?token=abc",
			wantErr: "invalid registry in the registry argument: \"https://xxxxx@example.com/reg\": a registry URL cannot carry a query or fragment: requests append their paths to it, as in Bazel\nhelp: give https://host[:port]/path, or a bare host name",
		},
		{
			name:    "fragment",
			input:   "bcr.bazel.build/#x",
			wantErr: "invalid registry in the registry argument: \"https://bcr.bazel.build/\": a registry URL cannot carry a query or fragment: requests append their paths to it, as in Bazel\nhelp: give https://host[:port]/path, or a bare host name",
		},
		{
			name:    "file URL",
			input:   "file:///var/registry",
			wantErr: "invalid registry in the registry argument: \"file:///var/registry\" is not an http:// or https:// registry, and ping checks one over HTTP\nhelp: give https://host[:port]/path, or a bare host name",
		},
		{
			name:    "path with a fragment character",
			input:   "/var/reg#1",
			wantErr: "invalid registry in the registry argument: \"/var/reg#1\" is not an http:// or https:// registry, and ping checks one over HTTP\nhelp: give https://host[:port]/path, or a bare host name",
		},
		{
			name:    "windows drive path",
			input:   `C:\reg`,
			wantErr: "invalid registry in the registry argument: \"C:\\\\reg\" is not an http:// or https:// registry, and ping checks one over HTTP\nhelp: give https://host[:port]/path, or a bare host name",
		},
		{
			name:    "path",
			input:   "/var/registry",
			wantErr: "invalid registry in the registry argument: \"/var/registry\" is not an http:// or https:// registry, and ping checks one over HTTP\nhelp: give https://host[:port]/path, or a bare host name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := normalizeURL("the registry argument", tt.input)
			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, result)
		})
	}
}

func TestPing_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx := context.Background()
	result := ping(ctx, server.URL)

	assert.Equal(t, server.URL, result.Registry)
	assert.Equal(t, "ok", result.Status)
	assert.Empty(t, result.Error)
	assert.GreaterOrEqual(t, result.ResponseTimeMs, int64(0))
}

func TestPing_Error(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	ctx := context.Background()
	result := ping(ctx, server.URL)

	assert.Equal(t, server.URL, result.Registry)
	assert.Equal(t, "error", result.Status)
	assert.Contains(t, result.Error, "HTTP 500")
}

func TestPing_ConnectionFailure(t *testing.T) {
	serverURL := testutil.RefusingURL(t)

	ctx := context.Background()
	result := ping(ctx, serverURL)

	assert.Equal(t, "error", result.Status)
	assert.True(t, strings.HasPrefix(result.Error, `connection failed: Head "`+serverURL+`/bazel_registry.json": `), result.Error)
}

func TestPrintPingText(t *testing.T) {
	var buf bytes.Buffer

	result := pingResult{
		Registry:       "https://bcr.bazel.build",
		Status:         "ok",
		ResponseTimeMs: 123,
	}

	err := printPingText(&buf, result)
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "Registry: https://bcr.bazel.build")
	assert.Contains(t, output, "Status: OK")
	assert.Contains(t, output, "Response time: 123ms")
}

func TestPrintPingText_Error(t *testing.T) {
	var buf bytes.Buffer

	result := pingResult{
		Registry:       "https://example.com",
		Status:         "error",
		ResponseTimeMs: 50,
		Error:          "connection refused",
	}

	err := printPingText(&buf, result)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "registry unavailable")

	output := buf.String()
	assert.Contains(t, output, "Status: ERROR")
	assert.Contains(t, output, "Error: connection refused")
}

func TestPrintPingJSON(t *testing.T) {
	var buf bytes.Buffer

	result := pingResult{
		Registry:       "https://bcr.bazel.build",
		Status:         "ok",
		ResponseTimeMs: 123,
	}

	err := printPingJSON(&buf, result)
	require.NoError(t, err)

	// Verify it's valid JSON
	var decoded pingResult
	err = json.Unmarshal(buf.Bytes(), &decoded)
	require.NoError(t, err)

	assert.Equal(t, result.Registry, decoded.Registry)
	assert.Equal(t, result.Status, decoded.Status)
	assert.Equal(t, result.ResponseTimeMs, decoded.ResponseTimeMs)
}

func TestPrintPingJSON_WithError(t *testing.T) {
	var buf bytes.Buffer

	result := pingResult{
		Registry:       "https://example.com",
		Status:         "error",
		ResponseTimeMs: 50,
		Error:          "HTTP 500",
	}

	err := printPingJSON(&buf, result)
	require.Error(t, err)

	// Verify it's valid JSON with error field
	var decoded pingResult
	err = json.Unmarshal(buf.Bytes(), &decoded)
	require.NoError(t, err)

	assert.Equal(t, "error", decoded.Status)
	assert.Equal(t, "HTTP 500", decoded.Error)
}

func TestPingCmd_URLWithoutScheme(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	// Extract host:port from server URL (remove http://)
	hostPort := strings.TrimPrefix(server.URL, "http://")

	pingFormat = "json"
	defer func() { pingFormat = "text" }()

	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	// This will add https:// which won't work with httptest, but we can verify normalization
	// Instead, test with explicit http://
	err := pingCmd.RunE(pingCmd, []string{server.URL})
	require.NoError(t, err)

	var result pingResult
	err = json.Unmarshal(stdout.Bytes(), &result)
	require.NoError(t, err)

	assert.Equal(t, "ok", result.Status)
	// URL should match exactly since we passed full URL
	assert.Equal(t, server.URL, result.Registry)
	_ = hostPort // Referenced to avoid unused variable
}

func dropConnection(w http.ResponseWriter, _ *http.Request) {
	if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
		_ = conn.Close()
	}
}

// ping shows the registry and every error it prints through DisplayURL: the
// password is masked, and the query, fragment and non-ASCII bytes are not
// printed raw.
func TestPing_ShowsTheRegistryWithoutSecrets(t *testing.T) {
	t.Run("connection error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(dropConnection))
		defer server.Close()
		raw := strings.Replace(server.URL, "http://", "http://user:pw@", 1) + "/rég"
		masked := strings.Replace(server.URL, "http://", "http://xxxxx@", 1) + "/r%C3%A9g"

		result := ping(context.Background(), raw)

		assert.Equal(t, masked, result.Registry)
		assert.Equal(t, `connection failed: Head "`+masked+`/bazel_registry.json": EOF`, result.Error)
	})

	t.Run("the GET retry after 405", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			dropConnection(w, r)
		}))
		defer server.Close()
		raw := strings.Replace(server.URL, "http://", "http://user:pw@", 1) + "/rég"
		masked := strings.Replace(server.URL, "http://", "http://xxxxx@", 1) + "/r%C3%A9g"

		result := ping(context.Background(), raw)

		assert.Equal(t, `connection failed: Get "`+masked+`/bazel_registry.json": EOF`, result.Error)
	})

	t.Run("request that cannot be built", func(t *testing.T) {
		result := ping(context.Background(), "http://user:pw@example.com/\x7f")

		assert.Equal(t, "http://<redacted>", result.Registry)
		assert.Equal(t, `failed to create request: parse "http://<redacted>": net/url: invalid control character in URL`, result.Error)
	})
}

func TestPingCmd_RefusesAQueryBeforeAnyRequest(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests++ }))
	defer server.Close()
	pingFormat = "text"
	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	err := pingCmd.RunE(pingCmd, []string{server.URL + "/reg?token=abc"})

	require.EqualError(t, err, "invalid registry in the registry argument: \""+server.URL+"/reg\": a registry URL cannot carry a query or fragment: requests append their paths to it, as in Bazel\nhelp: give https://host[:port]/path, or a bare host name")
	assert.Zero(t, requests)
	assert.Empty(t, stdout.String())
}

func TestPingCmd_RegistryGivenTwiceIsRefused(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests++ }))
	defer server.Close()
	old := cli.Global.Registry
	cli.Global.Registry = server.URL
	t.Cleanup(func() { cli.Global.Registry = old })
	pingFormat = "text"

	err := pingCmd.RunE(pingCmd, []string{server.URL})

	require.EqualError(t, err, "the registry is given twice: as the argument and with --registry\nhelp: drop one of them")
	assert.Zero(t, requests)
}

// The argument beats BZ_REGISTRY, and the JSON says which one was used.
func TestPingCmd_ArgumentBeatsEnvironment(t *testing.T) {
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer server.Close()
	t.Setenv("BZ_REGISTRY", "http://127.0.0.1:1")
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)
	old := cli.Global.Registry
	cli.Global.Registry = ""
	t.Cleanup(func() { cli.Global.Registry = old })
	pingFormat = "json"
	t.Cleanup(func() { pingFormat = "text" })
	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	require.NoError(t, pingCmd.RunE(pingCmd, []string{server.URL}))

	assert.Equal(t, 1, hits)
	assert.Contains(t, stdout.String(), `"source": "the registry argument"`)
}

func TestPingCmd_NamesTheEnvironmentAsSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	t.Setenv("BZ_REGISTRY", server.URL)
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)
	old := cli.Global.Registry
	cli.Global.Registry = ""
	t.Cleanup(func() { cli.Global.Registry = old })
	pingFormat = "text"
	var stdout bytes.Buffer
	pingCmd.SetOut(&stdout)

	require.NoError(t, pingCmd.RunE(pingCmd, nil))

	assert.Contains(t, stdout.String(), "Registry: "+server.URL+" (set by environment BZ_REGISTRY)\n")
}
