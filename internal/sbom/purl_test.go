package sbom

import (
	"net/url"
	"strings"
	"testing"
)

func TestPURL(t *testing.T) {
	const curl = "pkg:bazel/curl@8.8.0"
	tests := []struct {
		name     string
		registry string
		want     string
	}{
		{"BCR", "https://bcr.bazel.build", curl},
		{"BCR with trailing slashes", "https://bcr.bazel.build//", curl},
		{"BCR in upper case with default port", "https://BCR.Bazel.Build:443/", curl},
		{"BCR over plain HTTP", "http://bcr.bazel.build", curl + "?repository_url=http:%2F%2Fbcr.bazel.build"},
		{"BCR on another port", "https://bcr.bazel.build:8443", curl + "?repository_url=https:%2F%2Fbcr.bazel.build:8443"},
		{"private registry", "https://example.org/bazel-registry", curl + "?repository_url=https:%2F%2Fexample.org%2Fbazel-registry"},
		{
			"private registry with secrets", "https://ci:token@Example.org/bazel-registry;key=1/?private_token=SECRET#frag",
			curl + "?repository_url=https:%2F%2Fexample.org%2Fbazel-registry",
		},
		{"plain HTTP registry", "http://10.0.0.5:8080", curl + "?repository_url=http:%2F%2F10.0.0.5:8080"},
		{"escaped path", "https://example.org/a%2Fb/c%3Bd;key=1", curl + "?repository_url=https:%2F%2Fexample.org%2Fa%252Fb%2Fc%253Bd"},
		{"file URL registry", "file:///srv/registry", ""},
		{"absolute path registry", "/home/me/registry/", ""},
		{"Windows path registry", `C:\registry`, ""},
		{"unparseable registry", "https://exa mple.org/%zz", ""},
		{"not from a registry", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := Module{Name: "curl", Version: "8.8.0", Registry: tt.registry}
			if got := purl(m); got != tt.want {
				t.Errorf("purl(registry %q) = %q, want %q", tt.registry, got, tt.want)
			}
		})
	}
}

func TestPURLEncoding(t *testing.T) {
	tests := []struct {
		module Module
		want   string
	}{
		{Module{Name: "curl", Version: "8.8.0.bcr.1+b2", Registry: bcr}, "pkg:bazel/curl@8.8.0.bcr.1%2Bb2"},
		{Module{Name: "rules_go", Registry: bcr}, "pkg:bazel/rules_go"},
	}
	for _, tt := range tests {
		if got := purl(tt.module); got != tt.want {
			t.Errorf("purl(%s) = %q, want %q", tt.module.Key(), got, tt.want)
		}
	}
}

func TestSPDXID(t *testing.T) {
	tests := []struct {
		module Module
		want   string
	}{
		{Module{Name: "a_b", Version: "1.0"}, "SPDXRef-Package-a-b-1.0-c39e07d44c2b7e7c"},
		{Module{Name: "a-b", Version: "1.0"}, "SPDXRef-Package-a-b-1.0-55c7017def50702c"},
		{Module{Name: "base", Version: "1.1+build.2"}, "SPDXRef-Package-base-1.1-build.2-f456dc2b7e20bc0d"},
		{Module{Name: "over"}, "SPDXRef-Package-over-0bf809160e510181"},
		{Module{}, "SPDXRef-Package-root-d541589a652c2bfd"},
	}
	for _, tt := range tests {
		t.Run(tt.module.Key(), func(t *testing.T) {
			if got := spdxID(tt.module); got != tt.want {
				t.Errorf("spdxID(%s) = %q, want %q", tt.module.Key(), got, tt.want)
			}
		})
	}
}

func FuzzPURLEncode(f *testing.F) {
	for _, seed := range []string{"rules_go", "8.8.0.bcr.1+b2", "https://example.org/bazel-registry", "a b%c/d?e#f&g=h@i", "\x00\xff"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		enc := purlEncode(s)
		if i := strings.IndexFunc(enc, func(r rune) bool {
			return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_~:%", r)
		}); i >= 0 {
			t.Fatalf("purlEncode(%q) = %q keeps %q unencoded", s, enc, enc[i])
		}
		if dec, err := url.PathUnescape(enc); err != nil || dec != s {
			t.Fatalf("purlEncode(%q) = %q, which decodes to %q (%v)", s, enc, dec, err)
		}
	})
}

func TestDownloadLocation(t *testing.T) {
	tests := []struct {
		name   string
		source *Source
		want   string
	}{
		{"archive", &Source{Type: "archive", URL: "https://example.com/a.tar.gz"}, "https://example.com/a.tar.gz"},
		{"archive with secrets", &Source{Type: "archive", URL: "https://u:p@Example.com/a.tar.gz?token=SECRET#x"}, "https://example.com/a.tar.gz"},
		{"archive from a file URL", &Source{Type: "archive", URL: "file:///srv/a.tar.gz"}, "NOASSERTION"},
		{"git commit", &Source{Type: "git_repository", Remote: "https://github.com/x/y.git", Commit: "0123abcd", Tag: "v1"}, "git+https://github.com/x/y.git@0123abcd"},
		{"git tag", &Source{Type: "git_repository", Remote: "https://github.com/x/y.git", Tag: "v1", Branch: "main"}, "git+https://github.com/x/y.git@v1"},
		{"git branch", &Source{Type: "git_repository", Remote: "https://github.com/x/y.git", Branch: "main"}, "git+https://github.com/x/y.git@main"},
		{"git without revision", &Source{Type: "git_repository", Remote: "https://github.com/x/y.git"}, "git+https://github.com/x/y.git"},
		{"git over SSH", &Source{Type: "git_repository", Remote: "git@github.com:x/y.git", Commit: "0123abcd"}, "NOASSERTION"},
		{"local path", &Source{Type: "local_path"}, "NOASSERTION"},
		{"no source", nil, "NOASSERTION"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := downloadLocation(tt.source); got != tt.want {
				t.Errorf("downloadLocation(%+v) = %q, want %q", tt.source, got, tt.want)
			}
		})
	}
}
