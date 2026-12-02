package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
		srv := httptest.NewServer(http.NotFoundHandler())
		base := srv.URL
		srv.Close()
		raw := strings.Replace(base, "http://", "http://user:pw@", 1) + "/rég?token=abc#frag"
		masked := strings.Replace(base, "http://", "http://xxxxx@", 1) + "/r%C3%A9g"
		reg := NewHTTPRegistry(base)

		_, err := reg.fetch(context.Background(), raw)
		require.Error(t, err)
		assert.True(t, strings.HasPrefix(err.Error(), "fetch "+masked+": "), err.Error())
		assert.NotContains(t, err.Error(), "pw")
		assert.NotContains(t, err.Error(), "token")

		_, _, err = reg.fetchDirectoryListing(context.Background(), raw)
		require.Error(t, err)
		assert.True(t, strings.HasPrefix(err.Error(), "fetch "+masked+": "), err.Error())
		assert.NotContains(t, err.Error(), "pw")
		assert.NotContains(t, err.Error(), "token")
	})

	t.Run("network error", func(t *testing.T) {
		t.Parallel()
		err := &NetworkError{Operation: "fetching", URL: "https://user:pw@example.com/rég?token=abc#frag", Err: assert.AnError}

		assert.EqualError(t, err, "fetching: https://xxxxx@example.com/r%C3%A9g: "+assert.AnError.Error())
	})
}
