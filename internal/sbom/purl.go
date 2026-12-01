package sbom

import (
	"net/url"
	"strings"
)

// purl returns m's package URL as the registered bazel type defines it
// (https://github.com/package-url/purl-spec/blob/main/types/bazel-definition.json):
// no namespace, an optional version, and a repository_url qualifier for any
// HTTP(S) registry other than the BCR. A module that did not come from an
// HTTP(S) registry (the root, a non-registry override, or a file registry)
// has no purl: without repository_url a purl names a BCR module, and a local
// path identifies nothing off this machine.
func purl(m Module) string {
	repo, ok := repositoryURL(m.Registry)
	if !ok {
		return ""
	}
	var b strings.Builder
	b.WriteString("pkg:bazel/")
	b.WriteString(purlEncode(m.Name))
	if m.Version != "" {
		b.WriteString("@")
		b.WriteString(purlEncode(m.Version))
	}
	if repo != "" {
		b.WriteString("?repository_url=")
		b.WriteString(purlEncode(repo))
	}
	return b.String()
}

// repositoryURL returns the repository_url qualifier for an HTTP(S)
// registry: "" for the BCR (the type's default), otherwise the cleaned URL.
// ok is false for anything that is not an HTTP(S) URL.
func repositoryURL(registryURL string) (repo string, ok bool) {
	u := cleanHTTPURL(registryURL)
	if u == nil {
		return "", false
	}
	if u.Scheme == "https" && u.Hostname() == "bcr.bazel.build" && (u.Port() == "" || u.Port() == "443") && strings.Trim(u.Path, "/") == "" {
		return "", true
	}
	return strings.TrimRight(u.String(), "/"), true
}

// cleanHTTPURL parses an absolute HTTP(S) URL and drops what can carry
// secrets: credentials, path parameters, query and fragment. It returns nil
// for anything else.
func cleanHTTPURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil
	}
	escaped, _, _ := strings.Cut(u.EscapedPath(), ";")
	path, err := url.PathUnescape(escaped)
	if err != nil {
		return nil
	}
	u.User = nil
	u.Host = strings.ToLower(u.Host)
	u.Path, u.RawPath = path, escaped
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = "", false, "", ""
	return u
}

// purlEncode percent-encodes every byte except ASCII letters, digits, the
// punctuation ".-_~" and ':' (ECMA-427 clause 5.4).
func purlEncode(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9',
			c == '.', c == '-', c == '_', c == '~', c == ':':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0xf])
		}
	}
	return b.String()
}
