package mod

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlagOnlyCommandsRejectPositionalArgs(t *testing.T) {
	for _, name := range []string{"list", "outdated"} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			root := &cobra.Command{Use: "bz", SilenceUsage: true, SilenceErrors: true}
			root.AddCommand(Cmd)
			t.Cleanup(func() { root.RemoveCommand(Cmd) })
			root.SetOut(&bytes.Buffer{})
			root.SetErr(&bytes.Buffer{})
			root.SetArgs([]string{"mod", name, "extra"})

			err := root.Execute()
			require.Error(t, err)
			assert.Equal(t, "unexpected argument \"extra\": \"bz mod "+name+"\" takes no arguments\n"+
				"help: run 'bz mod "+name+" --help' for usage", err.Error())
		})
	}
}
