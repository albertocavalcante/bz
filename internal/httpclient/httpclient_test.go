package httpclient

import (
	"net/http"
	"net/url"
	"testing"
)

var upgrading = RedirectPolicy{AllowHTTPSUpgrade: true}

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
			if got := upgrading.allowed(parse(tt.first), parse(tt.prev), parse(tt.next)); got != tt.want {
				t.Errorf("allowed(%s, %s, %s) = %v, want %v", tt.first, tt.prev, tt.next, got, tt.want)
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

func TestRedirectAllowed_WithoutUpgrade(t *testing.T) {
	t.Parallel()
	first, _ := url.Parse("http://h/a")
	next, _ := url.Parse("https://h/b")
	var plain RedirectPolicy
	if plain.allowed(first, first, next) {
		t.Error("an http to https upgrade was allowed without AllowHTTPSUpgrade")
	}
}

func TestTransport(t *testing.T) {
	t.Parallel()
	a, b := Transport(), Transport()
	if a == http.DefaultTransport || a == b {
		t.Error("Transport() shares a transport")
	}
}

func TestDisplayURL(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, in, want string }{
		{"query and fragment dropped", "https://h/a?sig=secret#frag", "https://h/a"},
		{"credentials redacted", "https://user:pw@h/a?x=1", "https://xxxxx@h/a"},
		{"unparseable URL cut at query", "https://h/%zz?sig=secret", "https://h/%zz"},
		{"unparseable URL cut at fragment", "https://h/%zz#secret", "https://h/%zz"},
		{"relative location", "/modules/a?sig=secret", "/modules/a"},
		{"control and bidirectional characters", "https://ex\u009bample.com/p\u202e", "https://ex%C2%9Bample.com/p%E2%80%AE"},
		{"unparseable URL with bidirectional character", "https://h/%zz\u202e?x", "https://h/%zz%E2%80%AE"},
		{"opaque URL", "mailto:\u009b\u202ex", "mailto:%C2%9B%E2%80%AEx"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := DisplayURL(tt.in); got != tt.want {
				t.Errorf("DisplayURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestCheckRedirect_MessageShape(t *testing.T) {
	t.Parallel()
	first, _ := http.NewRequest(http.MethodGet, "http://a.test/x", nil)
	next, _ := http.NewRequest(http.MethodGet, "http://b.test/y?token=secret", nil)
	via := []*http.Request{first}

	single := RedirectPolicy{Subject: "thing"}.CheckRedirect(next, via)
	if want := `redirect leaves the thing origin: "http://a.test/x" -> "http://b.test/y"`; single == nil || single.Error() != want {
		t.Errorf("without Help: error = %v, want %q", single, want)
	}

	full := RedirectPolicy{Subject: "thing", Help: "do this"}.CheckRedirect(next, via)
	want := "redirect leaves the thing origin: \"http://a.test/x\" -> \"http://b.test/y\"\n" +
		"note: only redirects within the same scheme, host and port are followed\nhelp: do this"
	if full == nil || full.Error() != want {
		t.Errorf("with Help: error = %v, want %q", full, want)
	}
}

func TestDisplayURLWithoutUserinfo(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, in, want string }{
		{"credentials dropped, not redacted", "https://ci:s3cret@example.com/reg?token=abc#f", "https://example.com/reg"},
		{"no credentials", "https://example.com/reg", "https://example.com/reg"},
		{"unparseable keeps DisplayURL's redaction", "https://ci:s3cret@exa mple.com/reg", "https://<redacted>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := DisplayURLWithoutUserinfo(tt.in); got != tt.want {
				t.Errorf("DisplayURLWithoutUserinfo(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
