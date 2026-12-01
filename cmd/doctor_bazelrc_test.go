package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReadBzlmodSetting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		files map[string]string // relative to the workspace root
		want  string
	}{
		{"no .bazelrc", nil, "not set"},
		{"enabled", map[string]string{".bazelrc": "common --enable_bzlmod"}, "enabled by .bazelrc:1"},
		{"explicit false", map[string]string{".bazelrc": "build --enable_bzlmod=false"}, "disabled by .bazelrc:1"},
		{"negation", map[string]string{".bazelrc": "common --noenable_bzlmod"}, "disabled by .bazelrc:1"},
		{"boolean spelling", map[string]string{".bazelrc": "always --enable_bzlmod=No"}, "disabled by .bazelrc:1"},
		{"comment line", map[string]string{".bazelrc": "# common --noenable_bzlmod"}, "not set"},
		{"trailing comment", map[string]string{".bazelrc": "build --jobs=8 # --noenable_bzlmod"}, "not set"},
		{"quoted hash", map[string]string{".bazelrc": `build "--define=x=#1" --noenable_bzlmod`}, "disabled by .bazelrc:1"},
		{"config-scoped line", map[string]string{".bazelrc": "build:ci --noenable_bzlmod"}, "not set"},
		{"other command", map[string]string{".bazelrc": "test --noenable_bzlmod"}, "not set"},
		{"build wins over common in any order", map[string]string{".bazelrc": "build --noenable_bzlmod\ncommon --enable_bzlmod"}, "disabled by .bazelrc:1"},
		{"later line wins within a command", map[string]string{".bazelrc": "common --noenable_bzlmod\ncommon --enable_bzlmod"}, "enabled by .bazelrc:2"},
		{"continued line", map[string]string{".bazelrc": "build --jobs=8 \\\n  --noenable_bzlmod"}, "disabled by .bazelrc:1"},
		{"invalid value", map[string]string{".bazelrc": "\ncommon --enable_bzlmod=maybe"}, "error: .bazelrc:2: --enable_bzlmod=maybe is not a boolean"},
		{"import", map[string]string{".bazelrc": "import %workspace%/tools/shared.bazelrc", "tools/shared.bazelrc": "common --noenable_bzlmod"}, "disabled by tools/shared.bazelrc:1"},
		{"missing try-import", map[string]string{".bazelrc": "try-import %workspace%/user.bazelrc\ncommon --enable_bzlmod"}, "enabled by .bazelrc:2"},
		{"missing import", map[string]string{".bazelrc": "import %workspace%/missing.bazelrc"}, "error: cannot read missing.bazelrc: no such file or directory"},
		{"import cycle", map[string]string{".bazelrc": "import %workspace%/b.bazelrc", "b.bazelrc": "\nimport %workspace%/.bazelrc"}, "error: b.bazelrc:2: import cycle through .bazelrc"},
		{"--config", map[string]string{".bazelrc": "build:nobzlmod --noenable_bzlmod\nbuild --config=nobzlmod"}, "uncertain at .bazelrc:2"},
		{"version-conditional import", map[string]string{".bazelrc": "try-import-if-bazel-version >=8.0.0 %workspace%/v8.bazelrc", "v8.bazelrc": "common --noenable_bzlmod"}, "uncertain at .bazelrc:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for name, content := range tc.files {
				path := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			s, err := readBzlmodSetting(root)
			var got string
			switch {
			case err != nil:
				got = "error: " + err.Error()
			case s.uncertain != "":
				got = "uncertain at " + s.uncertain
			case !s.set:
				got = "not set"
			default:
				got = map[bool]string{true: "enabled", false: "disabled"}[s.enabled] + " by " + s.where
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func FuzzRcWords(f *testing.F) {
	for _, seed := range []string{
		"common --enable_bzlmod",
		"build:ci --noenable_bzlmod # comment",
		`build "--define=a=b c" 'x y' \# --flag`,
		"try-import %workspace%/user.bazelrc",
		`build --copt="-DNAME=\"v\""`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, line string) {
		words := rcWords(line)
		if slices.Contains(words, "") {
			t.Fatalf("rcWords(%q) returned an empty word: %q", line, words)
		}
		// Without quotes or escapes, the words are the whitespace fields before
		// the first "#".
		if !strings.ContainsAny(line, `'"\`) {
			head, _, _ := strings.Cut(line, "#")
			if want := strings.FieldsFunc(head, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\n' }); !slices.Equal(words, want) {
				t.Fatalf("rcWords(%q) = %s, want %s", line, fmt.Sprint(words), fmt.Sprint(want))
			}
		}
	})
}
