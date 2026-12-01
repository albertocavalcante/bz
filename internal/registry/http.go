package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/coord"
)

// HTTPRegistry implements Registry for HTTP/HTTPS registries.
type HTTPRegistry struct {
	baseURL    string
	httpClient *http.Client
}

// HTTP client configuration.
const (
	httpTimeout = 30 * time.Second
)

// Maximum response body sizes for HTTP reads. A registry file (metadata.json,
// MODULE.bazel, source.json, index.json) is KiB-sized and a listing of every
// module is far below a MiB, so these only bound memory against a server that
// never stops sending. A body over the limit is an error, not a prefix: a
// registry that legitimately serves more cannot be read until the limit is
// raised.
const (
	maxFetchResponseBytes     = 50 << 20 // 50 MiB
	maxDirectoryResponseBytes = 10 << 20 // 10 MiB
)

// nginx autoindex entry types.
const (
	nginxTypeDirectory = "directory"
)

// NewHTTPRegistry creates a new HTTP-based registry.
func NewHTTPRegistry(baseURL string) *HTTPRegistry {
	// Normalize URL (remove trailing slash)
	baseURL = strings.TrimSuffix(baseURL, "/")

	return &HTTPRegistry{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout:       httpTimeout,
			Transport:     newTransport(),
			CheckRedirect: sameOriginRedirect,
		},
	}
}

// newTransport returns a transport private to one registry. The zero-value
// client uses http.DefaultTransport, which anything in the process can flush
// with CloseIdleConnections (httptest.Server.Close does), failing in-flight
// requests with "http: CloseIdleConnections called". A default replaced by
// another RoundTripper (instrumentation, a test spy) cannot be cloned and is
// used as is so it keeps seeing the registry's requests (the request-counting
// spy in cmd/offline_test.go relies on this).
func newTransport() http.RoundTripper {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	return http.DefaultTransport
}

// maxRedirects matches net/http's default limit.
const maxRedirects = 10

// sameOriginRedirect follows a redirect only when it stays on the origin
// (scheme, host and port) of the original request, or upgrades http to https
// on the same host (bcr.bazel.build redirects http requests this way). This is
// deliberately stricter than net/http and Bazel's HttpConnector, which follow
// any http(s) redirect. The registry client fetches only
// registry files (metadata.json, MODULE.bazel, source.json, index.json,
// listings, patch and overlay attachments), never source archives, so there
// is no CDN hop to allow; a redirect elsewhere would let the registry choose
// which server answers.
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	first, prev := via[0].URL, via[len(via)-1].URL
	if redirectAllowed(first, prev, req.URL) {
		return nil
	}
	return fmt.Errorf("redirect leaves the registry origin: %s -> %s\n"+
		"note: only redirects within the same scheme, host and port, or from http to https on the same host, are followed\n"+
		"help: change the registry URL to the redirect target if you trust it: --registry, BZ_REGISTRY, "+
		"[network] registry in .bzconfig.toml, or the registry in the sync config",
		displayURL(first), displayURL(req.URL))
}

func redirectAllowed(first, prev, next *url.URL) bool {
	if prev.Scheme == TypeHTTPS && next.Scheme == TypeHTTP {
		return false
	}
	if origin(next) == origin(first) {
		return true
	}
	return first.Scheme == TypeHTTP && next.Scheme == TypeHTTPS &&
		strings.EqualFold(first.Hostname(), next.Hostname()) && (next.Port() == "" || next.Port() == "443")
}

// displayURL quotes a URL for a message: credentials are redacted and the
// query and fragment (signed-URL secrets) are dropped; %q escapes control
// and bidirectional characters that an untrusted Location header may carry.
func displayURL(u *url.URL) string {
	c := withoutQuery(*u)
	return fmt.Sprintf("%q", bzconfig.RedactURL(c.String()))
}

// origin returns scheme://host:port with the default port made explicit.
func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		if u.Scheme == TypeHTTPS {
			port = "443"
		} else {
			port = "80"
		}
	}
	return strings.ToLower(u.Scheme) + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// Type returns the registry type identifier.
func (r *HTTPRegistry) Type() string {
	if strings.HasPrefix(r.baseURL, "https://") {
		return TypeHTTPS
	}
	return TypeHTTP
}

// String returns a human-readable representation.
func (r *HTTPRegistry) String() string {
	return r.baseURL
}

// GetMetadata fetches the metadata.json for a module.
func (r *HTTPRegistry) GetMetadata(ctx context.Context, module string) (*Metadata, error) {
	if err := coord.ValidateModuleName(module); err != nil {
		return nil, err
	}
	url, err := r.url(MetadataPath(module))
	if err != nil {
		return nil, err
	}

	data, err := r.fetch(ctx, url)
	if err != nil {
		return nil, err
	}

	var meta Metadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("parse metadata: %w", err)
	}

	return &meta, nil
}

// GetModuleBazel fetches the MODULE.bazel content for a specific version.
func (r *HTTPRegistry) GetModuleBazel(ctx context.Context, module, version string) ([]byte, error) {
	if err := coord.Validate(module, version); err != nil {
		return nil, err
	}

	// First verify module exists by checking metadata
	_, err := r.GetMetadata(ctx, module)
	if err != nil {
		return nil, err
	}

	url, err := r.url(ModuleBazelPath(module, version))
	if err != nil {
		return nil, err
	}
	data, err := r.fetch(ctx, url)
	if err != nil {
		// If module exists but version doesn't, return ErrVersionNotFound
		if errors.Is(err, ErrModuleNotFound) {
			return nil, ErrVersionNotFound
		}
		return nil, err
	}

	return data, nil
}

// ListModules returns all module names in the registry.
// It tries multiple strategies: index.json, HTML directory listing, nginx JSON autoindex.
func (r *HTTPRegistry) ListModules(ctx context.Context) ([]string, error) {
	// Strategy 1: Try index.json
	modules, err := r.listFromIndexJSON(ctx)
	if err == nil {
		return modules, nil
	}
	if isBodyError(err) {
		return nil, err
	}

	// Strategy 2: Try directory listing (HTML or nginx JSON)
	modules, err = r.listFromDirectoryListing(ctx)
	if err == nil {
		return modules, nil
	}
	if isBodyError(err) {
		return nil, err
	}

	return nil, ErrListingNotSupported
}

// listFromIndexJSON tries to fetch modules from index.json.
func (r *HTTPRegistry) listFromIndexJSON(ctx context.Context) ([]string, error) {
	url := r.baseURL + "/" + ModulesIndexPath()

	data, err := r.fetch(ctx, url)
	if err != nil {
		return nil, err
	}

	var modules []string
	if err := json.Unmarshal(data, &modules); err != nil {
		return nil, err
	}

	sort.Strings(modules)
	return modules, nil
}

// listFromDirectoryListing tries to parse directory listing (HTML or nginx JSON).
func (r *HTTPRegistry) listFromDirectoryListing(ctx context.Context) ([]string, error) {
	// Try with trailing slash first (common convention), then without
	urls := []string{
		r.baseURL + "/" + ModulesDir + "/",
		r.baseURL + "/" + ModulesDir,
	}

	for _, url := range urls {
		body, contentType, err := r.fetchDirectoryListing(ctx, url)
		if isBodyError(err) {
			return nil, err
		}
		if err != nil {
			continue // Try next URL
		}

		// Try nginx JSON autoindex
		if strings.Contains(contentType, "application/json") {
			return r.parseNginxAutoindex(body)
		}

		// Try HTML directory listing
		if strings.Contains(contentType, "text/html") {
			return r.parseHTMLDirectoryListing(body)
		}
	}

	return nil, ErrListingNotSupported
}

// fetchDirectoryListing fetches a URL and returns body and content-type if successful.
func (r *HTTPRegistry) fetchDirectoryListing(ctx context.Context, url string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	body, err := readBody(resp.Body, maxDirectoryResponseBytes, "directory listing")
	if err != nil {
		return nil, "", err
	}

	return body, resp.Header.Get("Content-Type"), nil
}

// nginxAutoindexEntry represents an entry in nginx JSON autoindex.
type nginxAutoindexEntry struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// parseNginxAutoindex parses nginx JSON autoindex format.
func (r *HTTPRegistry) parseNginxAutoindex(body []byte) ([]string, error) {
	var entries []nginxAutoindexEntry
	if err := json.Unmarshal(body, &entries); err != nil {
		return nil, err
	}

	var modules []string
	for _, entry := range entries {
		if entry.Type == nginxTypeDirectory {
			modules = append(modules, entry.Name)
		}
	}

	sort.Strings(modules)
	return modules, nil
}

// htmlHrefPattern matches href attributes in anchor tags.
var htmlHrefPattern = regexp.MustCompile(`<a\s+href="([^"]+)/"`)

// parseHTMLDirectoryListing parses Apache/nginx HTML directory listing.
func (r *HTTPRegistry) parseHTMLDirectoryListing(body []byte) ([]string, error) {
	matches := htmlHrefPattern.FindAllSubmatch(body, -1)
	if len(matches) == 0 {
		return nil, ErrListingNotSupported
	}

	var modules []string
	for _, match := range matches {
		name := string(match[1])
		// Skip parent directory and hidden files
		if name == ".." || strings.HasPrefix(name, ".") {
			continue
		}
		modules = append(modules, name)
	}

	if len(modules) == 0 {
		return nil, ErrListingNotSupported
	}

	sort.Strings(modules)
	return modules, nil
}

func isBodyError(err error) bool {
	var be bodyError
	return errors.As(err, &be)
}

// fetch performs an HTTP GET and returns the response body.
func (r *HTTPRegistry) fetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", bzconfig.RedactURL(url), redactTransportError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrModuleNotFound
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, bzconfig.RedactURL(url))
	}

	return readBody(resp.Body, maxFetchResponseBytes, "response")
}

// bodyError marks a response body that was cut off or over the size limit.
// Callers that try several strategies must stop on it instead of trying the
// next one, or an incomplete registry file would look like an absent one.
type bodyError struct{ err error }

func (e bodyError) Error() string { return e.err.Error() }
func (e bodyError) Unwrap() error { return e.err }

// readBody reads a whole body of at most limit bytes. A body that ends early
// (connection dropped, fewer bytes than Content-Length) or is longer than
// limit is an error, never a shorter body.
func readBody(r io.Reader, limit int, what string) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return nil, bodyError{fmt.Errorf("read %s: %w", what, err)}
	}
	if len(body) > limit {
		return nil, bodyError{fmt.Errorf("%s exceeds %d-byte limit", what, limit)}
	}
	return body, nil
}

// withoutQuery returns u without its query and fragment; they may hold
// signed-URL secrets from a redirect's Location header.
func withoutQuery(u url.URL) url.URL {
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = "", false, "", ""
	return u
}

// displayTransportURL redacts credentials and drops the query and fragment
// from the URL of a transport error. A string that does not parse is cut at
// the first '?' or '#' instead of being shown whole.
func displayTransportURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		if i := strings.IndexAny(raw, "?#"); i >= 0 {
			raw = raw[:i]
		}
		return bzconfig.RedactURL(raw)
	}
	c := withoutQuery(*u)
	return bzconfig.RedactURL(c.String())
}

// redactTransportError copies URL errors with credential-free display data
// while preserving the underlying cause for errors.Is and errors.As.
func redactTransportError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	return &url.Error{
		Op:  urlErr.Op,
		URL: displayTransportURL(urlErr.URL),
		Err: redactTransportError(urlErr.Err),
	}
}

// GetSource fetches the source.json content for a specific version.
func (r *HTTPRegistry) GetSource(ctx context.Context, module, version string) ([]byte, error) {
	if err := coord.Validate(module, version); err != nil {
		return nil, err
	}

	// First verify module exists by checking metadata
	_, err := r.GetMetadata(ctx, module)
	if err != nil {
		return nil, err
	}

	url, err := r.url(SourcePath(module, version))
	if err != nil {
		return nil, err
	}
	data, err := r.fetch(ctx, url)
	if err != nil {
		// If module exists but version doesn't, return ErrVersionNotFound
		if errors.Is(err, ErrModuleNotFound) {
			return nil, ErrVersionNotFound
		}
		return nil, err
	}

	return data, nil
}

// GetVersionFile fetches an auxiliary file from the version directory.
func (r *HTTPRegistry) GetVersionFile(ctx context.Context, module, version, name string) ([]byte, error) {
	rel, err := versionFilePath(module, version, name)
	if err != nil {
		return nil, err
	}
	url, err := r.url(rel)
	if err != nil {
		return nil, err
	}
	return r.fetch(ctx, url)
}

// url appends a slash-separated registry path (built from validated
// coordinates) to the base URL, refusing any path that is not under the
// modules directory so a request can never address a location above it.
func (r *HTTPRegistry) url(rel string) (string, error) {
	if err := checkModulesRel(rel); err != nil {
		return "", err
	}
	return r.baseURL + "/" + rel, nil
}

// Verify HTTPRegistry implements Registry and SourceGetter.
var _ Registry = (*HTTPRegistry)(nil)
var _ SourceGetter = (*HTTPRegistry)(nil)
