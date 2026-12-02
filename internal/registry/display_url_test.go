package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
)

// Every registry message that names a URL shows it through DisplayURL: the
// password is masked, and the query, fragment and non-ASCII bytes are not
// printed raw.
func TestRegistryMessages_ShowURLsThroughDisplayURL(t *testing.T) {
	t.Parallel()

	t.Run("unsupported URL format", func(t *testing.T) {
		t.Parallel()
		_, err := New("ftp://user:pw@example.com/rég?token=abc#frag")

		assert.EqualError(t, err, `invalid registry: unsupported URL format "ftp://xxxxx@example.com/r%C3%A9g"`)
	})

	t.Run("status errors", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		t.Cleanup(srv.Close)
		withCreds := strings.Replace(srv.URL, "http://", "http://user:pw@", 1)
		masked := strings.Replace(srv.URL, "http://", "http://xxxxx@", 1)
		reg := NewHTTPRegistry(srv.URL)
		raw := withCreds + "/rég?token=abc#frag"
		want := "HTTP 500 from " + masked + "/r%C3%A9g"

		_, err := reg.fetch(context.Background(), raw)
		require.EqualError(t, err, want)
		_, _, err = reg.fetchDirectoryListing(context.Background(), raw)
		require.EqualError(t, err, want)
	})

	t.Run("transport errors", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		}))
		t.Cleanup(srv.Close)
		raw := strings.Replace(srv.URL, "http://", "http://user:pw@", 1) + "/rég?token=abc#frag"
		masked := strings.Replace(srv.URL, "http://", "http://xxxxx@", 1) + "/r%C3%A9g"
		reg := NewHTTPRegistry(srv.URL)
		want := "fetch " + masked + `: Get "` + masked + `": EOF`

		_, err := reg.fetch(context.Background(), raw)
		require.EqualError(t, err, want)
		_, _, err = reg.fetchDirectoryListing(context.Background(), raw)
		require.EqualError(t, err, want)
	})

	t.Run("network error", func(t *testing.T) {
		t.Parallel()
		err := &NetworkError{Operation: "fetching", URL: "https://user:pw@example.com/rég?token=abc#frag", Err: assert.AnError}

		assert.EqualError(t, err, "fetching: https://xxxxx@example.com/r%C3%A9g: "+assert.AnError.Error())
		assert.Equal(t, cli.ErrorIcon()+" Cannot reach registry (https://xxxxx@example.com/r%C3%A9g)\n\n  fetching\n\n", err.UserFriendlyError())
	})
}
