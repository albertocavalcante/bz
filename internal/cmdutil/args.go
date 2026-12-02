package cmdutil

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// NoArgs rejects every positional argument. Cobra checks arguments before any
// pre-run hook, so a stray word fails before configuration is loaded or any
// work starts. A bool flag takes a value only after "=", so "--offline false"
// leaves "false" as a stray argument; the help line says so.
func NoArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return unexpected(cmd, args[0], "takes no arguments")
}

// ExactlyOne requires one positional argument named noun ("module"); example is
// a full command line shown when it is missing.
func ExactlyOne(noun, example string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		switch {
		case len(args) == 0:
			return fmt.Errorf("missing %s: %q takes one %s name\nhelp: for example %s", noun, cmd.CommandPath(), noun, example)
		case len(args) > 1:
			return unexpected(cmd, args[1], "takes one "+noun+" name")
		}
		return nil
	}
}

func unexpected(cmd *cobra.Command, arg, takes string) error {
	help := fmt.Sprintf("run '%s --help' for usage", cmd.CommandPath())
	if strings.EqualFold(arg, "true") || strings.EqualFold(arg, "false") {
		help = `a bool flag takes a value only after "=", for example --offline=false`
	}
	return fmt.Errorf("unexpected argument %q: %q %s\nhelp: %s", arg, cmd.CommandPath(), takes, help)
}
