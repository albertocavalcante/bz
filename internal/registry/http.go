package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/httpclient"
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
		baseURL:    baseURL,
		httpClient: NewHTTPClient(redirectPolicy.Help),
	}
}

// NewHTTPClient returns a client with the registry access policy: a private
// transport, the registry timeout and redirectPolicy. help replaces the help
// line for a refused redirect, so it can name where the caller's registry
// URL is set.
func NewHTTPClient(help string) *http.Client {
	policy := redirectPolicy
	policy.Help = help
	return &http.Client{
		Timeout:       httpTimeout,
		Transport:     httpclient.Transport(),
		CheckRedirect: policy.CheckRedirect,
	}
}

// redirectPolicy is the registry client's redirect rule. The client fetches
// only registry files (metadata.json, MODULE.bazel, source.json, index.json,
// listings, patch and overlay attachments), never source archives, so there is
// no CDN hop to allow.
var redirectPolicy = httpclient.RedirectPolicy{
	Subject:           "registry",
	AllowHTTPSUpgrade: true,
	Help: "change the registry URL to the redirect target if you trust it: --registry, BZ_REGISTRY, " +
		"or the registry in the sync config",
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

	url, err := r.url(moduleBazelPathFor(ctx, module, version))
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
	if err := r.checkBase(); err != nil {
		return nil, err
	}

	// Strategy 1: Try index.json
	modules, err := r.listFromIndexJSON(ctx)
	if err == nil {
		return modules, nil
	}
	if !errors.Is(err, ErrModuleNotFound) && !errors.Is(err, ErrListingNotSupported) {
		return nil, err // unreachable server, bad status or cut-off body: not "no listing"
	}

	// Strategy 2: Try directory listing (HTML or nginx JSON)
	modules, err = r.listFromDirectoryListing(ctx)
	if err == nil {
		return modules, nil
	}
	if !errors.Is(err, ErrModuleNotFound) && !errors.Is(err, ErrListingNotSupported) {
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
		return nil, fmt.Errorf("%w: index.json is not a list of module names", ErrListingNotSupported)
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
		if errors.Is(err, ErrModuleNotFound) {
			continue // Try next URL
		}
		if err != nil {
			return nil, err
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
		return nil, "", fmt.Errorf("fetch %s: %w", httpclient.DisplayURL(url), httpclient.RedactError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, "", ErrModuleNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("HTTP %d from %s", resp.StatusCode, httpclient.DisplayURL(url))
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
		return nil, fmt.Errorf("%w: the directory listing is not nginx autoindex JSON", ErrListingNotSupported)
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

// fetch performs an HTTP GET and returns the response body.
func (r *HTTPRegistry) fetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", httpclient.DisplayURL(url), httpclient.RedactError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrModuleNotFound
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, httpclient.DisplayURL(url))
	}

	return readBody(resp.Body, maxFetchResponseBytes, "response")
}

// readBody reads a whole body of at most limit bytes. A body that ends early
// (connection dropped, fewer bytes than Content-Length) or is longer than
// limit is an error, never a shorter body.
func readBody(r io.Reader, limit int, what string) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", what, err)
	}
	if len(body) > limit {
		return nil, fmt.Errorf("%s exceeds %d-byte limit", what, limit)
	}
	return body, nil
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

	url, err := r.url(sourcePathFor(ctx, module, version))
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
	rel, err := versionFilePath(ctx, module, version, name)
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
	if err := r.checkBase(); err != nil {
		return "", err
	}
	return r.baseURL + "/" + rel, nil
}

// checkBase refuses a base URL with a query or fragment. Paths are appended
// as text, as in Bazel, so they would end up inside it. The URL is shown
// without them: a query can hold a token.
func (r *HTTPRegistry) checkBase() error {
	if strings.ContainsAny(r.baseURL, "?#") {
		return fmt.Errorf("registry URL %s cannot carry a query or fragment: requests append their paths to it",
			httpclient.DisplayURL(r.baseURL))
	}
	return nil
}

// Verify HTTPRegistry implements Registry and SourceGetter.
var _ Registry = (*HTTPRegistry)(nil)
var _ SourceGetter = (*HTTPRegistry)(nil)
