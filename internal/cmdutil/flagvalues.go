package cmdutil

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Enum is a string flag that accepts exactly the listed values. Its type name
// is the values joined with "|", so help renders "--format text|json". An
// invalid value is reported through pflag, and the root command's flag error
// function turns it into one "invalid --name" line with a "did you mean" help.
type Enum struct {
	values []string
	def    string
	target *string
	hints  map[string]string
}

// NewEnum binds an Enum to target with default def ("" for no default).
func NewEnum(target *string, def string, values ...string) *Enum {
	*target = def
	return &Enum{values: values, def: def, target: target}
}

// Values returns the accepted values.
func (e *Enum) Values() []string { return e.values }

// WithHints adds the help shown for particular invalid values, such as a
// former name of a value.
func (e *Enum) WithHints(hints map[string]string) *Enum {
	e.hints = hints
	return e
}

// Hint returns the help for an invalid value, or "".
func (e *Enum) Hint(v string) string { return e.hints[v] }

// String implements pflag.Value.
func (e *Enum) String() string { return *e.target }

// Set implements pflag.Value. Values are exact and lowercase.
func (e *Enum) Set(v string) error {
	if !slices.Contains(e.values, v) {
		return fmt.Errorf("want %s", JoinOr(e.values))
	}
	*e.target = v
	return nil
}

// Type implements pflag.Value.
func (e *Enum) Type() string { return strings.Join(e.values, "|") }

// Reset restores the default, for tests that run several commands in a process.
func (e *Enum) Reset() { *e.target = e.def }

// Complete is a cobra completion function offering the values.
func (e *Enum) Complete(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	return e.values, cobra.ShellCompDirectiveNoFileComp
}

// AddEnum registers e on fs as --name (with shorthand, if not empty) and
// registers shell completion of its values on cmd.
func AddEnum(cmd *cobra.Command, fs *pflag.FlagSet, e *Enum, name, shorthand, usage string) error {
	fs.VarP(e, name, shorthand, usage)
	return cmd.RegisterFlagCompletionFunc(name, e.Complete)
}

// Output formats shared by the commands that print results.
const (
	FormatText = "text"
	FormatJSON = "json"
)

// AddFormatFlag registers --format text|json on cmd, bound to target and
// defaulting to text. Commands with other formats register their own Enum.
func AddFormatFlag(cmd *cobra.Command, target *string) {
	cobra.CheckErr(AddEnum(cmd, cmd.Flags(), NewEnum(target, FormatText, FormatText, FormatJSON), "format", "", "Output format"))
}

// Values of --dev-dependencies, which says whether the root module's
// dev_dependency modules take part.
const (
	DevDependenciesInclude = "include"
	DevDependenciesExclude = "exclude"
)

// AddDevDependenciesFlag registers --dev-dependencies include|exclude on cmd,
// bound to target and defaulting to def.
func AddDevDependenciesFlag(cmd *cobra.Command, target *string, def, usage string) {
	e := NewEnum(target, def, DevDependenciesInclude, DevDependenciesExclude)
	cobra.CheckErr(AddEnum(cmd, cmd.Flags(), e, "dev-dependencies", "", usage))
}

// JoinOr renders values as "a", "a or b" or "a, b or c".
func JoinOr(values []string) string {
	switch len(values) {
	case 0:
		return ""
	case 1:
		return values[0]
	}
	return strings.Join(values[:len(values)-1], ", ") + " or " + values[len(values)-1]
}

// MinInt is an int flag with a minimum. zeroMeans says what the minimum value
// means in the error ("no limit", "all"); it may be empty.
type MinInt struct {
	target    *int
	def       int
	min       int
	zeroMeans string
}

// NewMinInt binds a MinInt to target with default def and the given minimum.
func NewMinInt(target *int, def, minimum int, zeroMeans string) *MinInt {
	*target = def
	return &MinInt{target: target, def: def, min: minimum, zeroMeans: zeroMeans}
}

// String implements pflag.Value.
func (m *MinInt) String() string { return strconv.Itoa(*m.target) }

// Set implements pflag.Value.
func (m *MinInt) Set(v string) error {
	n, err := strconv.Atoi(v)
	if err != nil {
		return errors.New("want a whole number")
	}
	if n < m.min {
		if m.zeroMeans != "" {
			return fmt.Errorf("want %d (%s) or more", m.min, m.zeroMeans)
		}
		return fmt.Errorf("want %d or more", m.min)
	}
	*m.target = n
	return nil
}

// Type implements pflag.Value.
func (m *MinInt) Type() string { return "int" }

// Reset restores the default.
func (m *MinInt) Reset() { *m.target = m.def }

// OptionalBool is a bool flag whose absence is distinguishable from false:
// the bound *bool stays nil until the flag is given. "--name" means true;
// "--name=false" means false. Parsing alone fills it, so shell completion and
// every command see the same value.
type OptionalBool struct {
	target **bool
}

// NewOptionalBool binds an OptionalBool to target and clears it.
func NewOptionalBool(target **bool) *OptionalBool {
	*target = nil
	return &OptionalBool{target: target}
}

// String implements pflag.Value: "" while absent.
func (o *OptionalBool) String() string {
	if *o.target == nil {
		return ""
	}
	return strconv.FormatBool(**o.target)
}

// Set implements pflag.Value.
func (o *OptionalBool) Set(v string) error {
	b, err := strconv.ParseBool(v)
	if err != nil {
		return errors.New("want true or false")
	}
	*o.target = &b
	return nil
}

// Type implements pflag.Value.
func (o *OptionalBool) Type() string { return "bool" }

// IsBoolFlag lets pflag accept the flag without a value.
func (o *OptionalBool) IsBoolFlag() bool { return true }

// Reset makes the flag absent again.
func (o *OptionalBool) Reset() { *o.target = nil }
