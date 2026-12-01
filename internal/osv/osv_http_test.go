package osv

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/httpclient"
)

func TestNewClient_OwnsItsTransport(t *testing.T) {
	t.Parallel()
	a, b := NewClient(), NewClient()
	assert.NotNil(t, a.httpClient.Transport)
	assert.NotSame(t, http.DefaultTransport, a.httpClient.Transport)
	assert.NotSame(t, a.httpClient.Transport, b.httpClient.Transport)
}

func queryError(t *testing.T, url string) error {
	t.Helper()
	_, err := NewClient(WithAPIURL(url)).Query(context.Background(), "pkg", "1.0.0", "Go")
	require.Error(t, err)
	return err
}

func TestQuery_ErrorBodyIsBoundedAndEscaped(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		body string
		want string
	}{
		{"short", "boom", "OSV API returned status 500: boom"},
		{"empty", "", "OSV API returned status 500: "},
		{
			"invalid UTF-8 is cut in place, not emptied",
			strings.Repeat("\x80", 600),
			"OSV API returned status 500: " + strconv.Quote(strings.Repeat("\x80", 509)) + " (body truncated to 509 bytes)",
		},
		{
			"a valid character before invalid bytes is kept",
			strings.Repeat("a", 500) + strings.Repeat("\x80", 100),
			"OSV API returned status 500: " + strconv.Quote(strings.Repeat("a", 500)+strings.Repeat("\x80", 9)) + " (body truncated to 509 bytes)",
		},
		{"trailing newline is not shown", "boom\n", "OSV API returned status 500: boom"},
		{
			"cut at a character boundary",
			strings.Repeat("a", maxErrorBodyShown-1) + "é" + "tail",
			"OSV API returned status 500: " + strings.Repeat("a", maxErrorBodyShown-1) + " (body truncated to 511 bytes)",
		},
		{
			"escapes terminal control and bidi characters",
			"\x1b[31mred\u009b\u202e",
			`OSV API returned status 500: "\x1b[31mred\u009b\u202e"`,
		},
		{
			"exactly at the limit is not truncated",
			strings.Repeat("a", maxErrorBodyShown),
			"OSV API returned status 500: " + strings.Repeat("a", maxErrorBodyShown),
		},
		{
			"over the limit is cut and says so",
			strings.Repeat("a", 1<<20),
			"OSV API returned status 500: " + strings.Repeat("a", maxErrorBodyShown) + " (body truncated to 512 bytes)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(srv.Close)
			assert.EqualError(t, queryError(t, srv.URL), tt.want)
		})
	}
}

func TestQuery_RejectsOversizedSuccessBody(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		chunk := []byte(strings.Repeat(" ", 1<<20))
		for range maxResponseBytes>>20 + 1 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	assert.EqualError(t, queryError(t, srv.URL), fmt.Sprintf("OSV API response exceeds the %d-byte limit (a proxy or captive portal may be answering)", maxResponseBytes))
}

func TestQuery_AcceptsBodyOfExactlyTheLimit(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat(" ", maxResponseBytes-2) + "{}"))
	}))
	t.Cleanup(srv.Close)
	vulns, err := NewClient(WithAPIURL(srv.URL)).Query(context.Background(), "pkg", "1.0.0", "Go")
	require.NoError(t, err)
	assert.Empty(t, vulns)
}

func TestQuery_RedirectPolicy(t *testing.T) {
	t.Parallel()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(other.Close)

	var loopHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, "/v1/query", http.StatusTemporaryRedirect)
		case "/away":
			http.Redirect(w, r, other.URL+"/v1/query?token=secret", http.StatusTemporaryRedirect)
		case "/hostile":
			w.Header().Set("Location", other.URL+"/p\xc2\x9b\xe2\x80\xae?sig=secret#frag")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "/loop":
			loopHits.Add(1)
			http.Redirect(w, r, "/loop", http.StatusTemporaryRedirect)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)

	_, err := NewClient(WithAPIURL(srv.URL+"/same")).Query(context.Background(), "pkg", "1.0.0", "Go")
	assert.NoError(t, err, "same-origin redirect")

	assert.EqualError(t, queryError(t, srv.URL+"/away"),
		fmt.Sprintf("send request: Post \"%s/v1/query\": redirect leaves the OSV API origin: %q -> %q", other.URL, srv.URL+"/away", other.URL+"/v1/query"))
	assert.EqualError(t, queryError(t, srv.URL+"/hostile"),
		fmt.Sprintf("send request: Post \"%s/p%%C2%%9B%%E2%%80%%AE\": redirect leaves the OSV API origin: %q -> %q", other.URL, srv.URL+"/hostile", other.URL+"/p%C2%9B%E2%80%AE"))

	assert.EqualError(t, queryError(t, srv.URL+"/loop"), `send request: Post "/loop": stopped after 10 redirects`)
	assert.EqualValues(t, httpclient.MaxRedirects, loopHits.Load())
}

func TestQuery_TransportErrorHidesCredentialsAndQuery(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.Listener.Addr().String()
	srv.Close()

	err := queryError(t, "http://user:hunter2@"+addr+"/v1/query?token=secret")
	assert.True(t, strings.HasPrefix(err.Error(), `send request: Post "http://xxxxx@`+addr+`/v1/query": `), err.Error())
	assert.NotContains(t, err.Error(), "hunter2")
	assert.NotContains(t, err.Error(), "secret")
}
