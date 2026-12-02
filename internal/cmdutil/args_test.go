package cmdutil

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func argsTree() *cobra.Command {
	root := &cobra.Command{Use: "bz"}
	mod := &cobra.Command{Use: "mod"}
	mod.AddCommand(&cobra.Command{Use: "graph", Args: NoArgs})
	mod.AddCommand(&cobra.Command{Use: "why <module>", Args: ExactlyOne("module", "bz mod why protobuf")})
	root.AddCommand(mod)
	return root
}

func TestNoArgs(t *testing.T) {
	t.Parallel()
	graph, _, err := argsTree().Find([]string{"mod", "graph"})
	require.NoError(t, err)

	require.NoError(t, NoArgs(graph, nil))
	assert.EqualError(t, NoArgs(graph, []string{"false"}),
		`unexpected argument "false": "bz mod graph" takes no arguments`+"\n"+`help: a bool flag takes a value only after "=", for example --offline=false`)
	assert.EqualError(t, NoArgs(graph, []string{"True"}),
		`unexpected argument "True": "bz mod graph" takes no arguments`+"\n"+`help: a bool flag takes a value only after "=", for example --offline=false`)
	assert.EqualError(t, NoArgs(graph, []string{"protobuf", "extra"}),
		`unexpected argument "protobuf": "bz mod graph" takes no arguments`+"\n"+`help: run 'bz mod graph --help' for usage`)
}

func TestExactlyOne(t *testing.T) {
	t.Parallel()
	why, _, err := argsTree().Find([]string{"mod", "why"})
	require.NoError(t, err)

	require.NoError(t, why.Args(why, []string{"protobuf"}))
	assert.EqualError(t, why.Args(why, nil),
		`missing module: "bz mod why" takes one module name`+"\n"+`help: for example bz mod why protobuf`)
	assert.EqualError(t, why.Args(why, []string{"a", "b"}),
		`unexpected argument "b": "bz mod why" takes one module name`+"\n"+`help: run 'bz mod why --help' for usage`)
	assert.EqualError(t, why.Args(why, []string{"a", "false"}),
		`unexpected argument "false": "bz mod why" takes one module name`+"\n"+`help: a bool flag takes a value only after "=", for example --offline=false`)
}

func TestNames(t *testing.T) {
	t.Parallel()
	clearCmd := &cobra.Command{Use: "clear [modules...]", Args: Names("module")}
	root := &cobra.Command{Use: "bz"}
	root.AddCommand(clearCmd)

	require.NoError(t, clearCmd.Args(clearCmd, nil))
	require.NoError(t, clearCmd.Args(clearCmd, []string{"rules_go", "gazelle@0.38.0"}))
	for _, word := range []string{"false", "true", "FALSE", "True"} {
		assert.EqualError(t, clearCmd.Args(clearCmd, []string{"rules_go", word}),
			`unexpected argument "`+word+`": "bz clear" takes module names`+"\n"+`help: a bool flag takes a value only after "=", for example --offline=false`, word)
	}
	require.NoError(t, clearCmd.Args(clearCmd, []string{"falsey", "true_module"}), "only the exact words are refused")
}

func TestAtLeastOneAndAtMostOne(t *testing.T) {
	t.Parallel()
	const boolHelp = `help: a bool flag takes a value only after "=", for example --offline=false`
	rm := &cobra.Command{Use: "rm", Args: AtLeastOne("module", "bz mod rm rules_go")}
	ping := &cobra.Command{Use: "ping", Args: AtMostOne("registry")}
	root := &cobra.Command{Use: "bz"}
	root.AddCommand(rm, ping)

	require.NoError(t, rm.Args(rm, []string{"a", "b"}))
	assert.EqualError(t, rm.Args(rm, nil), "missing module: \"bz rm\" takes one or more module names\nhelp: for example bz mod rm rules_go")
	assert.EqualError(t, rm.Args(rm, []string{"a", "false"}), "unexpected argument \"false\": \"bz rm\" takes module names\n"+boolHelp)

	require.NoError(t, ping.Args(ping, nil))
	require.NoError(t, ping.Args(ping, []string{"https://r"}))
	assert.EqualError(t, ping.Args(ping, []string{"a", "b"}), "unexpected argument \"b\": \"bz ping\" takes at most one registry\nhelp: run 'bz ping --help' for usage")
	assert.EqualError(t, ping.Args(ping, []string{"True"}), "unexpected argument \"True\": \"bz ping\" takes at most one registry\n"+boolHelp)
}
