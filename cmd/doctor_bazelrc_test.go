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
	type files = map[string]string // relative to the workspace root; "/" marks a directory
	tests := []struct {
		name  string
		files files
		want  string
	}{
		{"no .bazelrc", nil, "not set"},
		{"enabled", files{".bazelrc": "common --enable_bzlmod"}, "enabled by .bazelrc:1"},
		{"explicit false", files{".bazelrc": "build --enable_bzlmod=false"}, "disabled by .bazelrc:1"},
		{"negation", files{".bazelrc": "common --noenable_bzlmod"}, "disabled by .bazelrc:1"},
		{"legacy name", files{".bazelrc": "common --experimental_enable_bzlmod"}, "enabled by .bazelrc:1"},
		{"legacy negation", files{".bazelrc": "build --noexperimental_enable_bzlmod"}, "disabled by .bazelrc:1"},
		{"legacy value", files{".bazelrc": "always --experimental_enable_bzlmod=0"}, "disabled by .bazelrc:1"},
		{"comment line", files{".bazelrc": "# common --noenable_bzlmod"}, "not set"},
		{"trailing comment", files{".bazelrc": "build --jobs=8 # --noenable_bzlmod"}, "not set"},
		{"quoted hash", files{".bazelrc": `build "--define=x=#1" --noenable_bzlmod`}, "disabled by .bazelrc:1"},
		{"CRLF lines", files{".bazelrc": "build --jobs=8\r\nbuild --noenable_bzlmod\r\n"}, "disabled by .bazelrc:2"},
		{"config-scoped line", files{".bazelrc": "build:ci --noenable_bzlmod"}, "not set"},
		{"other command", files{".bazelrc": "test --noenable_bzlmod"}, "not set"},
		{"build wins over common in any order", files{".bazelrc": "build --noenable_bzlmod\ncommon --enable_bzlmod"}, "disabled by .bazelrc:1"},
		{"common wins over always", files{".bazelrc": "common --noenable_bzlmod\nalways --enable_bzlmod"}, "disabled by .bazelrc:1"},
		{"later line wins within a command", files{".bazelrc": "common --noenable_bzlmod\ncommon --enable_bzlmod"}, "enabled by .bazelrc:2"},
		{"continued line", files{".bazelrc": "build --jobs=8 \\\n  --noenable_bzlmod"}, "disabled by .bazelrc:1"},
		{"invalid value", files{".bazelrc": "\ncommon --enable_bzlmod=maybe"}, "error: .bazelrc:2: --enable_bzlmod=maybe is not a boolean"},
		// Bazel's boolean spellings (Converters.BooleanConverter).
		{"value true", files{".bazelrc": "common --enable_bzlmod=true"}, "enabled by .bazelrc:1"},
		{"value 1", files{".bazelrc": "common --enable_bzlmod=1"}, "enabled by .bazelrc:1"},
		{"value yes", files{".bazelrc": "common --enable_bzlmod=yes"}, "enabled by .bazelrc:1"},
		{"value t", files{".bazelrc": "common --enable_bzlmod=t"}, "enabled by .bazelrc:1"},
		{"value y", files{".bazelrc": "common --enable_bzlmod=y"}, "enabled by .bazelrc:1"},
		{"value TRUE", files{".bazelrc": "common --enable_bzlmod=TRUE"}, "enabled by .bazelrc:1"},
		{"value false", files{".bazelrc": "common --enable_bzlmod=false"}, "disabled by .bazelrc:1"},
		{"value 0", files{".bazelrc": "common --enable_bzlmod=0"}, "disabled by .bazelrc:1"},
		{"value no", files{".bazelrc": "common --enable_bzlmod=no"}, "disabled by .bazelrc:1"},
		{"value f", files{".bazelrc": "common --enable_bzlmod=f"}, "disabled by .bazelrc:1"},
		{"value n", files{".bazelrc": "common --enable_bzlmod=n"}, "disabled by .bazelrc:1"},
		{"value No", files{".bazelrc": "common --enable_bzlmod=No"}, "disabled by .bazelrc:1"},

		{"--config after the decision", files{".bazelrc": "common --enable_bzlmod\nbuild --config=ci"}, "uncertain: .bazelrc:2 uses --config=ci, which bz does not expand"},
		{"--config before the decision", files{".bazelrc": "build --config=ci\nbuild --enable_bzlmod"}, "enabled by .bazelrc:2"},
		{"--config in two words", files{".bazelrc": "build:ci --noenable_bzlmod\nbuild --config ci"}, "uncertain: .bazelrc:2 uses --config=ci, which bz does not expand"},
		{"--config without a setting", files{".bazelrc": "build --config=ci"}, "uncertain: .bazelrc:1 uses --config=ci, which bz does not expand"},
		{"--config on a config-scoped line", files{".bazelrc": "build:ci --config=other\ncommon --enable_bzlmod"}, "enabled by .bazelrc:2"},
		{"platform flag after the decision", files{".bazelrc": "common --enable_bzlmod\nbuild --enable_platform_specific_config"}, "uncertain: .bazelrc:2 sets --enable_platform_specific_config, which bz does not expand"},
		{"platform flag turned off", files{".bazelrc": "common --enable_bzlmod\nbuild --noenable_platform_specific_config"}, "enabled by .bazelrc:1"},

		{"import", files{".bazelrc": "import %workspace%/tools/shared.bazelrc", "tools/shared.bazelrc": "common --noenable_bzlmod"}, "disabled by tools/shared.bazelrc:1"},
		{"missing try-import", files{".bazelrc": "try-import %workspace%/user.bazelrc\ncommon --enable_bzlmod"}, "enabled by .bazelrc:2"},
		{"unreadable try-import", files{".bazelrc": "try-import %workspace%/dir\ncommon --enable_bzlmod", "dir/": ""}, "enabled by .bazelrc:2"},
		{"missing import", files{".bazelrc": "\nimport %workspace%/missing.bazelrc"}, "error: .bazelrc:2: cannot read missing.bazelrc: no such file or directory"},
		{"import of a directory", files{".bazelrc": "import %workspace%/dir", "dir/": ""}, "error: .bazelrc:1: cannot read dir: not a regular file"},
		{"oversized import", files{".bazelrc": "import %workspace%/big.bazelrc", "big.bazelrc": strings.Repeat("#", maxRcBytes+1)}, "error: .bazelrc:1: cannot read big.bazelrc: larger than 1048576 bytes"},
		{"workspace prefix needs a slash", files{".bazelrc": "try-import %workspace%x.bazelrc", "x.bazelrc": "common --noenable_bzlmod"}, "not set"},
		{"invalid import declaration", files{".bazelrc": "import a b"}, "error: .bazelrc:1: invalid import declaration"},
		{"too many options", files{".bazelrc": strings.Repeat("import %workspace%/i1.bazelrc\n", 6), "i1.bazelrc": strings.Repeat("import %workspace%/leaf.bazelrc\n", 20),
			"leaf.bazelrc": "common" + strings.Repeat(" --jobs=1", 1000)}, "error: leaf.bazelrc:1: the rc files hold more than 100000 options"},
		{"too many imports", doublingImports(18), "error: f2.bazelrc:2: the rc files import more than 10000 files"},
		{"import cycle", files{".bazelrc": "import %workspace%/b.bazelrc", "b.bazelrc": "\nimport %workspace%/.bazelrc"}, "error: b.bazelrc:2: import cycle through .bazelrc"},
		{"version-conditional import", files{".bazelrc": "try-import-if-bazel-version >=8.0.0 %workspace%/v8.bazelrc", "v8.bazelrc": "common --noenable_bzlmod"}, "uncertain: .bazelrc:1 imports a file only for some Bazel versions, which bz does not evaluate"},
		{"version-conditional import of a missing file", files{".bazelrc": "try-import-if-bazel-version >=8.0.0 %workspace%/v8.bazelrc\ncommon --enable_bzlmod"}, "enabled by .bazelrc:2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for name, content := range tc.files {
				path := filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(name, "/")))
				if strings.HasSuffix(name, "/") {
					if err := os.MkdirAll(path, 0o755); err != nil {
						t.Fatal(err)
					}
					continue
				}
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
				got = "uncertain: " + s.uncertain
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

// doublingImports returns rc files where each imports the next twice, so
// following them all means 2^n imports.
func doublingImports(n int) map[string]string {
	files := map[string]string{"f0.bazelrc": "common --enable_bzlmod", ".bazelrc": fmt.Sprintf("import %%workspace%%/f%d.bazelrc", n)}
	for k := 1; k <= n; k++ {
		files[fmt.Sprintf("f%d.bazelrc", k)] = strings.Repeat(fmt.Sprintf("import %%workspace%%/f%d.bazelrc\n", k-1), 2)
	}
	return files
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
