package sbom

import (
	"net/url"
	"strings"

	"github.com/albertocavalcante/bz/internal/registry"
)

// purl returns m's package URL as the registered bazel type defines it
// (https://github.com/package-url/purl-spec/blob/main/types/bazel-definition.json):
// no namespace, an optional version, and a repository_url qualifier for any
// registry other than the BCR. A module that did not come from a registry
// (the root, or one with a non-registry override) has no purl, because a
// purl without repository_url names a BCR module.
func purl(m Module) string {
	if m.Registry == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("pkg:bazel/")
	b.WriteString(purlEncode(m.Name))
	if m.Version != "" {
		b.WriteString("@")
		b.WriteString(purlEncode(m.Version))
	}
	if repo := repositoryURL(m.Registry); repo != "" {
		b.WriteString("?repository_url=")
		b.WriteString(purlEncode(repo))
	}
	return b.String()
}

// repositoryURL returns the repository_url qualifier value for a registry,
// or "" for the BCR (the type's default) and for local registries, whose
// path would not identify anything off this machine. Credentials are dropped.
func repositoryURL(registryURL string) string {
	u, err := url.Parse(registryURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	u.User = nil
	repo := strings.TrimSuffix(u.String(), "/")
	if repo == registry.DefaultBCR {
		return ""
	}
	return repo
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
