package cmdutil

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnum(t *testing.T) {
	t.Parallel()
	var format string
	e := NewEnum(&format, "text", "text", "json")
	cmd := &cobra.Command{Use: "t"}
	fs := cmd.Flags()
	require.NoError(t, AddEnum(cmd, fs, e, "format", "", "Output format"))

	assert.Equal(t, "text|json", e.Type())
	assert.Equal(t, "text", format)
	assert.Contains(t, fs.FlagUsages(), "--format text|json   Output format (default text)")

	require.NoError(t, fs.Parse([]string{"--format=json"}))
	assert.Equal(t, "json", format)

	for _, bad := range []string{"JSON", "xml", "", " json"} {
		assert.EqualError(t, e.Set(bad), "want text or json", bad)
	}
	assert.Equal(t, "json", format, "a refused value changes nothing")

	e.Reset()
	assert.Equal(t, "text", format)

	got, dir := e.Complete(nil, nil, "")
	assert.Equal(t, []string{"text", "json"}, got)
	assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dir)
}

func TestEnumWithoutDefaultRendersNoDefault(t *testing.T) {
	t.Parallel()
	var sev string
	fs := pflag.NewFlagSet("t", pflag.ContinueOnError)
	fs.Var(NewEnum(&sev, "", "critical", "high"), "min-severity", "Report only findings at or above this severity")

	assert.Contains(t, fs.FlagUsages(), "--min-severity critical|high   Report only findings at or above this severity\n")
	assert.NotContains(t, fs.FlagUsages(), "default")
}

func TestAddFormatFlag(t *testing.T) {
	var format string
	cmd := &cobra.Command{Use: "list"}
	AddFormatFlag(cmd, &format)
	f := cmd.Flags().Lookup("format")
	require.NotNil(t, f)
	assert.Equal(t, "text|json", f.Value.Type())
	assert.Equal(t, "text", f.DefValue)
	assert.Equal(t, "Output format", f.Usage)
	assert.Equal(t, FormatText, format)
	require.NoError(t, f.Value.Set("json"))
	assert.Equal(t, FormatJSON, format)
	complete, ok := cmd.GetFlagCompletionFunc("format")
	require.True(t, ok)
	got, _ := complete(cmd, nil, "")
	assert.Equal(t, []string{"text", "json"}, got)
}

func TestEnumHint(t *testing.T) {
	var v string
	e := NewEnum(&v, "text", "text", "json").WithHints(map[string]string{"ascii": "use text"})
	assert.Equal(t, "use text", e.Hint("ascii"))
	assert.Empty(t, e.Hint("yaml"))
	assert.Empty(t, NewEnum(&v, "text", "text").Hint("ascii"))
}

func TestJoinOr(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "", JoinOr(nil))
	assert.Equal(t, "a", JoinOr([]string{"a"}))
	assert.Equal(t, "a or b", JoinOr([]string{"a", "b"}))
	assert.Equal(t, "a, b or c", JoinOr([]string{"a", "b", "c"}))
}

func TestMinInt(t *testing.T) {
	t.Parallel()
	var n int
	m := NewMinInt(&n, 20, 0, "no limit")

	require.NoError(t, m.Set("0"))
	assert.Equal(t, 0, n)
	require.NoError(t, m.Set("7"))
	assert.Equal(t, 7, n)
	assert.Equal(t, "int", m.Type())

	assert.EqualError(t, m.Set("-1"), "want 0 (no limit) or more")
	assert.EqualError(t, m.Set("1.5"), "want a whole number")
	assert.EqualError(t, m.Set(""), "want a whole number")
	assert.EqualError(t, m.Set("ten"), "want a whole number")
	assert.Equal(t, 7, n, "a refused value changes nothing")

	m.Reset()
	assert.Equal(t, 20, n)

	var k int
	assert.EqualError(t, NewMinInt(&k, 1, 1, "").Set("0"), "want 1 or more")
	assert.EqualError(t, NewMinInt(&k, 0, 0, "all").Set("-3"), "want 0 (all) or more")
}

func TestOptionalBool(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
		want *bool
		err  string
	}{
		{name: "absent", args: nil, want: nil},
		{name: "bare flag", args: []string{"--offline"}, want: new(true)},
		{name: "explicit true", args: []string{"--offline=true"}, want: new(true)},
		{name: "explicit false", args: []string{"--offline=false"}, want: new(false)},
		{name: "numeric", args: []string{"--offline=0"}, want: new(false)},
		{name: "empty value", args: []string{"--offline="}, err: `invalid argument "" for "--offline" flag: want true or false`},
		{name: "not a bool", args: []string{"--offline=maybe"}, err: `invalid argument "maybe" for "--offline" flag: want true or false`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var offline *bool
			fs := pflag.NewFlagSet("t", pflag.ContinueOnError)
			fs.Var(NewOptionalBool(&offline), "offline", "Use no network")

			err := fs.Parse(tt.args)
			if tt.err != "" {
				require.EqualError(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, offline)
		})
	}
}

func TestOptionalBoolHelpMatchesAPlainBool(t *testing.T) {
	t.Parallel()
	var offline *bool
	fs := pflag.NewFlagSet("t", pflag.ContinueOnError)
	fs.Var(NewOptionalBool(&offline), "offline", "Use no network")

	f := fs.Lookup("offline")
	assert.Equal(t, "", f.DefValue)
	assert.Equal(t, "true", f.NoOptDefVal)
	assert.Equal(t, "      --offline[=true|false]   Use no network\n", fs.FlagUsages())

	require.NoError(t, fs.Parse([]string{"--offline=false"}))
	f.Value.(*OptionalBool).Reset()
	assert.Nil(t, offline)
}

//go:fix inline
func ptr[T any](v T) *T { return new(v) }
