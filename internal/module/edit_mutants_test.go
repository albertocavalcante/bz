package module

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Other calls that carry name = "x" are not dependencies: editing the
// dependency x must leave them alone, and a name only they carry is not found.
func TestEdits_IgnoreCallsThatAreNotBazelDep(t *testing.T) {
	t.Parallel()
	const src = "module(name = \"x\", version = \"1\")\n" +
		"http_archive(name = \"x\", url = \"u\")\n" +
		"bazel_dep(name = \"x\", version = \"1\")\n"

	t.Run("RemoveDeps removes only the bazel_dep", func(t *testing.T) {
		t.Parallel()
		got, removed, err := RemoveDeps("MODULE.bazel", []byte(src), []string{"x"})
		require.NoError(t, err)
		assert.Equal(t, []string{"x"}, removed)
		assert.Equal(t, "module(name = \"x\", version = \"1\")\nhttp_archive(name = \"x\", url = \"u\")\n", string(got))
	})
	t.Run("setDepVersion changes only the bazel_dep", func(t *testing.T) {
		t.Parallel()
		got, changed, err := setDepVersion([]byte(src), VersionEdit{Name: "x", Version: "2"})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, "module(name = \"x\", version = \"1\")\nhttp_archive(name = \"x\", url = \"u\")\nbazel_dep(name = \"x\", version = \"2\")\n", string(got))
	})
	t.Run("a name only another call carries is not a dependency", func(t *testing.T) {
		t.Parallel()
		const only = "module(name = \"x\", version = \"1\")\nhttp_archive(name = \"y\", url = \"u\")\n"
		_, _, err := RemoveDeps("MODULE.bazel", []byte(only), []string{"y"})
		assert.ErrorIs(t, err, ErrDepNotFound)
		_, _, err = setDepVersion([]byte(only), VersionEdit{Name: "y", Version: "2"})
		assert.ErrorIs(t, err, ErrDepNotFound)
	})
}

// A version that is not a string literal cannot be edited, but it must be
// reported, not crash, and the dependency can still be removed.
func TestEdits_NonLiteralVersion(t *testing.T) {
	t.Parallel()
	const src = "bazel_dep(name = \"a\", version = VERSION)\nbazel_dep(name = \"b\", version = \"1\")\n"

	_, _, err := setDepVersion([]byte(src), VersionEdit{Name: "a", Version: "2"})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrNoVersionArgument), "got %v", err)

	got, removed, err := RemoveDeps("MODULE.bazel", []byte(src), []string{"a"})
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, removed)
	assert.Equal(t, "bazel_dep(name = \"b\", version = \"1\")\n", string(got))
}

// A name that is not a string literal is reported where it is in the input,
// instead of the edit blaming its own result.
func TestEdits_NonLiteralName(t *testing.T) {
	t.Parallel()
	const src = "bazel_dep(name = NAME, version = \"1\")\nbazel_dep(name = \"b\", version = \"1\")\n"
	const want = "d/x.MODULE.bazel:1:18: bazel_dep has a name that is not a string literal"

	_, _, err := setDepVersion([]byte(src), VersionEdit{Rel: "d/x.MODULE.bazel", Name: "b", Version: "2"})
	assert.EqualError(t, err, want)
	_, _, err = RemoveDeps("d/x.MODULE.bazel", []byte(src), []string{"b"})
	assert.EqualError(t, err, want)
}

func TestLoad_GarbageIsAnError(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, content string }{
		{"unbalanced call", "bazel_dep(name = \"a\", "},
		{"binary", "\x00\x01\x02\xff\xfe"},
		{"not starlark", "this is not a module file {{{"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "MODULE.bazel")
			require.NoError(t, os.WriteFile(path, []byte(tt.content), 0o644))
			f, err := Load(path)
			assert.Error(t, err)
			assert.Nil(t, f)
		})
	}
}

// A read-only root file fails the whole multi-file write before anything
// changes: renaming over it would bypass its permissions.
func TestWriteAll_ReadOnlyRootWritesNothing(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("file permissions do not stop this user")
	}
	dir, ws, edits := twoFileTree(t)
	before := readAll(t, dir, "MODULE.bazel", "d/x.MODULE.bazel")
	require.NoError(t, os.Chmod(filepath.Join(dir, "MODULE.bazel"), 0o444))
	// The included file goes first, so only a preflight keeps it unwritten.
	edits[0], edits[1] = edits[1], edits[0]

	err := ws.WriteAll(edits)

	require.Error(t, err)
	assert.False(t, errors.As(err, new(*PartialWriteError)), "must fail in the preflight, before any write: %v", err)
	assert.Equal(t, before, readAll(t, dir, "MODULE.bazel", "d/x.MODULE.bazel"))
	assertNoTemps(t, dir)
}

func TestRemoveDeps_TrailingCommentAtEndOfFile(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, in, want string }{
		{
			name: "no final newline",
			in:   "bazel_dep(name = \"x\", version = \"1\")\nbazel_dep(name = \"y\", version = \"2\") # why",
			want: "bazel_dep(name = \"x\", version = \"1\")",
		},
		{
			name: "final newline",
			in:   "bazel_dep(name = \"x\", version = \"1\")\nbazel_dep(name = \"y\", version = \"2\") # why\n",
			want: "bazel_dep(name = \"x\", version = \"1\")\n",
		},
		{
			name: "only dependency, no final newline",
			in:   "bazel_dep(name = \"y\", version = \"2\") # why",
			want: "",
		},
		{
			name: "crlf line endings",
			in:   "bazel_dep(name = \"x\", version = \"1\")\r\nbazel_dep(name = \"y\", version = \"2\") # why\r\n",
			want: "bazel_dep(name = \"x\", version = \"1\")\r\n",
		},
		{
			name: "crlf line endings, no final newline",
			in:   "bazel_dep(name = \"x\", version = \"1\")\r\nbazel_dep(name = \"y\", version = \"2\")",
			want: "bazel_dep(name = \"x\", version = \"1\")",
		},
		// To buildtools (build/lex.go) and Bazel's Lexer.java a line ends
		// only at \n: a \r is whitespace and a comment runs to the \n.
		{
			name: "lone carriage return after a comment at end of file",
			in:   "bazel_dep(name = \"x\", version = \"1\")\nbazel_dep(name = \"y\", version = \"2\") # why\r",
			want: "bazel_dep(name = \"x\", version = \"1\")",
		},
		{
			name: "lone carriage return after the call at end of file",
			in:   "bazel_dep(name = \"x\", version = \"1\")\nbazel_dep(name = \"y\", version = \"2\")\r",
			want: "bazel_dep(name = \"x\", version = \"1\")",
		},
		{
			name: "carriage return inside the comment",
			in:   "bazel_dep(name = \"x\", version = \"1\")\nbazel_dep(name = \"y\", version = \"2\") # a\rb\n",
			want: "bazel_dep(name = \"x\", version = \"1\")\n",
		},
		{
			name: "lone carriage return ending the kept last line",
			in:   "bazel_dep(name = \"y\", version = \"2\")\nbazel_dep(name = \"x\", version = \"1\")\r",
			want: "bazel_dep(name = \"x\", version = \"1\")\r",
		},
		{
			name: "carriage return before the call",
			in:   "bazel_dep(name = \"x\", version = \"1\")\n\rbazel_dep(name = \"y\", version = \"2\")\n",
			want: "bazel_dep(name = \"x\", version = \"1\")\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, _, err := RemoveDeps("MODULE.bazel", []byte(tt.in), []string{"y"})
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(got))
		})
	}
}

func TestAddDeps_RefusesAModuleAlreadyDeclared(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"MODULE.bazel":     "module(name = \"app\")\nbazel_dep(name = \"a\", version = \"1\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "\nbazel_dep(name = \"b\", version = \"2\")\n",
	})
	ws := openTree(t, dir)
	before := readAll(t, dir, "MODULE.bazel", "d/x.MODULE.bazel")

	for name, want := range map[string]string{
		"a": "a is already declared in MODULE.bazel:2",
		"b": "b is already declared in d/x.MODULE.bazel:2",
	} {
		err := ws.AddDeps([]DepSpec{{Name: name, Version: "3"}})
		var already *AlreadyDeclaredError
		require.ErrorAs(t, err, &already, name)
		assert.EqualError(t, err, want)
	}
	assert.Equal(t, before, readAll(t, dir, "MODULE.bazel", "d/x.MODULE.bazel"))
}
