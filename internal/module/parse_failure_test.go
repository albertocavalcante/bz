package module

import (
	"path/filepath"
	"testing"
)

func TestLoadContent_SyntaxErrorDiagnostics(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			"open call at end of file", "module(name = \"m\"\n",
			"MODULE.bazel:3:1: syntax error\n  help: a bracket or string is still open at the end of the file, or a ',' is missing: check the last statement",
		},
		{
			"missing comma before a word", "bazel_dep(name = \"a\" version = \"1\")\n",
			"MODULE.bazel:1:29: syntax error near version\n  help: a ',' (inside a call) or a line break may be missing before version",
		},
		{
			"two statements on one line", "bazel_dep(name = \"a\", version = \"1\") bazel_dep(name = \"b\")\n",
			"MODULE.bazel:1:47: syntax error near bazel_dep\n  help: a ',' (inside a call) or a line break may be missing before bazel_dep",
		},
		{
			"unterminated string", "bazel_dep(name = \"a\n",
			"MODULE.bazel:1:20: unexpected newline in string\n  help: close the string with the same quote on the same line",
		},
		{
			"stray indentation", "module(name = \"m\")\n  bazel_dep(name = \"a\")\n",
			"MODULE.bazel:2:3: syntax error near indent\n  help: start each statement in the first column; indentation is only allowed inside brackets",
		},
		{"stray closing bracket", "module(name = \"m\"))\n", "MODULE.bazel:1:20: syntax error near )"},
		{"doubled equals", "x = = 3\n", "MODULE.bazel:1:6: syntax error near ="},
		{"unexpected character", "bazel_dep(name = \"a\", version = \"1\") $\n", "MODULE.bazel:1:38: unexpected input character '$'"},
		{"keyword is not blamed on a comma", "if x:\npass\n", "MODULE.bazel:2:5: syntax error near pass"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := LoadContent("MODULE.bazel", []byte(tt.src))
			if err == nil || err.Error() != tt.want {
				t.Fatalf("LoadContent(%q) error = %v, want %q", tt.src, err, tt.want)
			}
		})
	}
}

func TestLoad_SyntaxHelpInIncludedFile(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"MODULE.bazel":     "module(name = \"app\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"a\" version = \"1\")\n",
	})

	_, err := Load(filepath.Join(dir, "MODULE.bazel"))

	want := "d/x.MODULE.bazel:1:29 (included at MODULE.bazel:2:1): syntax error near version\n" +
		"  help: a ',' (inside a call) or a line break may be missing before version"
	if err == nil || err.Error() != want {
		t.Fatalf("Load() error = %v, want %q", err, want)
	}
}
