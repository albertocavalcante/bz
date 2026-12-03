package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/albertocavalcante/bz/internal/testutil"
)

func licensesProject(t *testing.T) string {
	t.Helper()
	reg := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}, License: "Apache-2.0"},
		"gazelle":  {Versions: []string{"0.38.0"}, License: "GPL-3.0-only"},
	})
	writeWorkspace(t, map[string]string{
		"MODULE.bazel": "module(name = \"app\", version = \"1.0\")\n" +
			"bazel_dep(name = \"rules_go\", version = \"0.50.1\")\n" +
			"bazel_dep(name = \"gazelle\", version = \"0.38.0\")\n",
	})
	return reg
}

func TestLicenses_PolicyFlagsImplyCheck(t *testing.T) {
	reg := licensesProject(t)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"deny", []string{"--deny=GPL-3.0-only"}, "denied by --deny"},
		{"deny repeated", []string{"--deny=GPL-3.0-only", "--deny=MIT"}, "denied by --deny"},
		{"allow", []string{"--allow=Apache-2.0"}, "not allowed by --allow"},
		{"allow repeated", []string{"--allow=Apache-2.0", "--allow=MIT"}, "not allowed by --allow"},
		{"allow comma", []string{"--allow=Apache-2.0,MIT"}, "not allowed by --allow"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := runCLI(t, append([]string{"mod", "licenses", "--registry", reg}, tt.args...)...)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, "Error: license policy violation: 1 of 2 modules failed the check\n"+
				"  - gazelle@0.38.0: \"GPL-3.0-only\" ("+tt.want+")\n")
		})
	}
}

func TestLicenses_FlagErrors(t *testing.T) {
	reg := licensesProject(t)
	const usage = "Run 'bz mod licenses --help' for usage.\n"
	const notALicense = "help: use --allow-unknown to accept modules whose license is unknown\n"

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"check", []string{"--check"}, "Error: unknown flag: --check\n" + usage},
		{"check with a policy", []string{"--check", "--allow=MIT"}, "Error: unknown flag: --check\n" + usage},
		{"allow-unknown alone", []string{"--allow-unknown"},
			"Error: --allow-unknown applies to a license check: add --allow or --deny\n"},
		{"allow-overridden alone", []string{"--allow-overridden"},
			"Error: --allow-overridden applies to a license check: add --allow or --deny\n"},
		{"allow Unknown", []string{"--allow=MIT,Unknown"},
			"Error: --allow cannot list \"Unknown\": it is not a license\n" + notALicense},
		{"deny NONE", []string{"--deny=none"},
			"Error: --deny cannot list \"none\": it is not a license\n" + notALicense},
		{"allow NOASSERTION", []string{"--allow", "MIT", "--allow=NOASSERTION"},
			"Error: --allow cannot list \"NOASSERTION\": it is not a license\n" + notALicense},
		{"allow empty", []string{"--allow="},
			"Error: invalid --allow \"\": want at least one license identifier\nhelp: for example --allow=MIT,Apache-2.0\n"},
		{"allow blank items", []string{"--allow= , "},
			"Error: invalid --allow \"\": want at least one license identifier\nhelp: for example --allow=MIT,Apache-2.0\n"},
		{"deny empty", []string{"--deny="},
			"Error: invalid --deny \"\": want at least one license identifier\nhelp: for example --deny=GPL-3.0-only\n"},
		{"allow empty and deny empty", []string{"--allow=", "--deny="},
			"Error: invalid --allow \"\": want at least one license identifier\nhelp: for example --allow=MIT,Apache-2.0\n"},
		{"empty allow beside allow-unknown", []string{"--allow=", "--allow-unknown"},
			"Error: invalid --allow \"\": want at least one license identifier\nhelp: for example --allow=MIT,Apache-2.0\n"},
		{"empty allow beside a deny", []string{"--allow=", "--deny=GPL-3.0-only"},
			"Error: invalid --allow \"\": want at least one license identifier\nhelp: for example --allow=MIT,Apache-2.0\n"},
		{"summary", []string{"--summary"},
			"Error: unknown flag: --summary\n" +
				"help: the summary already ends the text output, and is the \"summary\" field with --format=json\n" + usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := runCLI(t, append([]string{"mod", "licenses", "--registry", reg}, tt.args...)...)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Equal(t, tt.want, stderr)
		})
	}
}
