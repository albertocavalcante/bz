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
// a full command line shown when it is missing. Like every check here it
// rejects the words "true" and "false" (see Names).
func ExactlyOne(noun, example string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := rejectBoolWords(cmd, args, "takes one "+noun+" name"); err != nil {
			return err
		}
		switch {
		case len(args) == 0:
			return missing(cmd, noun, "one "+noun+" name", example)
		case len(args) > 1:
			return unexpected(cmd, args[1], "takes one "+noun+" name")
		}
		return nil
	}
}

// AtLeastOne requires one or more positional arguments named noun.
func AtLeastOne(noun, example string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := rejectBoolWords(cmd, args, "takes "+noun+" names"); err != nil {
			return err
		}
		if len(args) == 0 {
			return missing(cmd, noun, "one or more "+noun+" names", example)
		}
		return nil
	}
}

// AtMostOne allows zero or one positional argument named noun.
func AtMostOne(noun string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := rejectBoolWords(cmd, args, "takes at most one "+noun); err != nil {
			return err
		}
		if len(args) > 1 {
			return unexpected(cmd, args[1], "takes at most one "+noun)
		}
		return nil
	}
}

func missing(cmd *cobra.Command, noun, takes, example string) error {
	return fmt.Errorf("missing %s: %q takes %s\nhelp: for example %s", noun, cmd.CommandPath(), takes, example)
}

// Names accepts any number of names (noun is "module") but rejects the words
// "true" and "false", which no real name uses and which a bool flag leaves
// behind in "--force false": the command would otherwise treat the flag's value
// as a name and report a success that never happened.
func Names(noun string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		return rejectBoolWords(cmd, args, "takes "+noun+" names")
	}
}

func rejectBoolWords(cmd *cobra.Command, args []string, takes string) error {
	for _, a := range args {
		if isBoolWord(a) {
			return unexpected(cmd, a, takes)
		}
	}
	return nil
}

func isBoolWord(s string) bool {
	return strings.EqualFold(s, "true") || strings.EqualFold(s, "false")
}

func unexpected(cmd *cobra.Command, arg, takes string) error {
	help := fmt.Sprintf("run '%s --help' for usage", cmd.CommandPath())
	if isBoolWord(arg) {
		help = `a bool flag takes a value only after "=", for example --offline=false`
	}
	return fmt.Errorf("unexpected argument %q: %q %s\nhelp: %s", arg, cmd.CommandPath(), takes, help)
}
