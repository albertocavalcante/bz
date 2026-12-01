package registry

import (
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/albertocavalcante/go-bcr"

	"github.com/albertocavalcante/bz/internal/bzconfig"
)

// Well-known registry URLs.
const (
	// DefaultBCR is the default Bazel Central Registry URL.
	DefaultBCR = "https://bcr.bazel.build"

	// CloudflareMirror is the Cloudflare mirror of BCR.
	CloudflareMirror = "https://bcr.cloudflaremirrors.com"
)

// URL scheme prefixes.
const (
	schemeHTTPS = "https://"
	schemeHTTP  = "http://"
	schemeFile  = "file://"
)

// New creates a Registry from a URL string.
//
// Supported URL formats:
//   - https://example.com/registry - HTTP registry
//   - http://example.com/registry - HTTP registry
//   - file:///path/to/registry - Filesystem registry
//   - /absolute/path - Filesystem registry (implicit file://)
//
// Returns ErrInvalidRegistry for unsupported formats.
func New(url string) (Registry, error) {
	if url == "" {
		return nil, ErrInvalidRegistry
	}

	// HTTPS
	if strings.HasPrefix(url, schemeHTTPS) {
		return NewHTTPRegistry(url), nil
	}

	// HTTP
	if strings.HasPrefix(url, schemeHTTP) {
		return NewHTTPRegistry(url), nil
	}

	// Explicit file:// URL
	if strings.HasPrefix(url, schemeFile) {
		path, err := fileURLPath(url, runtime.GOOS == "windows")
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidRegistry, err)
		}
		return NewFileRegistry(path), nil
	}

	// Absolute path (Unix-style)
	if strings.HasPrefix(url, "/") {
		return NewFileRegistry(url), nil
	}

	// Windows absolute paths (C:\... or C:/...)
	if isWindowsAbsolutePath(url) {
		return NewFileRegistry(url), nil
	}

	return nil, fmt.Errorf("%w: unsupported URL format %q", ErrInvalidRegistry, bzconfig.RedactURL(url))
}

// Default returns the default BCR registry.
func Default() Registry {
	return NewHTTPRegistry(DefaultBCR)
}

// MustNew is like New but panics on error.
// Use only for compile-time constant URLs.
func MustNew(url string) Registry {
	reg, err := New(url)
	if err != nil {
		panic(err)
	}
	return reg
}

// Options for creating registries with additional features.
type options struct {
	cacheDir string
	cacheTTL time.Duration
}

// Option configures registry creation.
type Option func(*options)

// WithCacheDir enables caching in the specified directory.
// Only applies to HTTP registries.
func WithCacheDir(dir string) Option {
	return func(o *options) {
		o.cacheDir = dir
	}
}

// WithCacheTTL sets the cache time-to-live duration.
// Only applies when caching is enabled.
// Default: 1 hour
func WithCacheTTL(ttl time.Duration) Option {
	return func(o *options) {
		o.cacheTTL = ttl
	}
}

// NewWithOptions creates a Registry from a URL string with optional configuration.
// Uses go-bcr for the underlying implementation, which provides caching support.
//
// Supported URL formats:
//   - https://example.com/registry - HTTP registry (with optional caching)
//   - http://example.com/registry - HTTP registry (with optional caching)
//   - file:///path/to/registry - Filesystem registry
//   - /absolute/path - Filesystem registry (implicit file://)
//   - C:\path - Filesystem registry (Windows)
//
// Returns ErrInvalidRegistry for unsupported formats.
func NewWithOptions(url string, opts ...Option) (Registry, error) {
	if url == "" {
		return nil, ErrInvalidRegistry
	}

	cfg := &options{
		cacheTTL: time.Hour, // Default TTL
	}
	for _, opt := range opts {
		opt(cfg)
	}

	// Try file registry first (via go-bcr)
	if fileReg, ok := bcr.NewFileRegistryFromURL(url); ok {
		return FromBCR(fileReg), nil
	}

	// HTTPS
	if strings.HasPrefix(url, schemeHTTPS) {
		return newHTTPRegistryWithBCR(url, cfg), nil
	}

	// HTTP
	if strings.HasPrefix(url, schemeHTTP) {
		return newHTTPRegistryWithBCR(url, cfg), nil
	}

	return nil, fmt.Errorf("%w: unsupported URL format %q", ErrInvalidRegistry, bzconfig.RedactURL(url))
}

// newHTTPRegistryWithBCR creates an HTTP registry using go-bcr.
func newHTTPRegistryWithBCR(url string, cfg *options) Registry {
	bcrOpts := []bcr.Option{
		bcr.WithBaseURL(url),
	}

	if cfg.cacheDir != "" {
		bcrOpts = append(bcrOpts, bcr.WithCacheDir(cfg.cacheDir))
		if cfg.cacheTTL > 0 {
			bcrOpts = append(bcrOpts, bcr.WithCacheTTL(cfg.cacheTTL))
		}
	}

	client := bcr.New(bcrOpts...)
	return FromBCR(client)
}

// isWindowsAbsolutePath checks if a path is a Windows absolute path.
// Matches patterns like: C:\path, C:/path, D:\path, d:/path
// Does NOT match: C:path (relative), C: (just drive), or UNC paths.
func isWindowsAbsolutePath(path string) bool {
	if len(path) < 3 {
		return false
	}

	// Check for drive letter (A-Z or a-z)
	letter := path[0]
	if (letter < 'A' || letter > 'Z') && (letter < 'a' || letter > 'z') {
		return false
	}

	// Must be followed by colon
	if path[1] != ':' {
		return false
	}

	// Must be followed by path separator (\ or /)
	return path[2] == '\\' || path[2] == '/'
}

// fileURLPath converts a file:// URL to a filesystem path for the given
// platform (windows is a parameter so every platform's rules are testable on
// any OS). The URL is parsed with net/url, so the path is percent-decoded.
// On Windows a drive path /C:/dir becomes C:\dir and a host names a UNC
// share: file://server/share/dir is \\server\share\dir. Elsewhere /C:/dir is
// an ordinary absolute path and a host is refused.
func fileURLPath(raw string, windows bool) (string, error) {
	shown := bzconfig.RedactURL(raw)
	fail := func(problem, help string) (string, error) {
		return "", fmt.Errorf("file URL %q: %s\nhelp: %s", shown, problem, help)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fail("not a valid URL", "write file:///absolute/path and percent-encode special characters")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fail("a file URL cannot have a query or fragment", "percent-encode '?' as %3F and '#' as %23 in the path")
	}
	if u.User != nil {
		return fail("a file URL cannot have credentials", "write file:///absolute/path")
	}
	if u.Port() != "" {
		return fail("a file URL cannot have a port", "write file:///absolute/path")
	}
	for _, r := range u.Path {
		if unicode.IsControl(r) {
			return fail("the path contains a control character", "remove it from the path")
		}
	}
	host := u.Hostname()
	if host == "localhost" {
		host = ""
	}
	p := u.Path
	switch {
	case windows && len(host) == 1:
		return fail(fmt.Sprintf("host %q looks like a drive letter, not a server", host),
			"write file:///"+host+":/path for a drive, or file://server/share/path for a share")
	case host != "" && !windows:
		return fail(fmt.Sprintf("host %q is not supported on this platform", host),
			"write file:///absolute/path, with three slashes and no host")
	case host != "":
		if p == "" || p == "/" {
			return fail("a UNC file URL needs a share", "write file://server/share/dir")
		}
		return `\\` + host + strings.ReplaceAll(p, "/", `\`), nil
	case p == "":
		return fail("missing path", "write file:///absolute/path")
	case !strings.HasPrefix(p, "/"):
		return fail("the path is not absolute", "write file:///absolute/path")
	}
	if windows && len(p) == 3 && isDriveLetter(p[1]) && p[2] == ':' {
		return p[1:] + `\`, nil
	}
	if windows && len(p) >= 3 && isWindowsAbsolutePath(p[1:]) {
		return strings.ReplaceAll(p[1:], "/", `\`), nil
	}
	return p, nil
}

func isDriveLetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}
