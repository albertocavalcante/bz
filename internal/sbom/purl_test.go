package sbom

import (
	"net/url"
	"strings"
	"testing"
)

func TestPURL(t *testing.T) {
	tests := []struct {
		name   string
		module Module
		want   string
	}{
		{"BCR", Module{Name: "rules_go", Version: "0.50.1", Registry: "https://bcr.bazel.build"}, "pkg:bazel/rules_go@0.50.1"},
		{"BCR with trailing slash", Module{Name: "rules_go", Version: "0.50.1", Registry: "https://bcr.bazel.build/"}, "pkg:bazel/rules_go@0.50.1"},
		{"build metadata", Module{Name: "curl", Version: "8.8.0.bcr.1+b2", Registry: bcr}, "pkg:bazel/curl@8.8.0.bcr.1%2Bb2"},
		{"no version", Module{Name: "rules_go", Registry: bcr}, "pkg:bazel/rules_go"},
		{
			"private registry", Module{Name: "curl", Version: "8.8.0", Registry: "https://example.org/bazel-registry"},
			"pkg:bazel/curl@8.8.0?repository_url=https:%2F%2Fexample.org%2Fbazel-registry",
		},
		{
			"private registry with trailing slash and credentials", Module{Name: "curl", Version: "8.8.0", Registry: "https://ci:token@example.org/bazel-registry/"},
			"pkg:bazel/curl@8.8.0?repository_url=https:%2F%2Fexample.org%2Fbazel-registry",
		},
		{"plain HTTP registry", Module{Name: "curl", Version: "8.8.0", Registry: "http://10.0.0.5:8080"}, "pkg:bazel/curl@8.8.0?repository_url=http:%2F%2F10.0.0.5:8080"},
		{"file URL registry", Module{Name: "curl", Version: "8.8.0", Registry: "file:///srv/registry"}, "pkg:bazel/curl@8.8.0"},
		{"absolute path registry", Module{Name: "curl", Version: "8.8.0", Registry: "/home/me/registry/"}, "pkg:bazel/curl@8.8.0"},
		{"Windows path registry", Module{Name: "curl", Version: "8.8.0", Registry: `C:\registry`}, "pkg:bazel/curl@8.8.0"},
		{"not from a registry", Module{Name: "my_app", Version: "1.0"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := purl(tt.module); got != tt.want {
				t.Errorf("purl(%+v) = %q, want %q", tt.module, got, tt.want)
			}
		})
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
