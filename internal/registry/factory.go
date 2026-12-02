package registry

import (
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"unicode"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/httpclient"
)

// Well-known registry URLs.
const (
	// DefaultBCR is the default Bazel Central Registry URL: the host in
	// BazelRepositoryModule.DEFAULT_REGISTRIES (lib/bazel/BazelRepositoryModule.java,
	// 9.3.3), which writes it with a trailing slash.
	DefaultBCR = "https://bcr.bazel.build"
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
// Bazel's RegistryFactoryImpl (lib/bazel/bzlmod, 9.3.3) accepts only http://,
// https:// and file:// URLs and rejects a scheme-less path; bz also accepts an
// absolute path (Unix or Windows drive) as a convenience.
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

	return nil, fmt.Errorf("%w: unsupported URL format %q", ErrInvalidRegistry, httpclient.DisplayURL(url))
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
	u, err := url.Parse(raw)
	if err != nil {
		return "", fileURLError(raw, "not a valid URL", "write file:///absolute/path and percent-encode special characters")
	}
	if problem, help := fileURLProblem(u); problem != "" {
		return "", fileURLError(raw, problem, help)
	}
	host := u.Hostname()
	if host == "localhost" {
		host = ""
	}
	p := u.Path
	switch {
	case windows && len(host) == 1:
		return "", fileURLError(raw, fmt.Sprintf("host %q looks like a drive letter, not a server", host),
			"write file:///"+host+":/path for a drive, or file://server/share/path for a share")
	case host != "" && !windows:
		return "", fileURLError(raw, fmt.Sprintf("host %q is not supported on this platform", host),
			"write file:///absolute/path, with three slashes and no host")
	case host != "" && (p == "" || p == "/"):
		return "", fileURLError(raw, "a UNC file URL needs a share", "write file://server/share/dir")
	case host != "":
		return `\\` + host + strings.ReplaceAll(p, "/", `\`), nil
	case p == "":
		return "", fileURLError(raw, "missing path", "write file:///absolute/path")
	case !strings.HasPrefix(p, "/"):
		return "", fileURLError(raw, "the path is not absolute", "write file:///absolute/path")
	}
	return drivePath(p, windows), nil
}

// fileURLProblem reports what a file URL has that no platform accepts.
func fileURLProblem(u *url.URL) (problem, help string) {
	switch {
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return "a file URL cannot have a query or fragment", "percent-encode '?' as %3F and '#' as %23 in the path"
	case u.User != nil:
		return "a file URL cannot have credentials", "write file:///absolute/path"
	case u.Port() != "":
		return "a file URL cannot have a port", "write file:///absolute/path"
	case strings.ContainsFunc(u.Path, unicode.IsControl):
		return "the path contains a control character", "remove it from the path"
	}
	return "", ""
}

func fileURLError(raw, problem, help string) error {
	// RedactURL, not DisplayURL: the problem can be the query or fragment, and a
	// file URL's query is not a secret, so the message must show it.
	return fmt.Errorf("file URL %q: %s\nhelp: %s", bzconfig.RedactURL(raw), problem, help)
}

// drivePath turns /C:/dir into C:\dir and /C: into C:\ on Windows; any other
// path, and every path elsewhere, is returned as is.
func drivePath(p string, windows bool) string {
	switch {
	case windows && len(p) == 3 && isDriveLetter(p[1]) && p[2] == ':':
		return p[1:] + `\`
	case windows && len(p) >= 3 && isWindowsAbsolutePath(p[1:]):
		return strings.ReplaceAll(p[1:], "/", `\`)
	}
	return p
}

func isDriveLetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}
