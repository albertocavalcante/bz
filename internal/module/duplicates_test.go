package module

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const dupHelp = "\n  note: Bazel rejects a repo name used by two bazel_dep() calls\n  help: "

func TestLoad_RejectsRepoNameUsedTwice(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "twice in the root file",
			files: map[string]string{"MODULE.bazel": "bazel_dep(name = \"a\", version = \"1\")\n" +
				"bazel_dep(name = \"a\", version = \"2\", dev_dependency = True)\n"},
			want: "MODULE.bazel:2:1: the repo name \"a\" is already used by the bazel_dep at MODULE.bazel:1:1" +
				dupHelp + "remove one declaration, or give one of them a different repo_name",
		},
		{
			name: "root and included file",
			files: map[string]string{
				"MODULE.bazel":     "bazel_dep(name = \"a\", version = \"1\")\ninclude(\"//d:x.MODULE.bazel\")\n",
				"d/x.MODULE.bazel": "bazel_dep(name = \"a\", version = \"1\")\n",
			},
			want: "d/x.MODULE.bazel:1:1 (included at MODULE.bazel:2:1): the repo name \"a\" is already used by the bazel_dep at MODULE.bazel:1:1" +
				dupHelp + "remove one declaration, or give one of them a different repo_name",
		},
		{
			name: "file included twice",
			files: map[string]string{
				"MODULE.bazel":     "include(\"//d:x.MODULE.bazel\")\ninclude(\"//d:x.MODULE.bazel\")\n",
				"d/x.MODULE.bazel": "bazel_dep(name = \"a\", version = \"1\")\n",
			},
			want: "d/x.MODULE.bazel:1:1 (included at MODULE.bazel:2:1): the repo name \"a\" is already used by the bazel_dep at d/x.MODULE.bazel:1:1 (included at MODULE.bazel:1:1)" +
				dupHelp + "include the file only once",
		},
		{
			name: "nested include reached from two files",
			files: map[string]string{
				"MODULE.bazel":     "include(\"//d:x.MODULE.bazel\")\ninclude(\"//d:y.MODULE.bazel\")\n",
				"d/x.MODULE.bazel": "include(\"//d:z.MODULE.bazel\")\n",
				"d/y.MODULE.bazel": "include(\"//d:z.MODULE.bazel\")\n",
				"d/z.MODULE.bazel": "bazel_dep(name = \"a\", version = \"1\")\n",
			},
			want: "d/z.MODULE.bazel:1:1 (included at d/y.MODULE.bazel:1:1, included at MODULE.bazel:2:1): the repo name \"a\" is already used by the bazel_dep at d/z.MODULE.bazel:1:1 (included at d/x.MODULE.bazel:1:1, included at MODULE.bazel:1:1)" +
				dupHelp + "include the file only once",
		},
		{
			name: "explicit repo_name collides with another module's name",
			files: map[string]string{"MODULE.bazel": "bazel_dep(name = \"a\", version = \"1\")\n" +
				"bazel_dep(name = \"b\", version = \"1\", repo_name = \"a\")\n"},
			want: "MODULE.bazel:2:1: the repo name \"a\" is already used by the bazel_dep at MODULE.bazel:1:1" +
				dupHelp + "remove one declaration, or give one of them a different repo_name",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, tt.files)
			path := filepath.Join(dir, "MODULE.bazel")

			_, err := Load(path)
			require.EqualError(t, err, tt.want)

			ws, _, err := OpenWorkspaceForUpdate(context.Background(), path)
			if ws != nil {
				_ = ws.Close()
			}
			require.EqualError(t, err, tt.want)

			_, err = OpenWorkspace(path)
			require.EqualError(t, err, tt.want)
		})
	}
}

func TestLoad_AcceptsSameModuleUnderDifferentRepoNames(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"MODULE.bazel": "bazel_dep(name = \"a\", version = \"1\")\n" +
			"bazel_dep(name = \"a\", version = \"1\", repo_name = \"a2\")\n" +
			"bazel_dep(name = \"b\", version = \"1\", repo_name = None)\n" +
			"bazel_dep(name = \"b\", version = \"1\", repo_name = None)\n",
	})

	f, err := Load(filepath.Join(dir, "MODULE.bazel"))
	require.NoError(t, err)
	assert.Len(t, f.Deps, 4)
}

func TestLoad_AcceptsComputedRepoName(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"MODULE.bazel": "REPO = \"a2\"\nbazel_dep(name = \"a\", version = \"1\")\nbazel_dep(name = \"a\", version = \"1\", repo_name = REPO)\n",
	})

	f, err := Load(filepath.Join(dir, "MODULE.bazel"))
	require.NoError(t, err)
	assert.Len(t, f.Deps, 2)
}

func TestLoad_NodepFileIncludedTwiceIsAccepted(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"MODULE.bazel":     "include(\"//d:x.MODULE.bazel\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1\", repo_name = None)\n",
	})

	f, err := Load(filepath.Join(dir, "MODULE.bazel"))
	require.NoError(t, err)
	assert.Len(t, f.UniqueDeps(), 1)
}

func TestAddDeps_RefusesRepoNameUsedByAnotherModule(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"MODULE.bazel":     "bazel_dep(name = \"b\", version = \"1\", repo_name = \"a\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"c\", version = \"1\", repo_name = \"z\")\n",
	})
	ws, err := OpenWorkspace(filepath.Join(dir, "MODULE.bazel"))
	require.NoError(t, err)
	defer ws.Close()

	err = ws.AddDeps([]DepSpec{{Name: "a", Version: "1.0"}})
	require.EqualError(t, err, "cannot add a: the repo name \"a\" is already used by the bazel_dep at MODULE.bazel:1:1\n"+
		"  note: Bazel rejects a repo name used by two bazel_dep() calls\n"+
		"  help: edit MODULE.bazel to give the existing dependency another repo_name, then add a again")

	err = ws.AddDeps([]DepSpec{{Name: "z", Version: "1.0"}})
	require.EqualError(t, err, "cannot add z: the repo name \"z\" is already used by the bazel_dep at d/x.MODULE.bazel:1:1 (included at MODULE.bazel:2:1)\n"+
		"  note: Bazel rejects a repo name used by two bazel_dep() calls\n"+
		"  help: edit d/x.MODULE.bazel to give the existing dependency another repo_name, then add z again")

	require.NoError(t, ws.AddDeps([]DepSpec{{Name: "fresh", Version: "1.0"}}))
}

func TestLoad_ComputedRepoNameMatchedByPositionNotLine(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"MODULE.bazel": "R = \"x\"\n" +
			"bazel_dep(name = \"a\", version = \"1\"); bazel_dep(name = \"a\", version = \"1\", repo_name = R)\n" +
			"bazel_dep(name = \"a\", version = \"1\")\n",
	})

	_, err := Load(filepath.Join(dir, "MODULE.bazel"))

	require.EqualError(t, err, "MODULE.bazel:3:1: the repo name \"a\" is already used by the bazel_dep at MODULE.bazel:2:1"+
		dupHelp+"remove one declaration, or give one of them a different repo_name")
}

func TestLoadContent_DoesNotCheckRepoNames(t *testing.T) {
	t.Parallel()
	f, err := LoadContent("registry/MODULE.bazel", []byte("bazel_dep(name = \"a\", version = \"1\")\nbazel_dep(name = \"a\", version = \"1\")\n"))
	require.NoError(t, err)
	assert.Len(t, f.Deps, 2)
}

// A version from a variable is passed, though go-bzlmod-ast leaves it empty;
// an empty literal is the same as none.
func TestComputedVersion(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"MODULE.bazel": "V = \"1\"\n" +
			"bazel_dep(name = \"literal\", version = \"1\")\n" +
			"bazel_dep(name = \"absent\")\n" +
			"bazel_dep(name = \"empty\", version = \"\")\n" +
			"bazel_dep(name = \"computed\", version = V)\n" +
			"include(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "W = \"2\"\nbazel_dep(name = \"included\", version = W)\n",
	})
	f, err := Load(filepath.Join(dir, "MODULE.bazel"))
	require.NoError(t, err)

	got := map[string]bool{}
	for _, dep := range f.Deps {
		got[dep.Name.String()] = f.ComputedVersion(dep)
	}
	assert.Equal(t, map[string]bool{"literal": false, "absent": false, "empty": false, "computed": true, "included": true}, got)
}

func TestComputedOverrideVersion(t *testing.T) {
	t.Parallel()
	dir := writeTree(t, map[string]string{
		"MODULE.bazel": "V = \"1\"\n" +
			"single_version_override(module_name = \"literal\", version = \"1\")\n" +
			"single_version_override(module_name = \"registry_only\", registry = \"https://example.com\")\n" +
			"single_version_override(module_name = \"computed\", version = V)\n" +
			"include(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "W = \"2\"\nsingle_version_override(module_name = \"included\", version = W)\n",
	})
	f, err := Load(filepath.Join(dir, "MODULE.bazel"))
	require.NoError(t, err)

	got := map[string]bool{}
	for _, name := range []string{"literal", "registry_only", "computed", "included", "absent"} {
		got[name] = f.ComputedOverrideVersion(name)
	}
	assert.Equal(t, map[string]bool{"literal": false, "registry_only": false, "computed": true, "included": true, "absent": false}, got)
}
