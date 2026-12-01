package module

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	ast "github.com/albertocavalcante/go-bzlmod-ast"
	"github.com/stretchr/testify/require"
)

const (
	includeA = "include(\"//deps:a.MODULE.bazel\")\n"
	notFound = "\n  help: labels are relative to the workspace root, for example //deps:extra.MODULE.bazel"
	moduleX  = "module() must precede every other call, include() included, so it cannot appear in an included file"
)

// deepChain writes files d1 .. dn, each including the next.
func deepChain(n int) map[string]string {
	files := map[string]string{"MODULE.bazel": "include(\"//deps:d1.MODULE.bazel\")\n"}
	for i := 1; i <= n; i++ {
		body := "\n"
		if i < n {
			body = fmt.Sprintf("include(\"//deps:d%d.MODULE.bazel\")\n", i+1)
		}
		files[fmt.Sprintf("deps/d%d.MODULE.bazel", i)] = body
	}
	return files
}

// Every diagnostic names its file relative to the workspace root, the root
// file as MODULE.bazel, and lists the include() calls that led to an included
// file, innermost first. Paths are shown through bzconfig.DisplayPath, and the
// include error kind stays visible to errors.Is.
func TestLoad_DiagnosticsNameFilesAndIncludeChains(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string]string
		want  string
		is    error // errors.Is must match it; nil for a plain syntax error
		asInc bool  // errors.As must find an *ast.IncludeError
	}{
		{
			name:  "syntax error in the root file",
			files: map[string]string{"MODULE.bazel": "module(name = \"m\")\nx = = 1\n"},
			want:  "MODULE.bazel:2:6: syntax error near =",
		},
		{
			name: "syntax error in an included file is reported there",
			files: map[string]string{
				"MODULE.bazel":        "module(name = \"m\")\n" + includeA,
				"deps/a.MODULE.bazel": "bazel_dep(name = \"a\", version = \"1\")\nx = = 1\n",
			},
			want:  "deps/a.MODULE.bazel:2:6 (included at MODULE.bazel:2:1): syntax error near =",
			is:    ast.ErrIncludeUnreadable,
			asInc: true,
		},
		{
			name: "syntax error two includes deep",
			files: map[string]string{
				"MODULE.bazel":        includeA,
				"deps/a.MODULE.bazel": "include(\"//deps:b.MODULE.bazel\")\n",
				"deps/b.MODULE.bazel": "\nx = = 1\n",
			},
			want:  "deps/b.MODULE.bazel:2:6 (included at deps/a.MODULE.bazel:1:1, included at MODULE.bazel:1:1): syntax error near =",
			is:    ast.ErrIncludeUnreadable,
			asInc: true,
		},
		{
			name:  "missing included file",
			files: map[string]string{"MODULE.bazel": includeA},
			want:  "MODULE.bazel:1:1: included file not found: \"//deps:a.MODULE.bazel\" (deps/a.MODULE.bazel)" + notFound,
			is:    ast.ErrIncludeNotFound,
			asInc: true,
		},
		{
			name: "missing file included from an included file",
			files: map[string]string{
				"MODULE.bazel":        includeA,
				"deps/a.MODULE.bazel": "include(\"//deps:q.MODULE.bazel\")\n",
			},
			want:  "deps/a.MODULE.bazel:1:1 (included at MODULE.bazel:1:1): included file not found: \"//deps:q.MODULE.bazel\" (deps/q.MODULE.bazel)" + notFound,
			is:    ast.ErrIncludeNotFound,
			asInc: true,
		},
		{
			name: "forbidden statement in an included file",
			files: map[string]string{
				"MODULE.bazel":        includeA,
				"deps/a.MODULE.bazel": "module(name = \"x\")\n",
			},
			want:  "deps/a.MODULE.bazel:1:1 (included at MODULE.bazel:1:1): statement not allowed in an included file: \"//deps:a.MODULE.bazel\" (deps/a.MODULE.bazel): " + moduleX,
			is:    ast.ErrIncludeForbiddenStatement,
			asInc: true,
		},
		{
			name: "include cycle",
			files: map[string]string{
				"MODULE.bazel":        includeA,
				"deps/a.MODULE.bazel": "include(\"//deps:b.MODULE.bazel\")\n",
				"deps/b.MODULE.bazel": includeA,
			},
			want: "deps/b.MODULE.bazel:1:1 (included at deps/a.MODULE.bazel:1:1, included at MODULE.bazel:1:1): include() cycle: \"//deps:a.MODULE.bazel\" (deps/a.MODULE.bazel): " +
				"//deps:a.MODULE.bazel -> //deps:b.MODULE.bazel -> //deps:a.MODULE.bazel",
			is:    ast.ErrIncludeCycle,
			asInc: true,
		},
		{
			name: "bad include label",
			files: map[string]string{
				"MODULE.bazel":        includeA,
				"deps/a.MODULE.bazel": "include(\"//deps:nope/../x.MODULE.bazel\")\n",
			},
			want:  "deps/a.MODULE.bazel:1:1 (included at MODULE.bazel:1:1): invalid include label: \"//deps:nope/../x.MODULE.bazel\": invalid target name \"nope/../x.MODULE.bazel\"",
			is:    ast.ErrInvalidIncludeLabel,
			asInc: true,
		},
		{
			name:  "include chain deeper than the limit",
			files: deepChain(17),
			want: "deps/d16.MODULE.bazel:1:1 (included at deps/d15.MODULE.bazel:1:1, included at deps/d14.MODULE.bazel:1:1, included at deps/d13.MODULE.bazel:1:1, included at deps/d12.MODULE.bazel:1:1, " +
				"included at deps/d11.MODULE.bazel:1:1, included at deps/d10.MODULE.bazel:1:1, included at deps/d9.MODULE.bazel:1:1, included at deps/d8.MODULE.bazel:1:1, included at deps/d7.MODULE.bazel:1:1, " +
				"included at deps/d6.MODULE.bazel:1:1, included at deps/d5.MODULE.bazel:1:1, included at deps/d4.MODULE.bazel:1:1, included at deps/d3.MODULE.bazel:1:1, included at deps/d2.MODULE.bazel:1:1, " +
				"included at deps/d1.MODULE.bazel:1:1, included at MODULE.bazel:1:1): include limit exceeded: \"//deps:d17.MODULE.bazel\" (deps/d17.MODULE.bazel): MaxDepth (16) reached\n" + limitNote,
			is:    ast.ErrIncludeLimit,
			asInc: true,
		},
		{
			name: "included file larger than the limit",
			files: map[string]string{
				"MODULE.bazel":        includeA,
				"deps/a.MODULE.bazel": strings.Repeat("# padding\n", 27*1024),
			},
			want:  "MODULE.bazel:1:1: include limit exceeded: \"//deps:a.MODULE.bazel\" (deps/a.MODULE.bazel): MaxFileBytes (262144) exceeded\n" + limitNote,
			is:    ast.ErrIncludeLimit,
			asInc: true,
		},
		{
			name: "bidirectional character in an included file name",
			files: map[string]string{
				"MODULE.bazel":               "include(\"//deps:a\u202eb.MODULE.bazel\")\n",
				"deps/a\u202eb.MODULE.bazel": "x = = 1\n",
			},
			want:  `"deps/a\u202eb.MODULE.bazel":1:6 (included at MODULE.bazel:1:1): syntax error near =`,
			is:    ast.ErrIncludeUnreadable,
			asInc: true,
		},
		{
			name:  "bidirectional character in a missing file name",
			files: map[string]string{"MODULE.bazel": "include(\"//deps:a\u202eb.MODULE.bazel\")\n"},
			want:  `MODULE.bazel:1:1: included file not found: "//deps:a\u202eb.MODULE.bazel" ("deps/a\u202eb.MODULE.bazel")` + notFound,
			is:    ast.ErrIncludeNotFound,
			asInc: true,
		},
		{
			name: "bidirectional character in a forbidden statement's file",
			files: map[string]string{
				"MODULE.bazel":               "include(\"//deps:a\u202eb.MODULE.bazel\")\n",
				"deps/a\u202eb.MODULE.bazel": "module(name = \"x\")\n",
			},
			want:  `"deps/a\u202eb.MODULE.bazel":1:1 (included at MODULE.bazel:1:1): statement not allowed in an included file: "//deps:a\u202eb.MODULE.bazel" ("deps/a\u202eb.MODULE.bazel"): ` + moduleX,
			is:    ast.ErrIncludeForbiddenStatement,
			asInc: true,
		},
		{
			name: "bidirectional character in a cycle",
			files: map[string]string{
				"MODULE.bazel":               "include(\"//deps:a\u202eb.MODULE.bazel\")\n",
				"deps/a\u202eb.MODULE.bazel": "include(\"//deps:c.MODULE.bazel\")\n",
				"deps/c.MODULE.bazel":        "include(\"//deps:a\u202eb.MODULE.bazel\")\n",
			},
			want: `deps/c.MODULE.bazel:1:1 (included at "deps/a\u202eb.MODULE.bazel":1:1, included at MODULE.bazel:1:1): include() cycle: "//deps:a\u202eb.MODULE.bazel" ("deps/a\u202eb.MODULE.bazel"): ` +
				`//deps:a\u202eb.MODULE.bazel -> //deps:c.MODULE.bazel -> //deps:a\u202eb.MODULE.bazel`,
			is:    ast.ErrIncludeCycle,
			asInc: true,
		},
		{
			name: "bidirectional character in a duplicate repo name's file",
			files: map[string]string{
				"MODULE.bazel":               "include(\"//deps:a\u202eb.MODULE.bazel\")\n",
				"deps/a\u202eb.MODULE.bazel": "bazel_dep(name = \"z\", version = \"1\")\nbazel_dep(name = \"z\", version = \"2\")\n",
			},
			want: `"deps/a\u202eb.MODULE.bazel":2:1 (included at MODULE.bazel:1:1): the repo name "z" is already used by the bazel_dep at "deps/a\u202eb.MODULE.bazel":1:1 (included at MODULE.bazel:1:1)` +
				dupHelp + "remove one declaration, or give one of them a different repo_name",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(writeTree(t, tt.files), "MODULE.bazel")

			check := func(err error) {
				t.Helper()
				require.EqualError(t, err, tt.want)
				if tt.is != nil {
					require.ErrorIs(t, err, tt.is)
				}
				var ie *ast.IncludeError
				require.Equal(t, tt.asInc, errors.As(err, &ie))
			}

			_, err := Load(path)
			check(err)

			ws, _, err := OpenWorkspaceForUpdate(context.Background(), path)
			if ws != nil {
				_ = ws.Close()
			}
			check(err)
		})
	}
}

// A root file that is not called MODULE.bazel is shown by its own name, in
// positions and in include chains.
func TestLoad_DiagnosticsShowTheRootFileName(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"root.bazel":          includeA,
		"deps/a.MODULE.bazel": "x = = 1\n",
	})
	_, err := Load(filepath.Join(dir, "root.bazel"))
	require.EqualError(t, err, "deps/a.MODULE.bazel:1:6 (included at root.bazel:1:1): syntax error near =")
}

const limitNote = "  note: bz follows at most 256 include() calls, 16 levels deep, 256 KiB per file and 4 MiB in total\n" +
	"  help: merge small included files or drop include() calls that are not needed"
