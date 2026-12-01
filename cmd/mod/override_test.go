package mod

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/testutil"
)

const overrideRoot = `module(name = "m")
bazel_dep(name = "pinned", version = "1.0.0")
bazel_dep(name = "gitdep", version = "1.0.0")
bazel_dep(name = "localdep", version = "1.0.0")
bazel_dep(name = "patched", version = "1.0.0")
bazel_dep(name = "included", version = "1.0.0")
bazel_dep(name = "plain", version = "1.0.0")
single_version_override(module_name = "pinned", version = "1.0.0")
git_override(module_name = "gitdep", remote = "https://example.com/g.git", commit = "0123456789abcdef")
local_path_override(module_name = "localdep", path = "../localdep")
single_version_override(module_name = "patched", patches = ["//p:x.patch"], patch_strip = 1)
include("//d:x.MODULE.bazel")
`

func setupOverrideWorkspace(t *testing.T) string {
	t.Helper()
	mods := map[string]testutil.TestModule{}
	for _, n := range []string{"pinned", "gitdep", "localdep", "patched", "included", "plain"} {
		mods[n] = testutil.TestModule{Versions: []string{"1.0.0", "2.0.0"}}
	}
	useRegistry(t, mods)
	return includeWorkspace(t, map[string]string{
		"MODULE.bazel":     overrideRoot,
		"d/x.MODULE.bazel": "archive_override(module_name = \"included\", urls = [\"https://example.com/i.tar.gz\"], integrity = \"sha256-AAAA\")\n",
	})
}

func TestOutdated_OverriddenModulesAreNotComparedWithRegistry(t *testing.T) {
	setupOverrideWorkspace(t)
	outdatedJSON = true
	t.Cleanup(func() { outdatedJSON = false })
	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	t.Cleanup(func() { outdatedCmd.SetOut(os.Stdout) })

	require.NoError(t, outdatedCmd.RunE(outdatedCmd, nil))

	var got struct {
		Outdated int `json:"outdated"`
		Deps     []struct {
			Name     string `json:"name"`
			Latest   string `json:"latest"`
			Override string `json:"override"`
		} `json:"dependencies"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	assert.Equal(t, 2, got.Outdated, "only patched and plain have a registry upgrade")
	overrides := map[string]string{}
	for _, d := range got.Deps {
		overrides[d.Name] = d.Override
		if d.Override != "" {
			assert.Equal(t, "1.0.0", d.Latest, d.Name)
		}
	}
	assert.Equal(t, map[string]string{
		"pinned": "single_version", "gitdep": "git", "localdep": "local_path",
		"patched": "", "included": "archive", "plain": "",
	}, overrides)

	buf.Reset()
	outdatedJSON = false
	require.NoError(t, outdatedCmd.RunE(outdatedCmd, nil))
	text := buf.String()
	assert.Contains(t, text, "overridden (single_version)")
	assert.Contains(t, text, "overridden (git)")
	assert.Contains(t, text, "overridden (local_path)")
	assert.Contains(t, text, "overridden (archive)")
	assert.Equal(t, 4, bytes.Count(buf.Bytes(), []byte("overridden (")))
}

func TestUpdate_SkipsOverriddenModulesUnlessNamed(t *testing.T) {
	dir := setupOverrideWorkspace(t)
	var out bytes.Buffer
	updateCmd.SetOut(&out)
	t.Cleanup(func() { updateCmd.SetOut(os.Stdout) })

	require.NoError(t, updateCmd.RunE(updateCmd, nil))

	root := readRel(t, dir, "MODULE.bazel")
	assert.Contains(t, root, `bazel_dep(name = "pinned", version = "1.0.0")`)
	assert.Contains(t, root, `bazel_dep(name = "gitdep", version = "1.0.0")`)
	assert.Contains(t, root, `bazel_dep(name = "localdep", version = "1.0.0")`)
	assert.Contains(t, root, `bazel_dep(name = "included", version = "1.0.0")`)
	assert.Contains(t, root, `bazel_dep(name = "patched", version = "2.0.0")`)
	assert.Contains(t, root, `bazel_dep(name = "plain", version = "2.0.0")`)
	assert.Contains(t, out.String(), "Skipping pinned: overridden (single_version)")
	assert.Contains(t, out.String(), "Skipping included: overridden (archive), declared in d/x.MODULE.bazel")
}

func TestUpdate_NamedOverriddenModuleIsRefusedWithExplanation(t *testing.T) {
	dir := setupOverrideWorkspace(t)
	before := readRel(t, dir, "MODULE.bazel")

	err := updateCmd.RunE(updateCmd, []string{"plain", "pinned"})
	require.EqualError(t, err, "cannot update pinned: it is pinned to 1.0.0 by single_version_override\n"+
		"note: Bazel ignores the bazel_dep version for an overridden module, so a bump would have no effect\n"+
		"help: edit or remove the override, then run 'bz mod update pinned' again")
	assert.Equal(t, before, readRel(t, dir, "MODULE.bazel"), "nothing is written when a named module is refused")

	err = updateCmd.RunE(updateCmd, []string{"included"})
	require.EqualError(t, err, "cannot update included: it is taken from archive_override (https://example.com/i.tar.gz), not from the registry\n"+
		"note: the override is declared in d/x.MODULE.bazel\n"+
		"note: Bazel ignores the bazel_dep version for an overridden module, so a bump would have no effect\n"+
		"help: edit or remove the override, then run 'bz mod update included' again")
}
