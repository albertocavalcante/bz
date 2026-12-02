package publisher

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"sync"
	"testing"
)

func TestNewHTTPPublisher_RejectsUnsafeBase(t *testing.T) {
	t.Parallel()

	for _, base := range []string{
		"https://example.com/base?tok=1",
		"https://example.com/base?",
		"https://example.com/base#frag",
		"https://example.com/base#",
		"ftp://example.com/base",
		"example.com/base",
		"https:///nohost",
		"https://u:s3cret@example.com/base?tok=1",
		"https://u:s3cret@exa mple.com/base",
		"https://s3cret@example.com/base?tok=1",
		"ftp://s3cret@example.com/base",
	} {
		_, err := NewHTTPPublisher(base, nil)
		if err == nil {
			t.Errorf("NewHTTPPublisher(%q) succeeded, want an error", base)
			continue
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("NewHTTPPublisher(%q) error leaks the password: %v", base, err)
		}
	}
}

// An opaque base URL is echoed as printable ASCII.
func TestNewHTTPPublisher_EscapesOpaqueBase(t *testing.T) {
	t.Parallel()
	_, err := NewHTTPPublisher("mailto:\u009b\u202ex", nil)
	want := "invalid base URL mailto:%C2%9B%E2%80%AEx: scheme must be http or https"
	if err == nil || err.Error() != want {
		t.Errorf("NewHTTPPublisher() error = %v, want %s", err, want)
	}
}

// Errors from HEAD, PUT and MKCOL never contain the base URL's userinfo,
// whether a password or a username-only token, and name the URL once. The
// connection failure comes from a dialer that always fails: dialing the port
// of a closed test server could reach another server that reused it.
func TestHTTPPublisher_RedactsUserinfo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const secret = "s3cret-pw"
	const file = "/registry/rules_go/1.0/MODULE.bazel"

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failing.Close()
	const unreachable = "http://127.0.0.1:9"

	for _, userinfo := range []string{"user:" + secret, secret} {
		withUserinfo := func(raw string) *HTTPPublisher {
			pub, err := NewHTTPPublisher(strings.Replace(raw, "://", "://"+userinfo+"@", 1)+"/registry", nil)
			if err != nil {
				t.Fatalf("NewHTTPPublisher: %v", err)
			}
			return pub
		}
		status, conn := withUserinfo(failing.URL), withUserinfo(unreachable)
		refusing := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("connection refused by the test dialer")
		}}
		conn.transport = refusing
		_, headStatus := status.Exists(ctx, "rules_go/1.0/MODULE.bazel")
		_, headConn := conn.Exists(ctx, "rules_go/1.0/MODULE.bazel")

		for _, c := range []struct {
			err  error
			want string
		}{
			{headStatus, "HEAD " + failing.URL + file + ": HTTP 500"},
			{status.Put(ctx, "rules_go/1.0/MODULE.bazel", []byte("x")), "PUT " + failing.URL + file + ": HTTP 500"},
			{headConn, "HEAD " + unreachable + file + ": connection refused by the test dialer"},
			{conn.Put(ctx, "rules_go/1.0/MODULE.bazel", []byte("x")), "PUT " + unreachable + file + ": connection refused by the test dialer"},
			{conn.ensureDirectories(ctx, "rules_go/1.0/MODULE.bazel"), "MKCOL " + unreachable + "/registry/rules_go: connection refused by the test dialer"},
		} {
			if got := fmt.Sprint(c.err); got != c.want {
				t.Errorf("userinfo %q:\n got: %v\nwant: %s", userinfo, c.err, c.want)
			}
		}
	}
}

// A base with trailing slashes and an escaped path segment produces
// requests directly under that path.
func TestHTTPPublisher_BasePathNormalization(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var uris []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		uris = append(uris, r.Method+" "+r.RequestURI)
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	for _, tc := range []struct{ base, want string }{
		{server.URL + "/r//", "/r/rules_go/1.0/MODULE.bazel"},
		{server.URL + "/my%20reg/", "/my%20reg/rules_go/1.0/MODULE.bazel"},
		{server.URL, "/rules_go/1.0/MODULE.bazel"},
	} {
		mu.Lock()
		uris = nil
		mu.Unlock()

		pub, err := NewHTTPPublisher(tc.base, nil)
		if err != nil {
			t.Fatalf("NewHTTPPublisher(%q): %v", tc.base, err)
		}
		if err := pub.Put(context.Background(), "rules_go/1.0/MODULE.bazel", []byte("x")); err != nil {
			t.Fatalf("Put via %q: %v", tc.base, err)
		}

		mu.Lock()
		last := uris[len(uris)-1]
		for _, u := range uris {
			if strings.Contains(strings.SplitN(u, " ", 2)[1], "//") {
				t.Errorf("base %q: request with an empty segment: %s", tc.base, u)
			}
		}
		mu.Unlock()
		if last != "PUT "+tc.want {
			t.Errorf("base %q: last request = %q, want PUT %s", tc.base, last, tc.want)
		}
	}
}

// displayURL drops userinfo entirely before httpclient.DisplayURL redacts
// and trims the rest, so a base URL's credentials never appear, not even as
// a redaction marker.
func TestDisplayURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		url  *neturl.URL
		want string
	}{
		{"password", &neturl.URL{Scheme: "https", User: neturl.UserPassword("user", "pw"), Host: "reg.example", Path: "/a/b"}, "https://reg.example/a/b"},
		{"username-only token", &neturl.URL{Scheme: "https", User: neturl.User("TOKEN"), Host: "reg.example", Path: "/a"}, "https://reg.example/a"},
		{"query and fragment", &neturl.URL{Scheme: "https", Host: "reg.example", Path: "/a", RawQuery: "sig=x", Fragment: "f"}, "https://reg.example/a"},
		{"unprintable path", &neturl.URL{Scheme: "https", Host: "reg.example", Path: "/a b/\u202e"}, "https://reg.example/a%20b/%E2%80%AE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := displayURL(tc.url); got != tc.want {
				t.Errorf("displayURL() = %q, want %q", got, tc.want)
			}
		})
	}
}
