package publisher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/albertocavalcante/bz/internal/config/modules"
	"github.com/albertocavalcante/bz/internal/coord"
)

// HTTP client configuration.
const (
	httpTimeout = 30 * time.Second
)

// Auth contains authentication configuration for HTTP requests.
// Auth type constants are defined in the modules package
// (modules.AuthTypeBasic, modules.AuthTypeBearerToken, modules.AuthTypeHeader).
type Auth struct {
	// Type is the authentication method: "basic", "bearer_token", or "header".
	Type string

	// Username for basic auth.
	Username string

	// Password for basic auth.
	Password string

	// TokenValue for bearer auth.
	TokenValue string

	// EnvVar for bearer auth (environment variable containing the token).
	EnvVar string

	// HeaderName for custom header auth.
	HeaderName string

	// HeaderValue for custom header auth.
	HeaderValue string
}

// HTTPPublisher writes module files via HTTP PUT requests.
type HTTPPublisher struct {
	base      *neturl.URL      // parsed once; no userinfo, query or fragment
	basePath  string           // base.EscapedPath() without trailing slashes
	userinfo  *neturl.Userinfo // from the base URL; sent as basic auth
	transport *http.Transport  // owned by this publisher; released by Close
	timeout   time.Duration
	auth      *Auth
}

// NewHTTPPublisher creates a new HTTP PUT publisher.
// The baseURL is the root URL where modules will be written.
// It must be an absolute http or https URL without a query or fragment;
// trailing slashes are ignored. Userinfo is allowed and sent as basic auth,
// but never appears in an error message.
func NewHTTPPublisher(baseURL string, auth *Auth) (*HTTPPublisher, error) {
	if strings.TrimSpace(baseURL) == "" {
		return nil, fmt.Errorf("base URL is required")
	}

	u, err := neturl.Parse(baseURL)
	if err != nil {
		var uerr *neturl.Error
		if errors.As(err, &uerr) {
			err = uerr.Err // drop the raw URL, which may carry a password
		}
		return nil, fmt.Errorf("invalid base URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("invalid base URL %s: scheme must be http or https", displayURL(u))
	}
	if u.Host == "" {
		return nil, fmt.Errorf("invalid base URL %s: missing host", displayURL(u))
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(baseURL, "#") {
		return nil, fmt.Errorf("invalid base URL %s: it must not contain a query or fragment", displayURL(u))
	}
	userinfo := u.User
	u.User = nil

	// Each publisher owns its transport. The process-wide
	// http.DefaultTransport can be flushed by anything in the process with
	// CloseIdleConnections (httptest.Server.Close does), failing in-flight
	// requests with "http: CloseIdleConnections called". Cloning keeps the
	// default dialer, proxy and TLS settings.
	transport := newTransport()

	return &HTTPPublisher{
		base:      u,
		basePath:  strings.TrimRight(u.EscapedPath(), "/"),
		userinfo:  userinfo,
		transport: transport,
		timeout:   httpTimeout,
		auth:      auth,
	}, nil
}

// newTransport returns a private transport configured like
// http.DefaultTransport. If the default was replaced by another RoundTripper
// (instrumentation, a test double) it cannot be cloned, so build one with the
// same settings net/http uses for its default.
func newTransport() *http.Transport {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// Put sends an HTTP PUT request to write content.
// The path must be a valid registry path (see coord.ValidateRegistryPath);
// invalid paths fail before any request is sent.
func (p *HTTPPublisher) Put(ctx context.Context, filePath string, content []byte) error {
	u, err := p.url(filePath)
	if err != nil {
		return err
	}

	// Try to create parent directories via MKCOL (WebDAV)
	if err := p.ensureDirectories(ctx, filePath); err != nil {
		// Ignore errors - not all servers support MKCOL
		_ = err
	}

	status, location, err := p.send(ctx, http.MethodPut, u, bytes.NewReader(content), p.contentType(filePath))
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return statusError(http.MethodPut, u, status, location)
	}

	return nil
}

// Exists checks if a path exists via HTTP HEAD request.
func (p *HTTPPublisher) Exists(ctx context.Context, filePath string) (bool, error) {
	u, err := p.url(filePath)
	if err != nil {
		return false, err
	}

	status, location, err := p.send(ctx, http.MethodHead, u, nil, "")
	if err != nil {
		return false, err
	}
	if status == http.StatusNotFound {
		return false, nil
	}
	if status >= 200 && status < 300 {
		return true, nil
	}

	return false, statusError(http.MethodHead, u, status, location)
}

// send makes one request on the publisher's transport and returns the status
// code and Location header. It bypasses http.Client, which follows
// redirects with custom auth headers to any host and Authorization to
// subdomains and other ports or schemes of the same host (http.Client docs),
// and parses and echoes a Location before CheckRedirect can refuse it.
func (p *HTTPPublisher) send(ctx context.Context, method string, u *neturl.URL, body io.Reader, contentType string) (status int, location string, err error) {
	ctx, cancel := context.WithTimeoutCause(ctx, p.timeout, fmt.Errorf("no response within %s", p.timeout))
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		var uerr *neturl.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return 0, "", fmt.Errorf("%s %s: create request: %w", method, displayURL(u), err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	p.addAuth(req)

	resp, err := p.transport.RoundTrip(req)
	if err != nil {
		return 0, "", fmt.Errorf("%s %s: %w", method, displayURL(u), err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location"), nil
}

// statusError describes an unexpected response. The publisher never follows
// a redirect, so a 3xx names its target when that is a plain http(s) URL.
func statusError(method string, u *neturl.URL, status int, location string) error {
	if method == http.MethodPut && status == http.StatusSeeOther {
		return fmt.Errorf("PUT %s: HTTP 303\n"+
			"note: the server may have stored the upload, but bz does not follow redirects and cannot confirm it; "+
			"a later sync may skip this version, since it checks only whether MODULE.bazel exists\n"+
			"help: make the server answer PUT with a 2xx status, such as 201 Created",
			displayURL(u))
	}
	target, ok := redirectTarget(u, status, location)
	if !ok {
		return fmt.Errorf("%s %s: HTTP %d", method, displayURL(u), status)
	}
	return fmt.Errorf("%s %s: redirected (HTTP %d) to %s\n"+
		"note: bz does not follow redirects when publishing, so credentials reach only the configured URL\n"+
		"help: if that server should receive the upload, point registry.http_put(url = ...) at it",
		method, displayURL(u), status, target)
}

// redirectTarget renders the Location of a redirect when it resolves to an
// http or https URL with a host (a URL with a host is never opaque). The
// statuses are those net/http follows (net/http/client.go, redirectBehavior).
func redirectTarget(u *neturl.URL, status int, location string) (string, bool) {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return "", false
	}
	if location == "" {
		return "", false
	}
	loc, err := u.Parse(location)
	if err != nil || (loc.Scheme != "http" && loc.Scheme != "https") || loc.Host == "" {
		return "", false
	}
	return displayURL(loc), true
}

// Finalize is a no-op for HTTP publisher.
func (p *HTTPPublisher) Finalize(_ context.Context, _ string) error {
	return nil
}

// Type returns the publisher type identifier.
func (p *HTTPPublisher) Type() string {
	return TypeHTTPPut
}

// Close releases this publisher's idle connections. It never touches the
// process-wide default transport or other publishers.
func (p *HTTPPublisher) Close() error {
	p.transport.CloseIdleConnections()
	return nil
}

// url validates a registry path and appends it to the base URL. Each
// segment is also escaped with url.PathEscape, so even a segment that slipped
// past validation is sent as one literal path segment and cannot introduce a
// query, fragment, or decoded "..".
func (p *HTTPPublisher) url(filePath string) (*neturl.URL, error) {
	if err := coord.ValidateRegistryPath(filePath); err != nil {
		return nil, err
	}
	return p.joinURL(filePath)
}

// joinURL appends a slash-separated path to the base URL's path, escaping
// each segment. Escaping leaves "." and ".." unchanged, so those (and empty
// segments) are refused outright. Path and RawPath are both set so the
// escaping survives serialization.
func (p *HTTPPublisher) joinURL(rel string) (*neturl.URL, error) {
	segs := strings.Split(rel, "/")
	for i, s := range segs {
		if s == "" || s == "." || s == ".." {
			return nil, fmt.Errorf("%w: %q", coord.ErrInvalidPath, rel)
		}
		segs[i] = neturl.PathEscape(s)
	}
	escaped := p.basePath + "/" + strings.Join(segs, "/")
	decoded, err := neturl.PathUnescape(escaped)
	if err != nil {
		return nil, fmt.Errorf("%w: %q", coord.ErrInvalidPath, rel)
	}
	u := *p.base
	u.Path = decoded
	u.RawPath = escaped
	return &u, nil
}

// displayURL renders u for messages as printable ASCII, without userinfo,
// query or fragment, any of which can carry a credential.
func displayURL(u *neturl.URL) string {
	c := *u
	c.User = nil
	c.RawQuery, c.ForceQuery, c.Fragment, c.RawFragment = "", false, "", ""
	s := c.String()
	var b strings.Builder
	for i := range len(s) {
		if s[i] > ' ' && s[i] < 0x7f {
			b.WriteByte(s[i])
		} else {
			fmt.Fprintf(&b, "%%%02X", s[i])
		}
	}
	return b.String()
}

// addAuth adds authentication headers to a request.
func (p *HTTPPublisher) addAuth(req *http.Request) {
	// Base-URL userinfo is basic auth that an explicit Authorization
	// replaces, as in net/http's client (net/http/client.go, send).
	if p.userinfo != nil {
		password, _ := p.userinfo.Password()
		req.SetBasicAuth(p.userinfo.Username(), password)
	}

	if p.auth == nil {
		return
	}

	switch p.auth.Type {
	case modules.AuthTypeBasic:
		req.SetBasicAuth(p.auth.Username, p.auth.Password)

	case modules.AuthTypeBearerToken:
		token := p.auth.TokenValue
		if token == "" && p.auth.EnvVar != "" {
			token = os.Getenv(p.auth.EnvVar)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}

	case modules.AuthTypeHeader:
		if p.auth.HeaderName != "" && p.auth.HeaderValue != "" {
			req.Header.Set(p.auth.HeaderName, p.auth.HeaderValue)
		}
	}
}

// contentType returns the MIME type for a file based on its extension.
func (p *HTTPPublisher) contentType(filePath string) string {
	switch {
	case strings.HasSuffix(filePath, ".json"):
		return "application/json"
	case strings.HasSuffix(filePath, ".bazel"):
		return "text/plain"
	case strings.HasSuffix(filePath, ".patch"):
		return "text/x-patch"
	default:
		return "application/octet-stream"
	}
}

// ensureDirectories tries to create parent directories via WebDAV MKCOL.
func (p *HTTPPublisher) ensureDirectories(ctx context.Context, filePath string) error {
	// Get all parent directories
	dirs := p.parentDirs(filePath)

	for _, dir := range dirs {
		u, err := p.joinURL(dir) // dir is a prefix of a path already validated by Put
		if err != nil {
			return err
		}

		if _, _, err := p.send(ctx, "MKCOL", u, nil, ""); err != nil {
			return err
		}

		// Ignore 405 (Method Not Allowed) and 409 (Conflict - already exists)
		// Continue on success or if directory already exists
	}

	return nil
}

// parentDirs returns all parent directories for a path.
func (p *HTTPPublisher) parentDirs(filePath string) []string {
	var dirs []string
	dir := path.Dir(filePath)

	for dir != "." && dir != "/" {
		dirs = append(dirs, dir)
		dir = path.Dir(dir)
	}

	// Reverse so parents come before children
	for i, j := 0, len(dirs)-1; i < j; i, j = i+1, j-1 {
		dirs[i], dirs[j] = dirs[j], dirs[i]
	}

	return dirs
}

// Verify HTTPPublisher implements Publisher.
var _ Publisher = (*HTTPPublisher)(nil)
