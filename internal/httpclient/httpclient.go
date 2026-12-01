// Package httpclient holds the HTTP policy shared by bz's read-only API
// clients (registries, OSV): a private transport, a bounded same-origin
// redirect policy, and display of URLs and transport errors that cannot leak
// credentials or reach the terminal as control characters.
package httpclient

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/albertocavalcante/bz/internal/bzconfig"
)

// MaxRedirects matches net/http's default limit.
const MaxRedirects = 10

const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// Transport returns a transport private to one client. http.DefaultTransport
// is shared by the whole process and anything can flush it with
// CloseIdleConnections (httptest.Server.Close does), failing in-flight
// requests with "http: CloseIdleConnections called". A default replaced by
// another RoundTripper (instrumentation, a test spy) cannot be cloned and is
// used as is so it keeps seeing the client's requests (the request-counting
// spy in cmd/offline_test.go relies on this).
func Transport() http.RoundTripper {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	return http.DefaultTransport
}

// RedirectPolicy follows a redirect only when it stays on the origin
// (scheme, host and port) of the original request, for at most MaxRedirects
// hops. This is deliberately stricter than net/http and Bazel's
// HttpConnector, which follow any http(s) redirect: these clients fetch
// metadata, never archives, so a redirect elsewhere would only let a server
// choose who answers.
type RedirectPolicy struct {
	// Subject names what was requested in the error ("registry", "OSV API").
	Subject string
	// AllowHTTPSUpgrade also follows http to https on the same host and the
	// default https port (bcr.bazel.build redirects http requests this way).
	AllowHTTPSUpgrade bool
	// Help is the help line for a refused redirect, without "help: ".
	Help string
}

// CheckRedirect implements http.Client.CheckRedirect.
func (p RedirectPolicy) CheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= MaxRedirects {
		return fmt.Errorf("stopped after %d redirects", MaxRedirects)
	}
	first, prev := via[0].URL, via[len(via)-1].URL
	if p.allowed(first, prev, req.URL) {
		return nil
	}
	scope := "the same scheme, host and port"
	if p.AllowHTTPSUpgrade {
		scope += ", or from http to https on the same host,"
	}
	return fmt.Errorf("redirect leaves the %s origin: %s -> %s\nnote: only redirects within %s are followed\nhelp: %s",
		p.Subject, QuoteURL(first.String()), QuoteURL(req.URL.String()), scope, p.Help)
}

func (p RedirectPolicy) allowed(first, prev, next *url.URL) bool {
	if prev.Scheme == schemeHTTPS && next.Scheme == schemeHTTP {
		return false
	}
	if origin(next) == origin(first) {
		return true
	}
	return p.AllowHTTPSUpgrade && first.Scheme == schemeHTTP && next.Scheme == schemeHTTPS &&
		strings.EqualFold(first.Hostname(), next.Hostname()) && (next.Port() == "" || next.Port() == "443")
}

// origin returns scheme://host:port with the default port made explicit.
func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == schemeHTTPS {
			port = "443"
		}
	}
	return strings.ToLower(u.Scheme) + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// DisplayURL redacts credentials and drops the query and fragment, which may
// hold signed-URL secrets. A string that does not parse is cut at the first
// '?' or '#' instead of being shown whole.
func DisplayURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		if i := strings.IndexAny(raw, "?#"); i >= 0 {
			raw = raw[:i]
		}
		return bzconfig.RedactURL(raw)
	}
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = "", false, "", ""
	return bzconfig.RedactURL(u.String())
}

// QuoteURL is DisplayURL, quoted: %q escapes the control and bidirectional
// characters a Location header from the network may carry.
func QuoteURL(raw string) string {
	return fmt.Sprintf("%q", DisplayURL(raw))
}

// RedactError copies URL errors with display-safe URLs while preserving the
// cause for errors.Is and errors.As.
func RedactError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	return &url.Error{Op: urlErr.Op, URL: DisplayURL(urlErr.URL), Err: RedactError(urlErr.Err)}
}
