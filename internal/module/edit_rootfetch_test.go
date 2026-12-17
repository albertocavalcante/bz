package module

import "testing"

func TestRootFetch(t *testing.T) {
	const root = `module(name = "m")
bazel_dep(name = "plain", version = "1.0.0")
bazel_dep(name = "pinned", version = "1.0.0")
bazel_dep(name = "vp")
bazel_dep(name = "multi")
bazel_dep(name = "multiv", version = "1.0.0")
bazel_dep(name = "viareg", version = "1.0.0")
bazel_dep(name = "forked")
bazel_dep(name = "forkedv", version = "1.0.0")
bazel_dep(name = "patched")
single_version_override(module_name = "pinned", version = "2.0.0")
single_version_override(module_name = "vp", version = "3.0.0")
multiple_version_override(module_name = "multi", versions = ["1.0.0", "2.0.0"])
multiple_version_override(module_name = "multiv", versions = ["1.0.0", "2.0.0"])
single_version_override(module_name = "viareg", registry = "https://example.com/reg")
git_override(module_name = "forked", remote = "https://example.com/f.git", commit = "abc")
git_override(module_name = "forkedv", remote = "https://example.com/f.git", commit = "abc")
single_version_override(module_name = "patched", patches = ["//p:x.patch"], patch_strip = 1)
`
	f, err := LoadContent("MODULE.bazel", []byte(root))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, declared string
		wantVersion    string
		wantFetch      bool
	}{
		{"plain", "1.0.0", "1.0.0", true},
		{"pinned", "1.0.0", "2.0.0", true},
		{"vp", "", "3.0.0", true},
		{"multi", "", "", false},
		{"multiv", "1.0.0", "1.0.0", true},
		{"viareg", "1.0.0", "1.0.0", false},
		{"forked", "", "", false},
		{"forkedv", "1.0.0", "1.0.0", true},
		{"patched", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			version, fetch, _, _ := f.RootFetch(tt.name, tt.declared)
			if version != tt.wantVersion || fetch != tt.wantFetch {
				t.Errorf("RootFetch(%q, %q) = (%q, %v), want (%q, %v)", tt.name, tt.declared, version, fetch, tt.wantVersion, tt.wantFetch)
			}
		})
	}
}
