package registry

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/albertocavalcante/bz/internal/testutil"
)

// rawServer answers every request with the given bytes and closes the
// connection, so a test can send a body shorter than it announces.
func rawServer(t *testing.T, response string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = buf.WriteString(response)
		_ = buf.Flush()
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHTTPRegistry_IncompleteBodyIsAnError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		response string
	}{
		{"shorter than Content-Length", "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{\"versions\""},
		{"chunked body cut off", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\n{\"ver\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reg := NewHTTPRegistry(rawServer(t, tt.response).URL)
			_, err := reg.GetMetadata(context.Background(), "rules_go")
			if err == nil || err.Error() != "read response: unexpected EOF" {
				t.Errorf("GetMetadata() error = %v, want %q", err, "read response: unexpected EOF")
			}
		})
	}
}

func TestHTTPRegistry_OversizedBodyIsAnError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := []byte(strings.Repeat(" ", 1<<20))
		limit := maxFetchResponseBytes
		if strings.HasSuffix(r.URL.Path, "/modules/") {
			limit = maxDirectoryResponseBytes
			w.Header().Set("Content-Type", "text/html")
		}
		if strings.HasSuffix(r.URL.Path, "index.json") {
			http.NotFound(w, r)
			return
		}
		for written := 0; written <= limit; written += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	reg := NewHTTPRegistry(srv.URL)

	_, err := reg.GetMetadata(context.Background(), "rules_go")
	want := fmt.Sprintf("response exceeds %d-byte limit", maxFetchResponseBytes)
	if err == nil || err.Error() != want {
		t.Errorf("GetMetadata() error = %v, want %q", err, want)
	}

	_, err = reg.ListModules(context.Background())
	want = fmt.Sprintf("directory listing exceeds %d-byte limit", maxDirectoryResponseBytes)
	if err == nil || err.Error() != want || errors.Is(err, ErrListingNotSupported) {
		t.Errorf("ListModules() error = %v, want %q", err, want)
	}
}

func TestHTTPRegistry_TruncatedIndexIsNotMissingListing(t *testing.T) {
	t.Parallel()
	reg := NewHTTPRegistry(rawServer(t, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n[\"rules_go\"").URL)
	_, err := reg.ListModules(context.Background())
	if err == nil || err.Error() != "read response: unexpected EOF" || errors.Is(err, ErrListingNotSupported) {
		t.Errorf("ListModules() error = %v, want %q", err, "read response: unexpected EOF")
	}
}

func TestHTTPRegistry_NoListingStillReportsUnsupported(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	if _, err := NewHTTPRegistry(srv.URL).ListModules(context.Background()); !errors.Is(err, ErrListingNotSupported) {
		t.Errorf("ListModules() error = %v, want ErrListingNotSupported", err)
	}
}

func TestHTTPRegistry_ListModulesTellsUnreachableFromUnlisted(t *testing.T) {
	t.Parallel()
	t.Run("server error is not a missing listing", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		t.Cleanup(srv.Close)

		_, err := NewHTTPRegistry(srv.URL).ListModules(context.Background())

		want := "HTTP 500 from " + srv.URL + "/modules/index.json"
		if err == nil || err.Error() != want || errors.Is(err, ErrListingNotSupported) {
			t.Fatalf("ListModules() error = %v, want %q", err, want)
		}
	})
	t.Run("unreachable server is not a missing listing", func(t *testing.T) {
		t.Parallel()
		url := testutil.RefusingURL(t)

		_, err := NewHTTPRegistry(url).ListModules(context.Background())

		if err == nil || errors.Is(err, ErrListingNotSupported) || !strings.HasPrefix(err.Error(), "fetch "+url+"/modules/index.json: ") {
			t.Fatalf("ListModules() error = %v, want a fetch error for %s", err, url)
		}
	})
	t.Run("an index that is not a list is a missing listing", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "index.json") {
				_, _ = w.Write([]byte(`{"not":"a list"}`))
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)

		_, err := NewHTTPRegistry(srv.URL).ListModules(context.Background())

		if !errors.Is(err, ErrListingNotSupported) {
			t.Fatalf("ListModules() error = %v, want ErrListingNotSupported", err)
		}
	})
	t.Run("credentials stay out of a directory listing failure", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "index.json") {
				http.NotFound(w, r)
				return
			}
			http.Error(w, "boom", http.StatusBadGateway)
		}))
		t.Cleanup(srv.Close)
		withCreds := strings.Replace(srv.URL, "http://", "http://user:s3cret@", 1)

		_, err := NewHTTPRegistry(withCreds).ListModules(context.Background())

		if err == nil || strings.Contains(err.Error(), "s3cret") || !strings.HasPrefix(err.Error(), "HTTP 502 from http://xxxxx@") {
			t.Fatalf("ListModules() error = %v, want HTTP 502 without the password", err)
		}
	})
}
