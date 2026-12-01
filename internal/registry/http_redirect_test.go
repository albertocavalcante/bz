package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestHTTPRegistry_RedirectsStayOnOrigin(t *testing.T) {
	t.Parallel()

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"versions":["1.0.0"]}`))
	}))
	t.Cleanup(other.Close)

	var loopHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/modules/moved/metadata.json":
			http.Redirect(w, r, "/modules/real/metadata.json", http.StatusFound)
		case "/modules/real/metadata.json":
			_, _ = w.Write([]byte(`{"versions":["1.0.0"]}`))
		case "/modules/away/metadata.json":
			http.Redirect(w, r, other.URL+"/modules/away/metadata.json", http.StatusFound)
		case "/modules/hostile/metadata.json":
			w.Header().Set("Location", other.URL+"/p\xc2\x9b\xe2\x80\xaex?sig=secret\xc2\x9b\xe2\x80\xae#frag")
			w.WriteHeader(http.StatusFound)
		case "/modules/loop/metadata.json":
			loopHits.Add(1)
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
		"redirect leaves the registry origin: \"" + srv.URL + "/modules/away/metadata.json\" -> \"" + other.URL + "/modules/away/metadata.json\"\n" +
		"note: only redirects within the same scheme, host and port, or from http to https on the same host, are followed\n" +
		redirectHelp
	if got := err.Error(); got != want {
		t.Errorf("cross-origin redirect error:\n got: %q\nwant: %q", got, want)
	}

	_, err = reg.GetMetadata(context.Background(), "hostile")
	if err == nil {
		t.Fatal("hostile redirect: GetMetadata() error = nil")
	}
	want = "fetch " + srv.URL + "/modules/hostile/metadata.json: Get \"" + other.URL + "/p%C2%9B%E2%80%AEx\": " +
		"redirect leaves the registry origin: \"" + srv.URL + "/modules/hostile/metadata.json\" -> \"" + other.URL + "/p%C2%9B%E2%80%AEx\"\n" +
		"note: only redirects within the same scheme, host and port, or from http to https on the same host, are followed\n" +
		redirectHelp
	if got := err.Error(); got != want {
		t.Errorf("hostile redirect error:\n got: %q\nwant: %q", got, want)
	}

	_, err = reg.GetMetadata(context.Background(), "loop")
	if err == nil {
		t.Fatal("redirect loop: GetMetadata() error = nil")
	}
	want = "fetch " + srv.URL + "/modules/loop/metadata.json: Get \"/modules/loop/metadata.json\": stopped after 10 redirects"
	if got := err.Error(); got != want {
		t.Errorf("redirect loop error:\n got: %q\nwant: %q", got, want)
	}
	if got := loopHits.Load(); got != maxRedirects {
		t.Errorf("redirect loop made %d requests, want %d", got, maxRedirects)
	}
}

const redirectHelp = "help: change the registry URL to the redirect target if you trust it: --registry, BZ_REGISTRY, " +
	"[network] registry in .bzconfig.toml, or the registry in the sync config"

func TestRedirectAllowed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name              string
		first, prev, next string
		want              bool
	}{
		{"same origin", "http://h/a", "http://h/a", "http://h/b", true},
		{"upgrade to default https port", "http://bcr.bazel.build/a", "http://bcr.bazel.build/a", "https://bcr.bazel.build:443/b", true},
		{"upgrade without port", "http://h/a", "http://h/a", "https://h/b", true},
		{"upgrade host case", "http://H.example/a", "http://H.example/a", "https://h.EXAMPLE/b", true},
		{"upgrade from non-default http port", "http://h:8080/a", "http://h:8080/a", "https://h/b", true},
		{"upgrade ipv6 literal", "http://[::1]/a", "http://[::1]/a", "https://[::1]:443/b", true},
		{"upgrade keeping the non-default port", "http://h:8443/a", "http://h:8443/a", "https://h:8443/b", false},
		{"upgrade to other https port", "http://h/a", "http://h/a", "https://h:8443/b", false},
		{"upgrade to other host", "http://h/a", "http://h/a", "https://evil/b", false},
		{"downgrade", "https://h/a", "https://h/a", "http://h/b", false},
		{"downgrade after upgrade", "http://h/a", "https://h/a", "http://h/b", false},
		{"host change", "http://h/a", "http://h/a", "http://evil/b", false},
		{"port change", "http://h/a", "http://h/a", "http://h:8080/b", false},
		{"https host change", "https://h/a", "https://h/a", "https://evil/b", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			parse := func(raw string) *url.URL {
				u, err := url.Parse(raw)
				if err != nil {
					t.Fatal(err)
				}
				return u
			}
			if got := redirectAllowed(parse(tt.first), parse(tt.prev), parse(tt.next)); got != tt.want {
				t.Errorf("redirectAllowed(%s, %s, %s) = %v, want %v", tt.first, tt.prev, tt.next, got, tt.want)
			}
		})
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

func TestDisplayTransportURL(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, in, want string }{
		{"query and fragment dropped", "https://h/a?sig=secret#frag", "https://h/a"},
		{"credentials redacted", "https://user:pw@h/a?x=1", "https://xxxxx@h/a"},
		{"unparseable URL cut at query", "https://h/%zz?sig=secret", "https://h/%zz"},
		{"unparseable URL cut at fragment", "https://h/%zz#secret", "https://h/%zz"},
		{"relative location", "/modules/a?sig=secret", "/modules/a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := displayTransportURL(tt.in); got != tt.want {
				t.Errorf("displayTransportURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
