package module

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const includeA = "include(\"//deps:a.MODULE.bazel\")\n"

// Every diagnostic names its file relative to the workspace root, the root
// file as MODULE.bazel, and lists the include() calls that led to an included
// file, innermost first.
func TestLoad_DiagnosticsNameFilesAndIncludeChains(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string]string
		want  string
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
			want: "deps/a.MODULE.bazel:2:6 (included at MODULE.bazel:2:1): syntax error near =",
		},
		{
			name: "syntax error two includes deep",
			files: map[string]string{
				"MODULE.bazel":        includeA,
				"deps/a.MODULE.bazel": "include(\"//deps:b.MODULE.bazel\")\n",
				"deps/b.MODULE.bazel": "\nx = = 1\n",
			},
			want: "deps/b.MODULE.bazel:2:6 (included at deps/a.MODULE.bazel:1:1, included at MODULE.bazel:1:1): syntax error near =",
		},
		{
			name:  "missing included file",
			files: map[string]string{"MODULE.bazel": includeA},
			want: "MODULE.bazel:1:1: included file not found: \"//deps:a.MODULE.bazel\" (deps/a.MODULE.bazel): statat deps/a.MODULE.bazel: no such file or directory\n" +
				"  help: labels are relative to the workspace root, for example //deps:extra.MODULE.bazel",
		},
		{
			name: "missing file included from an included file",
			files: map[string]string{
				"MODULE.bazel":        includeA,
				"deps/a.MODULE.bazel": "include(\"//deps:q.MODULE.bazel\")\n",
			},
			want: "deps/a.MODULE.bazel:1:1 (included at MODULE.bazel:1:1): included file not found: \"//deps:q.MODULE.bazel\" (deps/q.MODULE.bazel): statat deps/q.MODULE.bazel: no such file or directory\n" +
				"  help: labels are relative to the workspace root, for example //deps:extra.MODULE.bazel",
		},
		{
			name: "forbidden statement in an included file",
			files: map[string]string{
				"MODULE.bazel":        includeA,
				"deps/a.MODULE.bazel": "module(name = \"x\")\n",
			},
			want: "deps/a.MODULE.bazel:1:1 (included at MODULE.bazel:1:1): statement not allowed in an included file: \"//deps:a.MODULE.bazel\" (deps/a.MODULE.bazel): " +
				"module() must precede every other call, include() included, so it cannot appear in an included file",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(writeTree(t, tt.files), "MODULE.bazel")

			_, err := Load(path)
			require.EqualError(t, err, tt.want)

			ws, _, err := OpenWorkspaceForUpdate(context.Background(), path)
			if ws != nil {
				_ = ws.Close()
			}
			require.EqualError(t, err, tt.want)
		})
	}
}
