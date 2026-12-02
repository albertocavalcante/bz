package cmd

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cmdutil"
)

var updateGolden = flag.Bool("update", false, "rewrite cmd/testdata/flags.golden")

// walkCommands calls fn for every command of the tree, root first, skipping
// the commands cobra generates when a command is executed (help, __complete),
// which would make the tree depend on which tests ran before.
func walkCommands(c *cobra.Command, fn func(*cobra.Command)) {
	fn(c)
	for _, child := range c.Commands() {
		if child.Name() == "help" || strings.HasPrefix(child.Name(), "__") {
			continue
		}
		walkCommands(child, fn)
	}
}

func treePath(c *cobra.Command) string { return c.CommandPath() }

// flagLines describes every flag of the tree, one line each, in a stable order:
// "path | --name -s | type | default | usage | hidden". Persistent flags are
// listed once, under the command that defines them.
func flagLines() []string {
	Configure()
	var lines []string
	walkCommands(rootCmd, func(c *cobra.Command) {
		add := func(f *pflag.Flag) {
			if f.Name == "help" {
				return // added by cobra on first use
			}
			names := "--" + f.Name
			if f.Shorthand != "" {
				names += " -" + f.Shorthand
			}
			hidden := ""
			if f.Hidden {
				hidden = "hidden"
			}
			lines = append(lines, fmt.Sprintf("%s | %s | %s | %s | %s | %s", treePath(c), names, f.Value.Type(), f.DefValue, f.Usage, hidden))
		}
		c.PersistentFlags().VisitAll(add)
		c.LocalNonPersistentFlags().VisitAll(add)
	})
	sort.Strings(lines)
	return lines
}

// The golden file shows every user-visible flag change in a pull request's diff.
// Regenerate it with: go test ./cmd -run TestFlagsGolden -update
func TestFlagsGolden(t *testing.T) {
	got := strings.Join(flagLines(), "\n") + "\n"
	path := filepath.Join("testdata", "flags.golden")
	if *updateGolden {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "run: go test ./cmd -run TestFlagsGolden -update")
	assert.Equal(t, string(want), got, "a flag changed: if intended, run: go test ./cmd -run TestFlagsGolden -update")
}

// shadowAllowlist lists subcommand flags that reuse the name of a root
// persistent flag today. The registry PR empties it.
var shadowAllowlist = map[string]bool{
	"bz mod --registry":            true,
	"bz cache download --registry": true,
}

// A subcommand flag with the name or shorthand of a root persistent flag hides
// it for that command and reads a different value.
func TestNoFlagShadowsAGlobalFlag(t *testing.T) {
	Configure()
	global := map[string]string{}
	rootCmd.PersistentFlags().VisitAll(func(f *pflag.Flag) {
		global["--"+f.Name] = f.Name
		if f.Shorthand != "" {
			global["-"+f.Shorthand] = f.Name
		}
	})
	used := map[string]bool{}
	walkCommands(rootCmd, func(c *cobra.Command) {
		if c == rootCmd {
			return
		}
		check := func(f *pflag.Flag) {
			for _, spelled := range []string{"--" + f.Name, "-" + f.Shorthand} {
				if _, clash := global[spelled]; !clash || spelled == "-" {
					continue
				}
				key := treePath(c) + " " + spelled
				used[key] = true
				assert.True(t, shadowAllowlist[key], "%s redefines a global flag", key)
			}
		}
		c.PersistentFlags().VisitAll(check)
		c.LocalNonPersistentFlags().VisitAll(check)
	})
	for key := range shadowAllowlist {
		assert.True(t, used[key], "stale allowlist entry %q: remove it", key)
	}
}

// hookAllowlist lists commands other than the root that define a persistent
// hook, which would replace the root's configuration loading for their subtree.
var hookAllowlist = map[string]bool{"bz mod": true}

func TestOnlyTheRootDefinesPersistentHooks(t *testing.T) {
	Configure()
	walkCommands(rootCmd, func(c *cobra.Command) {
		hasHook := c.PersistentPreRun != nil || c.PersistentPreRunE != nil || c.PersistentPostRun != nil || c.PersistentPostRunE != nil
		switch {
		case c == rootCmd:
			assert.NotNil(t, c.PersistentPreRunE, "the root must load the configuration")
		case hasHook:
			assert.True(t, hookAllowlist[treePath(c)], "%s defines a persistent hook, which replaces the root's", treePath(c))
		default:
			assert.False(t, hookAllowlist[treePath(c)], "stale allowlist entry %q: remove it", treePath(c))
		}
	})
}

// noArgsAllowlist lists runnable leaf commands without an Args validator, which
// therefore accept any arguments silently. The positional-arguments PR empties it.
var noArgsAllowlist = map[string]bool{}

func TestEveryLeafCommandValidatesItsArguments(t *testing.T) {
	Configure()
	seen := map[string]bool{}
	walkCommands(rootCmd, func(c *cobra.Command) {
		if c.HasSubCommands() || !c.Runnable() {
			return
		}
		path := treePath(c)
		if c.Args == nil {
			seen[path] = true
			assert.True(t, noArgsAllowlist[path], "%s has no Args validator", path)
		}
	})
	for path := range noArgsAllowlist {
		assert.True(t, seen[path], "stale allowlist entry %q: remove it", path)
	}
}

// ---- documentation drift ----

var (
	fence       = regexp.MustCompile("^\\s*```")
	envAssign   = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*=\S*$`)
	placeholder = regexp.MustCompile(`^[<\[].*[>\]]$|^\.\.\.$`)
)

// docCommand is one "bz ..." invocation found in the docs.
type docCommand struct {
	where string
	args  []string
}

var inlineBz = regexp.MustCompile("`((?:\\./)?bz [^`]+)`")

// commandsIn extracts the invocations from text. For documentation (docs true)
// that is every line inside a code block and every backticked `bz ...` span in
// the prose; for help text, every indented line (a prose line may start with
// "bz"). A line may start with "$ " and KEY=value words; ./bz counts as bz.
func commandsIn(where, text string, docs bool) []docCommand {
	var out []docCommand
	inFence := false
	for i, line := range strings.Split(text, "\n") {
		if fence.MatchString(line) {
			inFence = !inFence
			continue
		}
		var candidates [][]string
		switch {
		case docs && inFence:
			candidates = append(candidates, strings.Fields(line))
		case docs:
			for _, span := range inlineBz.FindAllStringSubmatch(line, -1) {
				candidates = append(candidates, strings.Fields(span[1]))
			}
		case strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t"):
			candidates = append(candidates, strings.Fields(line))
		}
		for _, words := range candidates {
			if args, ok := invocation(words); ok {
				out = append(out, docCommand{fmt.Sprintf("%s:%d", where, i+1), args})
			}
		}
	}
	return out
}

// invocation returns the words after "bz" when words is an invocation of it.
// Words stop at a pipe, redirect, comment or "&&".
func invocation(words []string) ([]string, bool) {
	if len(words) > 0 && words[0] == "$" {
		words = words[1:]
	}
	for len(words) > 0 && envAssign.MatchString(words[0]) {
		words = words[1:]
	}
	if len(words) < 2 || (words[0] != "bz" && words[0] != "./bz") {
		return nil, false
	}
	var args []string
	for _, w := range words[1:] {
		if strings.ContainsAny(w[:1], "|>#;&") || w == "\\" {
			break
		}
		args = append(args, strings.Trim(w, `"'`))
	}
	return args, true
}

// checkDocCommand reports what is wrong with one invocation, or "".
func checkDocCommand(root *cobra.Command, c docCommand) string {
	if len(c.args) > 0 && placeholder.MatchString(c.args[0]) {
		return "" // "bz <command> --help": a placeholder, not a command
	}
	if len(c.args) > 0 && c.args[0] == "help" {
		// cobra adds its help command when a command runs, so the tree has none yet.
		if len(c.args) == 1 {
			return ""
		}
		c.args = append(c.args[1:], "--help")
	}
	cmd, rest, err := root.Find(c.args)
	if err != nil || cmd == nil {
		return fmt.Sprintf("%s: bz %s: %v", c.where, strings.Join(c.args, " "), err)
	}
	// Flags() holds the command's own flags; InheritedFlags merges the parents'
	// persistent flags into it, so root flags such as --registry resolve too.
	flags := cmd.Flags()
	_ = cmd.InheritedFlags()
	if cmd.HasSubCommands() && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") && rest[0] != "help" {
		return fmt.Sprintf("%s: %s has no subcommand %q (in: bz %s)", c.where, cmd.CommandPath(), rest[0], strings.Join(c.args, " "))
	}
	for i := 0; i < len(rest); i++ {
		word := rest[i]
		if word == "--" {
			break
		}
		if word == "--help" || word == "-h" {
			continue // cobra adds the help flag to every command when it runs
		}
		if hint := removedHint(cmd, word); hint != "" {
			return fmt.Sprintf("%s: %s uses the removed flag %s (%s) (in: bz %s)", c.where, cmd.CommandPath(), strings.SplitN(word, "=", 2)[0], hint, strings.Join(c.args, " "))
		}
		var f *pflag.Flag
		var value string
		var hasValue bool
		switch {
		case strings.HasPrefix(word, "--"):
			name, v, eq := strings.Cut(word[2:], "=")
			f, value, hasValue = flags.Lookup(name), v, eq
			if f == nil {
				return fmt.Sprintf("%s: %s has no flag --%s (in: bz %s)", c.where, cmd.CommandPath(), name, strings.Join(c.args, " "))
			}
		case strings.HasPrefix(word, "-") && len(word) > 1 && !placeholder.MatchString(word):
			short := word[1:2]
			f = flags.ShorthandLookup(short)
			if f == nil {
				return fmt.Sprintf("%s: %s has no flag -%s (in: bz %s)", c.where, cmd.CommandPath(), short, strings.Join(c.args, " "))
			}
			if len(word) > 2 {
				value, hasValue = strings.TrimPrefix(word[2:], "="), true
			}
		default:
			continue
		}
		if f.Name == removedRootShorthand {
			// The hidden flag only keeps "-v" parseable; no doc may use it.
			return fmt.Sprintf("%s: %s has no flag %s (in: bz %s)", c.where, cmd.CommandPath(), strings.SplitN(word, "=", 2)[0], strings.Join(c.args, " "))
		}
		for _, r := range removedGlobalFlags {
			if f.Name == r.name {
				return fmt.Sprintf("%s: %s uses the removed flag --%s (in: bz %s)", c.where, cmd.CommandPath(), r.name, strings.Join(c.args, " "))
			}
		}
		if f.NoOptDefVal != "" {
			continue // a bool flag takes a value only after "="
		}
		if !hasValue {
			if i+1 >= len(rest) {
				continue
			}
			i++
			value = rest[i]
		}
		if placeholder.MatchString(value) || strings.ContainsAny(value, "$<>") {
			continue
		}
		if enum, ok := f.Value.(interface{ Values() []string }); ok {
			found := false
			for _, v := range enum.Values() {
				found = found || v == value
			}
			if !found {
				return fmt.Sprintf("%s: --%s %q is not one of %v (in: bz %s)", c.where, f.Name, value, enum.Values(), strings.Join(c.args, " "))
			}
		}
	}
	return ""
}

// removedHint returns the hint of the removed per-command flag that word spells
// on cmd, or "".
func removedHint(cmd *cobra.Command, word string) string {
	spelled, _, _ := strings.Cut(word, "=")
	if !strings.HasPrefix(spelled, "-") {
		return ""
	}
	if len(spelled) > 2 && !strings.HasPrefix(spelled, "--") {
		spelled = spelled[:2]
	}
	path := commandPathWithoutRoot(cmd)
	if hint, ok := removedFlags[removedFlag{path, spelled}]; ok {
		return hint
	}
	return removedFlags[removedFlag{"*", spelled}]
}

// docsDriftAllowlist lists invocations known to be wrong, by "file:line", with
// the reason. It must stay empty or shrink.
var docsDriftAllowlist = map[string]string{}

func TestDocsAndHelpTextUseOnlyRealFlags(t *testing.T) {
	Configure()
	root := ".."
	var cmds []docCommand
	err := filepath.WalkDir(filepath.Join(root, "docs", "src", "content", "docs"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || (!strings.HasSuffix(p, ".md") && !strings.HasSuffix(p, ".mdx")) {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		cmds = append(cmds, commandsIn(filepath.ToSlash(rel), string(data), true)...)
		return nil
	})
	require.NoError(t, err)
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	require.NoError(t, err)
	cmds = append(cmds, commandsIn("README.md", string(readme), true)...)
	walkCommands(rootCmd, func(c *cobra.Command) {
		cmds = append(cmds, commandsIn("help of "+treePath(c), c.Long+"\n"+c.Example, false)...)
	})
	require.Greater(t, len(cmds), 50, "the docs path or the command syntax changed")

	for _, c := range cmds {
		if problem := checkDocCommand(rootCmd, c); problem != "" {
			_, allowed := docsDriftAllowlist[c.where]
			assert.True(t, allowed, "%s", problem)
		}
	}
}

func TestCheckDocCommandCatchesDrift(t *testing.T) {
	var format string
	root := &cobra.Command{Use: "bz"}
	list := &cobra.Command{Use: "list", Run: func(*cobra.Command, []string) {}}
	list.Flags().Var(cmdutil.NewEnum(&format, "text", "text", "json"), "format", "Output format")
	list.Flags().BoolP("all", "a", false, "All")
	root.AddCommand(list)
	group := &cobra.Command{Use: "group"}
	group.AddCommand(&cobra.Command{Use: "leaf", Run: func(*cobra.Command, []string) {}})
	root.AddCommand(group)
	addRemovedRootShorthand(root) // as the real tree has it: -v parses but is not a flag

	tests := []struct {
		args []string
		want string
	}{
		{[]string{"-v"}, "bz has no flag -v"},
		{[]string{"group", "-v"}, "bz group has no flag -v"},
		{[]string{"--short-version-removed"}, "bz has no flag --short-version-removed"},
		{[]string{"list"}, ""},
		{[]string{"list", "--format=json", "-a"}, ""},
		{[]string{"list", "--format", "json"}, ""},
		{[]string{"list", "--all", "extra"}, ""},
		{[]string{"list", "--format", "<fmt>"}, ""},
		{[]string{"nope"}, "unknown command"},
		{[]string{"group", "leaf"}, ""},
		{[]string{"group", "lief"}, `bz group has no subcommand "lief"`},
		{[]string{"group", "--help"}, ""},
		{[]string{"help"}, ""},
		{[]string{"help", "list"}, ""},
		{[]string{"list", "--nope"}, "bz list has no flag --nope"},
		{[]string{"list", "-Z"}, "bz list has no flag -Z"},
		{[]string{"list", "--format=svg"}, `--format "svg" is not one of [text json]`},
		{[]string{"list", "--format", "xml"}, `--format "xml" is not one of [text json]`},
	}
	for _, tt := range tests {
		got := checkDocCommand(root, docCommand{where: "x:1", args: tt.args})
		if tt.want == "" {
			assert.Empty(t, got, strings.Join(tt.args, " "))
		} else {
			assert.Contains(t, got, tt.want, strings.Join(tt.args, " "))
		}
	}
}

// A removed flag stays registered, hidden, so the parser can print its hint; the
// drift test must still treat it as gone.
func TestCheckDocCommandRejectsRemovedGlobalFlags(t *testing.T) {
	old := removedGlobalFlags
	t.Cleanup(func() { removedGlobalFlags = old })
	removedGlobalFlags = []removedGlobalFlag{{name: "quiet", shorthand: "q", hint: "gone"}}
	root := &cobra.Command{Use: "bz"}
	registerRemovedGlobalFlags(root, removedGlobalFlags)
	root.AddCommand(&cobra.Command{Use: "list", Run: func(*cobra.Command, []string) {}})

	for _, args := range [][]string{{"list", "--quiet"}, {"--quiet", "list"}, {"list", "-q"}, {"-q", "list"}} {
		got := checkDocCommand(root, docCommand{where: "x:1", args: args})
		assert.Contains(t, got, "removed flag --quiet", strings.Join(args, " "))
	}
	assert.Empty(t, checkDocCommand(root, docCommand{where: "x:1", args: []string{"list"}}))
}

func TestCheckDocCommandRejectsRemovedPerCommandFlags(t *testing.T) {
	old := removedFlags
	t.Cleanup(func() { removedFlags = old })
	removedFlags = map[removedFlag]string{
		{"mod list", "--json"}: "use --format=json",
		{"*", "-z"}:            "gone",
	}
	root := &cobra.Command{Use: "bz"}
	mod := &cobra.Command{Use: "mod"}
	mod.AddCommand(&cobra.Command{Use: "list", Run: func(*cobra.Command, []string) {}})
	mod.AddCommand(&cobra.Command{Use: "stats", Run: func(*cobra.Command, []string) {}})
	root.AddCommand(mod)

	got := checkDocCommand(root, docCommand{where: "x:1", args: []string{"mod", "list", "--json"}})
	assert.Contains(t, got, "bz mod list uses the removed flag --json (use --format=json)")
	got = checkDocCommand(root, docCommand{where: "x:1", args: []string{"mod", "list", "--json=true"}})
	assert.Contains(t, got, "removed flag --json")
	got = checkDocCommand(root, docCommand{where: "x:1", args: []string{"mod", "stats", "-z"}})
	assert.Contains(t, got, "bz mod stats uses the removed flag -z (gone)")
	assert.Empty(t, checkDocCommand(root, docCommand{where: "x:1", args: []string{"mod", "list"}}))
}

func TestCommandsInExtractsInvocations(t *testing.T) {
	text := "prose bz mod list is ignored, run `bz mod stats --format=json` or `./bz version`\n```bash\nbz mod list --format=json | jq .\n$ BZ_OFFLINE=1 ./bz mod graph # comment\nbz\n```\nafter"
	got := commandsIn("f.md", text, true)
	assert.Equal(t, []docCommand{
		{"f.md:1", []string{"mod", "stats", "--format=json"}},
		{"f.md:1", []string{"version"}},
		{"f.md:3", []string{"mod", "list", "--format=json"}},
		{"f.md:4", []string{"mod", "graph"}},
	}, got)
	help := "bz is a tool\n  bz mod list --format=json\nbz also prose\n\tbz version"
	assert.Equal(t, []docCommand{
		{"h:2", []string{"mod", "list", "--format=json"}},
		{"h:4", []string{"version"}},
	}, commandsIn("h", help, false))
}
