package mod

import (
	"bytes"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/testutil"
)

// A workspace whose only dependency is under multiple_version_override: the
// registry has 3.0.0, but Bazel only selects among the allowed versions.
const mvoRoot = `module(name = "m")
bazel_dep(name = "b", version = "1.0.0")
multiple_version_override(module_name = "b", versions = ["1.0.0", "2.0.0"])
`

func TestMultipleVersionOverride(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"b": {Versions: []string{"1.0.0", "2.0.0", "3.0.0"}}})
	dir := includeWorkspace(t, map[string]string{"MODULE.bazel": mvoRoot})

	var buf bytes.Buffer
	outdatedCmd.SetOut(&buf)
	updateCmd.SetOut(&buf)
	t.Cleanup(func() { outdatedCmd.SetOut(os.Stdout); updateCmd.SetOut(os.Stdout) })

	t.Run("outdated never reports the all-clear", func(t *testing.T) {
		buf.Reset()
		require.NoError(t, outdatedCmd.RunE(outdatedCmd, nil))
		assert.Equal(t, "Module  Current  Latest  Update\n"+
			"------  -------  ------  ------\n"+
			"b       1.0.0    -       overridden (multiple_version)\n"+
			"\nNo verified dependency updates found.\n", buf.String())
	})

	t.Run("update skips it", func(t *testing.T) {
		buf.Reset()
		require.NoError(t, updateCmd.RunE(updateCmd, nil))
		assert.Equal(t, "Skipping b: overridden (multiple_version) at MODULE.bazel:3:1; dependents are moved to an allowed version; bz does not choose among them\nNo verified dependency updates found.\n", buf.String())
		assert.Equal(t, mvoRoot, readRel(t, dir, "MODULE.bazel"))
	})

	t.Run("naming it is refused and edits nothing", func(t *testing.T) {
		err := updateCmd.RunE(updateCmd, []string{"b"})
		require.EqualError(t, err, "cannot update b: it is resolved by multiple_version_override (1.0.0, 2.0.0)\n"+
			"note: the override is at MODULE.bazel:3:1; the module still comes from the registry; dependents move up to the nearest allowed version and a requirement above all of them fails resolution\n"+
			"help: add the new version to `versions` in the multiple_version_override at MODULE.bazel:3:1 and set the bazel_dep version yourself; bz does not edit overrides")
		assert.Equal(t, mvoRoot, readRel(t, dir, "MODULE.bazel"))
	})
}
