package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestHTTPRegistry_RedirectsStayOnOrigin(t *testing.T) {
	t.Parallel()

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"versions":["1.0.0"]}`))
	}))
	t.Cleanup(other.Close)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/modules/moved/metadata.json":
			http.Redirect(w, r, "/modules/real/metadata.json", http.StatusFound)
		case "/modules/real/metadata.json":
			_, _ = w.Write([]byte(`{"versions":["1.0.0"]}`))
		case "/modules/away/metadata.json":
			http.Redirect(w, r, other.URL+"/modules/away/metadata.json", http.StatusFound)
		case "/modules/loop/metadata.json":
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
		}
	}))
	t.Cleanup(srv.Close)

	reg := NewHTTPRegistry(srv.URL)

	if _, err := reg.GetMetadata(context.Background(), "moved"); err != nil {
		t.Errorf("same-origin redirect: GetMetadata() error = %v, want nil", err)
	}

	_, err := reg.GetMetadata(context.Background(), "away")
	if err == nil {
		t.Fatal("cross-origin redirect: GetMetadata() error = nil")
	}
	want := "fetch " + srv.URL + "/modules/away/metadata.json: Get \"" + other.URL + "/modules/away/metadata.json\": " +
		"redirect leaves the registry origin: " + srv.URL + "/modules/away/metadata.json -> " + other.URL + "/modules/away/metadata.json\n" +
		"note: only redirects within the same scheme, host and port are followed\n" +
		"help: set the registry URL to the redirect target if you trust it"
	if got := err.Error(); got != want {
		t.Errorf("cross-origin redirect error:\n got: %q\nwant: %q", got, want)
	}

	_, err = reg.GetMetadata(context.Background(), "loop")
	if err == nil {
		t.Fatal("redirect loop: GetMetadata() error = nil")
	}
}

func TestOrigin(t *testing.T) {
	t.Parallel()
	tests := []struct{ in, want string }{
		{"https://Example.com/a", "https://example.com:443"},
		{"http://example.com/a", "http://example.com:80"},
		{"https://example.com:443/a", "https://example.com:443"},
		{"https://example.com:8443/a", "https://example.com:8443"},
		{"http://[::1]:8080/a", "http://[::1]:8080"},
	}
	for _, tt := range tests {
		u, err := url.Parse(tt.in)
		if err != nil {
			t.Fatal(err)
		}
		if got := origin(u); got != tt.want {
			t.Errorf("origin(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// A registry must not share http.DefaultTransport: anything in the process
// can flush it with CloseIdleConnections (httptest.Server.Close does), which
// fails in-flight requests with "http: CloseIdleConnections called".
func TestHTTPRegistry_OwnsItsTransport(t *testing.T) {
	t.Parallel()
	a, b := NewHTTPRegistry("https://a.test"), NewHTTPRegistry("https://b.test")
	if a.httpClient.Transport == nil || a.httpClient.Transport == http.DefaultTransport {
		t.Fatal("registry client uses the process-wide default transport")
	}
	if a.httpClient.Transport == b.httpClient.Transport {
		t.Error("two registries share one transport")
	}
}
