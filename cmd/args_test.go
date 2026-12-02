package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Positional arguments are checked before any hook, so a stray word fails
// before configuration is read or any work starts.
func TestStrayArgumentsAreRejectedForEveryNoArgumentCommand(t *testing.T) {
	t.Setenv("BZ_OFFLINE", "not-a-bool") // a broken environment must not be reported instead
	for _, path := range []string{
		"audit", "cache stats", "cache verify", "doctor", "init", "mod graph", "mod licenses",
		"mod list", "mod outdated", "mod stats", "sbom", "version",
	} {
		t.Run(path, func(t *testing.T) {
			args := append(strings.Fields(path), "false")
			stdout, stderr, code := runCLI(t, args...)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: unexpected argument \"false\": \"bz "+path+"\" takes no arguments\n"+
				"help: a bool flag takes a value only after \"=\", for example --offline=false\n", stderr)
		})
	}
}

func TestBoolFlagFollowedByAWordLeavesAStrayArgument(t *testing.T) {
	_, stderr, code := runCLI(t, "mod", "list", "--offline", "false")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: unexpected argument \"false\": \"bz mod list\" takes no arguments\n"+
		"help: a bool flag takes a value only after \"=\", for example --offline=false\n", stderr)
}

func TestOtherStrayWordsPointToHelp(t *testing.T) {
	_, stderr, code := runCLI(t, "mod", "stats", "protobuf")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: unexpected argument \"protobuf\": \"bz mod stats\" takes no arguments\n"+
		"help: run 'bz mod stats --help' for usage\n", stderr)
}

func TestWhyNeedsExactlyOneModule(t *testing.T) {
	_, stderr, code := runCLI(t, "mod", "why")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: missing module: \"bz mod why\" takes one module name\nhelp: for example bz mod why protobuf\n", stderr)

	_, stderr, code = runCLI(t, "mod", "why", "a", "b")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: unexpected argument \"b\": \"bz mod why\" takes one module name\nhelp: run 'bz mod why --help' for usage\n", stderr)
}

func TestDownloadAllTakesNoModules(t *testing.T) {
	stdout, stderr, code := runCLI(t, "cache", "download", "--all", "rules_go", "gazelle")

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: --all downloads every module in the registry, so it takes no module arguments (got \"rules_go\", \"gazelle\")\n"+
		"help: drop --all to download only these modules\n", stderr)
}

// "--force false" and "--offline false" leave "false" as an argument; the name-taking
// commands refuse it instead of treating it as a module and reporting success.
func TestNameTakingCommandsRefuseTheWordsOfABoolValue(t *testing.T) {
	for _, tt := range []struct {
		args []string
		path string
	}{
		{[]string{"cache", "clear", "--force", "false"}, "bz cache clear"},
		{[]string{"cache", "download", "--all", "true"}, "bz cache download"},
		{[]string{"mod", "update", "--offline", "false"}, "bz mod update"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			stdout, stderr, code := runCLI(t, tt.args...)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: unexpected argument \""+tt.args[3]+"\": \""+tt.path+"\" takes module names\n"+
				"help: a bool flag takes a value only after \"=\", for example --offline=false\n", stderr)
		})
	}
}

// A bool flag takes a value only after "=", so "--offline false" leaves
// "false" behind. Every command that takes a name, query or URL must refuse
// it instead of searching for, adding or pinging "false".
func TestBoolWordsAreRejectedByEveryArgumentTakingCommand(t *testing.T) {
	const help = "help: a bool flag takes a value only after \"=\", for example --offline=false\n"
	tests := []struct {
		path  string
		args  []string // after the command path
		takes string
	}{
		{"mod search", []string{"--offline", "false"}, "takes one query name"},
		{"mod info", []string{"--offline", "false"}, "takes one module name"},
		{"mod why", []string{"--offline", "false"}, "takes one module name"},
		{"mod add", []string{"--offline", "false"}, "takes module names"},
		{"mod rm", []string{"--offline", "false"}, "takes module names"},
		{"mod sync", []string{"--offline", "false"}, "takes at most one workflow"},
		{"registry ping", []string{"--offline", "false"}, "takes at most one registry"},
		{"mod search", []string{"rules", "--offline", "true"}, "takes one query name"},
		{"mod add", []string{"rules_go@0.50.1", "--dry-run", "false"}, "takes module names"},
		{"registry ping", []string{"--offline", "FALSE"}, "takes at most one registry"},
	}
	for _, tt := range tests {
		t.Run(tt.path+" "+strings.Join(tt.args, " "), func(t *testing.T) {
			word := tt.args[len(tt.args)-1]
			stdout, stderr, code := runCLI(t, append(strings.Fields(tt.path), tt.args...)...)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: unexpected argument \""+word+"\": \"bz "+tt.path+"\" "+tt.takes+"\n"+help, stderr)
		})
	}
}

func TestMissingArgumentsNameTheExpectedKind(t *testing.T) {
	for _, tt := range []struct{ path, want string }{
		{"mod search", "missing query: \"bz mod search\" takes one query name\nhelp: for example bz mod search rules\n"},
		{"mod info", "missing module: \"bz mod info\" takes one module name\nhelp: for example bz mod info rules_go\n"},
		{"mod add", "missing module: \"bz mod add\" takes one or more module names\nhelp: for example bz mod add rules_go@0.50.1\n"},
		{"mod rm", "missing module: \"bz mod rm\" takes one or more module names\nhelp: for example bz mod rm rules_go\n"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			_, stderr, code := runCLI(t, strings.Fields(tt.path)...)
			assert.Equal(t, 1, code)
			assert.Equal(t, "Error: "+tt.want, stderr)
		})
	}
	for _, path := range []string{"mod sync", "registry ping"} {
		_, stderr, code := runCLI(t, append(strings.Fields(path), "a", "b")...)
		assert.Equal(t, 1, code, path)
		assert.Contains(t, stderr, "unexpected argument \"b\"", path)
	}
}
