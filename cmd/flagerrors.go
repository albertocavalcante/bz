package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/albertocavalcante/bz/internal/editdist"
)

func usageHint(c *cobra.Command) string {
	return fmt.Sprintf("Run '%s --help' for usage.", c.CommandPath())
}

// flagError turns a flag parsing error into one message in bz's diagnostic
// shape: what is wrong, a "help:" line when there is a fix, and the usage
// pointer last.
func flagError(c *cobra.Command, err error) error {
	msg, help := err.Error(), ""

	if invalid, ok := errors.AsType[*pflag.InvalidValueError](err); ok {
		f := invalid.GetFlag()
		msg = fmt.Sprintf("invalid --%s %q: %v", f.Name, invalid.GetValue(), invalid.Unwrap())
		help = valueHint(f, invalid.GetValue())
		if help == "" {
			help = didYouMean(f, invalid.GetValue())
		}
	}

	out := msg
	if help != "" {
		out += "\nhelp: " + help
	}
	return errors.New(out + "\n" + usageHint(c))
}

// valueHint returns an enum flag's own help for an invalid value, such as a
// former name of one of its values.
func valueHint(f *pflag.Flag, got string) string {
	if h, ok := f.Value.(interface{ Hint(string) string }); ok {
		return h.Hint(got)
	}
	return ""
}

// didYouMean suggests the nearest value of an enum flag: a case-insensitive
// match, or the closest one within edit distance 2.
func didYouMean(f *pflag.Flag, got string) string {
	enum, ok := f.Value.(interface{ Values() []string })
	if !ok {
		return ""
	}
	best, bestDist := "", 3
	for _, v := range enum.Values() {
		if strings.EqualFold(v, got) {
			return "did you mean " + v + "?"
		}
		if d := editdist.Distance(strings.ToLower(got), v); d < bestDist {
			best, bestDist = v, d
		}
	}
	if best == "" {
		return ""
	}
	return "did you mean " + best + "?"
}
