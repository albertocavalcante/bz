package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/editdist"
)

// removedFlag names a flag that no longer exists, so the parse error can say
// what to use instead. command is the command path below the root ("mod why"),
// or "*" for every command; flag is spelled as typed ("--json", "-q").
type removedFlag struct {
	command, flag string
}

// removedFlags holds the hint for each removed flag. Hints last until the
// first release tag, then the entries are deleted.
var removedFlags = map[removedFlag]string{
	{"mod graph", "--ignore-dev-dependency"}: "use --dev-dependencies=exclude (Bazel's --ignore_dev_dependency)",
	{"mod why", "--ignore-dev-dependency"}:   "use --dev-dependencies=exclude (Bazel's --ignore_dev_dependency)",
	{"sbom", "--include-dev"}:                "use --dev-dependencies=include",
	{"sbom", "--include-transitive"}:         "--include-transitive was removed: an SBOM always lists the full resolved graph",
	{"mod search", "--verbose"}:              "use --details",
	{"mod search", "-v"}:                     "use --details",
	{"mod search", "-n"}:                     "use -L (--limit)",
	{"mod sync", "--workflow"}:               syncWorkflowRemoved,
	{"mod sync", "-w"}:                       syncWorkflowRemoved,
	{"mod sync", "--config"}:                 "renamed to --file (-f)",
	{"mod sync", "-c"}:                       "renamed to --file (-f)",
	{"mod why", "--all"}:                     "use --paths=all",
	{"audit", "--fix"}:                       `"Fixed In" is always shown now; for upgrade commands use --suggest-fixes with --ecosystem`,
	{"audit", "--allow-unchecked"}:           "renamed to --allow-unmatchable",
	{"audit", "--severity"}:                  "renamed to --min-severity",
	{"mod licenses", "--summary"}:            `the summary already ends the text output, and is the "summary" field with --format=json`,
	{"cache clear", "--force"}:               "use --yes (-y)",
	{"cache clear", "-f"}:                    "use --yes (-y)",
	{"tui", "--headless"}:                    "use bz mod list (with --format=json for scripts)",
	{"cache clear", "--cache-dir"}:           cacheDirRemoved,
	{"cache download", "--cache-dir"}:        cacheDirRemoved,
	{"cache stats", "--cache-dir"}:           cacheDirRemoved,
	{"cache verify", "--cache-dir"}:          cacheDirRemoved,
}

const syncWorkflowRemoved = "pass the workflow name as an argument: bz mod sync <name>"

const cacheDirRemoved = "--cache-dir was removed; set BZ_CACHE_DIR or [cache] dir in your user config (bz cache stats shows the directory in use)"

// removedGlobalFlag is a removed root persistent flag. It stays registered, hidden
// and never read, so cobra's parser does not take the word after it for a
// command name ("bz --prefer-offline mod list" would end as an unknown
// command). Using it fails with the hint.
type removedGlobalFlag struct {
	name, shorthand, hint string
}

// removedGlobalFlags lists the removed root flags. Entries are deleted at the first release.
var removedGlobalFlags = []removedGlobalFlag{
	{name: "no-color", hint: "use --color=never"},
	{name: "prefer-offline", hint: "--prefer-offline was removed; pass --offline=false to allow the network when offline mode is set elsewhere"},
	{name: "quiet", shorthand: "q", hint: "--quiet was removed; the spinner shows only on a terminal, and TERM=dumb turns it off there"},
}

// registerRemovedGlobalFlags adds the hidden flags to root.
func registerRemovedGlobalFlags(root *cobra.Command, flags []removedGlobalFlag) {
	for _, r := range flags {
		root.PersistentFlags().BoolP(r.name, r.shorthand, false, "removed")
		_ = root.PersistentFlags().MarkHidden(r.name)
	}
}

// checkRemovedGlobalFlags fails with the hint when a removed global flag was
// given.
func checkRemovedGlobalFlags(cmd *cobra.Command, flags []removedGlobalFlag) error {
	for _, r := range flags {
		if f := cmd.Flags().Lookup(r.name); f != nil && f.Changed {
			spelled := "--" + r.name
			if r.shorthand != "" {
				spelled += " (-" + r.shorthand + ")"
			}
			return fmt.Errorf("unknown flag: %s\nhelp: %s\n%s", spelled, r.hint, usageHint(cmd))
		}
	}
	return nil
}

// removedRootShorthand is a hidden flag that keeps "-v" parseable on the root
// and on every command that has subcommands. Without it cobra, which looks ahead
// for the subcommand before it parses flags, takes an unknown "-v" to have a
// value and swallows the next word: "bz -v mod list" would end in unknown
// command "list", and "bz -v mod sync" would never reach sync's --verbose. It is
// local, so a command without subcommands does not inherit it and "-v" still
// means --verbose where one defines it.
const removedRootShorthand = "short-version-removed"

// addRemovedRootShorthand registers the hidden flag on c and on every command
// below it that has subcommands.
func addRemovedRootShorthand(c *cobra.Command) {
	if !c.HasSubCommands() {
		return
	}
	c.Flags().BoolP(removedRootShorthand, "v", false, "removed")
	_ = c.Flags().MarkHidden(removedRootShorthand)
	for _, child := range c.Commands() {
		addRemovedRootShorthand(child)
	}
}

// checkRemovedRootShorthand fails when "bz -v" ran the root command.
func checkRemovedRootShorthand(cmd *cobra.Command) error {
	if f := cmd.Flags().Lookup(removedRootShorthand); f != nil && f.Changed {
		help := ""
		if !cmd.HasParent() {
			help = "help: use --version, or bz version\n" // "bz mod -v" never meant the version
		}
		return fmt.Errorf("unknown shorthand flag: 'v' in -v\n%s%s", help, usageHint(cmd))
	}
	return nil
}

func usageHint(c *cobra.Command) string {
	return fmt.Sprintf("Run '%s --help' for usage.", c.CommandPath())
}

// flagError turns a flag parsing error into one message in bz's diagnostic
// shape: what is wrong, a "help:" line when there is a fix, and the usage
// pointer last.
func flagError(c *cobra.Command, err error) error {
	msg, help := err.Error(), ""

	var invalid *pflag.InvalidValueError
	var unknown *pflag.NotExistError
	switch {
	case errors.As(err, &invalid):
		f := invalid.GetFlag()
		msg = fmt.Sprintf("invalid --%s %q: %v", f.Name, invalid.GetValue(), invalid.Unwrap())
		help = valueHint(f, invalid.GetValue())
		if help == "" {
			help = didYouMean(f, invalid.GetValue())
		}
	case errors.As(err, &unknown):
		help = removedFlagHint(c, unknown)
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

// removedFlagHint returns the hint for a flag that does not exist, or "".
func removedFlagHint(c *cobra.Command, e *pflag.NotExistError) string {
	// For an unknown shorthand, GetSpecifiedName is that one letter and
	// GetSpecifiedShortnames the group it was in ("-zq" reports "z").
	typed := []string{"--" + e.GetSpecifiedName()}
	if e.GetSpecifiedShortnames() != "" {
		typed = []string{"-" + e.GetSpecifiedName()}
	}
	path := commandPathWithoutRoot(c)
	for _, flag := range typed {
		if hint, ok := removedFlags[removedFlag{path, flag}]; ok {
			return hint
		}
		if hint, ok := removedFlags[removedFlag{"*", flag}]; ok {
			return hint
		}
		if flag == "--json" {
			if f := c.Flags().Lookup("format"); f != nil {
				if enum, ok := f.Value.(interface{ Values() []string }); ok {
					for _, v := range enum.Values() {
						if v == cmdutil.FormatJSON {
							return "use --format=json"
						}
					}
				}
			}
		}
	}
	return ""
}
