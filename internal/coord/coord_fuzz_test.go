package coord

import (
	"path/filepath"
	"strings"
	"testing"
)

// fuzzBase stands for a registry or cache directory.
var fuzzBase = filepath.Join(string(filepath.Separator), "registry", "modules")

const sep = string(filepath.Separator)

// FuzzValidate checks the name and version rules as their documentation
// states them, and that an accepted pair joins onto a directory unchanged.
// Seeds include names and versions from the Bazel Central Registry files in
// internal/module/testdata/bcr, and near misses.
func FuzzValidate(f *testing.F) {
	for _, s := range [][2]string{
		{"rules_go", "0.50.1"}, {"abseil-cpp", "20240722.0.bcr.1"}, {"bazel_skylib", "1.7.1"},
		{"rules_python", "1.0.0"}, {"gazelle", "0.40.0"}, {"io_bazel_rules_go", "1.0.0-rc1+build.5"},
		{"rules_go/..", ".."}, {".", "."}, {"Rules_go", "1..0"}, {"x-", "1.0/x"}, {"a\x00", "1.0\n"},
		{strings.Repeat("a", MaxCoordinateLen+1), "1.0"}, {"a", "1." + strings.Repeat("0", MaxCoordinateLen)},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, name, version string) {
		if got, want := ValidateModuleName(name) == nil, nameRule(name); got != want {
			t.Fatalf("ValidateModuleName(%q) accepted = %v, want %v", name, got, want)
		}
		if ValidateVersion(version) == nil && !versionChars(version) {
			t.Fatalf("ValidateVersion(%q) accepted a version that is not a plain path segment", version)
		}
		if Validate(name, version) != nil {
			return
		}
		got, err := Join(fuzzBase, name, version, "MODULE.bazel")
		if want := fuzzBase + sep + name + sep + version + sep + "MODULE.bazel"; err != nil || got != want {
			t.Fatalf("Join(%q, %q) = %q, %v; want %q", name, version, got, err, want)
		}
	})
}

// nameRule is ValidateModuleName's documented rule: at most MaxCoordinateLen
// bytes, a lowercase letter first, a lowercase letter or digit last, and only
// a-z, 0-9, '.', '-' and '_'.
func nameRule(name string) bool {
	if name == "" || len(name) > MaxCoordinateLen {
		return false
	}
	lowerOrDigit := func(c byte) bool { return 'a' <= c && c <= 'z' || '0' <= c && c <= '9' }
	for i := range len(name) {
		if c := name[i]; !lowerOrDigit(c) && c != '.' && c != '-' && c != '_' {
			return false
		}
	}
	first, last := name[0], name[len(name)-1]
	return 'a' <= first && first <= 'z' && lowerOrDigit(last)
}

// versionChars reports whether version is a non-empty segment of A-Z, a-z,
// 0-9, '.', '-' and '+' that is neither "." nor "..".
func versionChars(version string) bool {
	if version == "" || version == "." || version == ".." || len(version) > MaxCoordinateLen {
		return false
	}
	for _, r := range version {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789.-+", r) {
			return false
		}
	}
	return true
}

// FuzzValidateRegistryPath checks that an accepted registry path joins onto
// its base unchanged: nothing in it is cleaned away or climbs out.
func FuzzValidateRegistryPath(f *testing.F) {
	for _, p := range []string{
		"rules_go/0.50.1/MODULE.bazel", "rules_go/metadata.json", "abseil-cpp/20240722.0.bcr.1/patches/fix.patch",
		"rules_go/0.50.1/../../x", "rules_go/./MODULE.bazel", "rules_go/.git/config", "rules_go//MODULE.bazel",
		"/etc/passwd", `rules_go\..\x`, "rules_go/0.50.1/.hidden",
	} {
		f.Add(p)
	}
	f.Fuzz(func(t *testing.T, p string) {
		if ValidateRegistryPath(p) != nil {
			return
		}
		got, err := Join(fuzzBase, strings.Split(p, "/")...)
		if want := fuzzBase + sep + filepath.FromSlash(p); err != nil || got != want {
			t.Fatalf("Join of accepted path %q = %q, %v; want %q", p, got, err, want)
		}
	})
}

// FuzzJoin checks that Join never returns a path outside its base or the base
// itself, whatever the elements.
func FuzzJoin(f *testing.F) {
	for _, s := range [][2]string{
		{"rules_go", "0.50.1"}, {"..", "x"}, {"a", "../.."}, {"/etc", "passwd"}, {".", ""}, {"a/../..", "b"}, {`..\x`, "y"},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		got, err := Join(fuzzBase, a, b)
		if err == nil && !strings.HasPrefix(filepath.Clean(got), fuzzBase+sep) {
			t.Fatalf("Join(%q, %q) = %q, outside %q", a, b, got, fuzzBase)
		}
	})
}
