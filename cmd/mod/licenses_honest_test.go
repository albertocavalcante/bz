package mod

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/testutil"
)

type licensesRun struct {
	json, check, summary, allowUnknown bool
	allow, deny                        string
}

// runLicensesCmd executes `mod licenses` against a registry built from modules
// (all declared as dependencies) after mutate has had a chance to damage it.
func runLicensesCmd(t *testing.T, modules map[string]testutil.TestModule, mutate func(registryDir string), o licensesRun) (stdout, stderr string, err error) {
	t.Helper()
	registryDir := testutil.SetupTestRegistry(t, modules)
	if mutate != nil {
		mutate(registryDir)
	}

	content := "module(name = \"demo\", version = \"1.0.0\")\n"
	for name, m := range modules {
		content += "bazel_dep(name = \"" + name + "\", version = \"" + m.Versions[0] + "\")\n"
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte(content), 0o644))
	t.Chdir(dir)

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	licensesFormat = cmdutil.FormatText
	if o.json {
		licensesFormat = cmdutil.FormatJSON
	}
	licensesCheck, licensesSummary, licensesAllowUnknown = o.check, o.summary, o.allowUnknown
	licensesAllow, licensesDeny = o.allow, o.deny
	t.Cleanup(func() {
		cli.Global.Registry = oldRegistry
		licensesFormat, licensesCheck, licensesSummary, licensesAllowUnknown = "text", false, false, false
		licensesAllow, licensesDeny = "", ""
		licensesCmd.SetOut(os.Stdout)
		licensesCmd.SetErr(os.Stderr)
	})

	var out, errOut bytes.Buffer
	licensesCmd.SetOut(&out)
	licensesCmd.SetErr(&errOut)
	err = licensesCmd.RunE(licensesCmd, nil)
	return out.String(), errOut.String(), err
}

func removeSource(module, version string) func(string) {
	return func(registryDir string) {
		_ = os.Remove(filepath.Join(registryDir, "modules", module, version, "source.json"))
	}
}

func TestLicensesCmd_CheckEvaluatesOnlySingleIdentifiers(t *testing.T) {
	const help = "\nhelp: --allow and --deny compare single license identifiers such as MIT; evaluate compound expressions by hand"
	tests := []struct {
		license, allow, deny string
		want                 string // exact error, empty when the check passes
	}{
		{"GPL-3.0", "", "gpl-3.0", "license policy violation: 1 of 1 modules failed the check\n  - m@1.0: \"GPL-3.0\" (denied by --deny)"},
		{"MIT", "MIT,Apache-2.0", "", ""},
		{"GPL-3.0", "MIT", "", "license policy violation: 1 of 1 modules failed the check\n  - m@1.0: \"GPL-3.0\" (not allowed by --allow)"},
		{"Apache-2.0 OR MIT", "", "MIT", "license policy violation: 1 of 1 modules failed the check\n  - m@1.0: \"Apache-2.0 OR MIT\" (" + reasonNotEvaluated + ")" + help},
		{"GPL-2.0+", "GPL-2.0", "", "license policy violation: 1 of 1 modules failed the check\n  - m@1.0: \"GPL-2.0+\" (" + reasonNotEvaluated + ")" + help},
		{"MIT/Apache-2.0", "MIT", "", "license policy violation: 1 of 1 modules failed the check\n  - m@1.0: \"MIT/Apache-2.0\" (" + reasonNotEvaluated + ")" + help},
		{"GPL-3.0,MIT", "", "GPL-3.0", "license policy violation: 1 of 1 modules failed the check\n  - m@1.0: \"GPL-3.0,MIT\" (" + reasonNotEvaluated + ")" + help},
		{"AND", "AND", "", "license policy violation: 1 of 1 modules failed the check\n  - m@1.0: \"AND\" (" + reasonNotEvaluated + ")" + help},
	}
	for _, tt := range tests {
		t.Run(tt.license, func(t *testing.T) {
			_, _, err := runLicensesCmd(t,
				map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}, License: tt.license}},
				nil, licensesRun{check: true, allow: tt.allow, deny: tt.deny})
			if tt.want == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.want)
		})
	}
}

func TestLicensesCmd_UnknownFailsCheckUnlessAccepted(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"known":   {Versions: []string{"1.0"}, License: "MIT"},
		"nolicen": {Versions: []string{"1.0"}},
	}

	_, _, err := runLicensesCmd(t, mods, nil, licensesRun{check: true, deny: "GPL-3.0"})
	require.EqualError(t, err, "license policy violation: 1 of 2 modules failed the check\n"+
		"  - nolicen@1.0: \"Unknown\" (license unknown; pass --allow-unknown to accept)")

	stdout, _, err := runLicensesCmd(t, mods, nil, licensesRun{check: true, deny: "GPL-3.0", allowUnknown: true})
	require.NoError(t, err)
	assert.Equal(t, "\u2713 1 of 2 module licenses satisfy the policy; 1 Unknown accepted by --allow-unknown\n", stdout)
}

func TestLicensesCmd_AllUnknownAcceptedIsNotReportedAsSatisfied(t *testing.T) {
	stdout, _, err := runLicensesCmd(t,
		map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}}}, nil,
		licensesRun{check: true, deny: "GPL-3.0", allowUnknown: true})
	require.NoError(t, err)
	assert.Equal(t, "No licenses were evaluated: all 1 modules are Unknown (accepted by --allow-unknown)\n", stdout)
}

func TestLicensesCmd_LookupFailureIsUncheckedNotUnknown(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"known":  {Versions: []string{"1.0"}, License: "MIT"},
		"broken": {Versions: []string{"1.0"}, License: "MIT"},
		"nolic":  {Versions: []string{"1.0"}},
	}
	damage := removeSource("broken", "1.0")

	t.Run("list text", func(t *testing.T) {
		stdout, _, err := runLicensesCmd(t, mods, damage, licensesRun{})
		require.EqualError(t, err, "could not check the license of 1 of 3 modules\n"+
			"help: check --registry and your network connection, then retry (see the unchecked list above)")
		assert.Equal(t, "Module  Version  License\n------  -------  -------\n"+
			"broken  1.0      unchecked\nknown   1.0      MIT\nnolic   1.0      Unknown\n\n"+
			"Summary: 1 MIT, 1 Unknown\n\n"+
			"unchecked (license lookup failed):\n  broken@1.0: fetch source.json: version not found\n", stdout)
	})

	t.Run("list json", func(t *testing.T) {
		stdout, _, err := runLicensesCmd(t, mods, damage, licensesRun{json: true})
		require.EqualError(t, err, "could not check the license of 1 of 3 modules\n"+
			`help: check --registry and your network connection, then retry (each failed module has an "error" field)`)

		var got LicensesOutput
		require.NoError(t, json.Unmarshal([]byte(stdout), &got))
		assert.Equal(t, 1, got.Unchecked)
		assert.Equal(t, map[string]int{"MIT": 1, "Unknown": 1}, got.Summary)
		require.Len(t, got.Modules, 3)
		assert.Equal(t, "broken", got.Modules[0].Name)
		assert.Empty(t, got.Modules[0].License)
		assert.NotEmpty(t, got.Modules[0].Error)
		assert.Equal(t, "Unknown", got.Modules[2].License)
	})

	t.Run("check fails even with allow-unknown", func(t *testing.T) {
		stdout, _, err := runLicensesCmd(t, mods, damage, licensesRun{check: true, allow: "MIT", allowUnknown: true})
		require.EqualError(t, err, "license policy violation: 1 of 3 modules failed the check\n"+
			"  - broken@1.0: license lookup failed: fetch source.json: version not found")
		assert.Empty(t, stdout)
	})

	t.Run("all unchecked prints no empty summary", func(t *testing.T) {
		stdout, _, err := runLicensesCmd(t, map[string]testutil.TestModule{"broken": {Versions: []string{"1.0"}, License: "MIT"}}, damage, licensesRun{})
		require.Error(t, err)
		assert.Equal(t, "Module  Version  License\n------  -------  -------\n"+
			"broken  1.0      unchecked\n\nunchecked (license lookup failed):\n  broken@1.0: fetch source.json: version not found\n", stdout)
	})
}

func TestLicensesCmd_NonStringLicenseIsUnchecked(t *testing.T) {
	damage := func(registryDir string) {
		path := filepath.Join(registryDir, "modules", "m", "1.0", "source.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"license": ["MIT"]}`), 0o644))
	}
	stdout, _, err := runLicensesCmd(t, map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}}}, damage, licensesRun{json: true})
	require.EqualError(t, err, "could not check the license of 1 of 1 modules\n"+
		`help: the registry's source.json is malformed for 1 of them; report it to the registry owner (each failed module has an "error" field)`)
	var got LicensesOutput
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.Equal(t, "source.json: license is not a string", got.Modules[0].Error)
}

func TestLicensesCmd_JSONComposesWithSummaryAndCheck(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0"}, License: "MIT"},
		"b": {Versions: []string{"1.0"}, License: "GPL-3.0"},
	}

	stdout, _, err := runLicensesCmd(t, mods, nil, licensesRun{json: true, summary: true})
	require.NoError(t, err)
	assert.JSONEq(t, `{"summary":{"MIT":1,"GPL-3.0":1},"unchecked":0,"overridden":0}`, stdout)

	stdout, _, err = runLicensesCmd(t, mods, nil, licensesRun{json: true, check: true, deny: "GPL-3.0"})
	require.EqualError(t, err, "license policy violation: 1 of 2 modules failed the check\n  - b@1.0: \"GPL-3.0\" (denied by --deny)")
	assert.JSONEq(t, `{
		"modules":[{"name":"a","version":"1.0","license":"MIT"},{"name":"b","version":"1.0","license":"GPL-3.0"}],
		"summary":{"MIT":1,"GPL-3.0":1},
		"unchecked":0,"overridden":0,
		"check":{"passed":false,"total":2,"unknown_accepted":0,"overridden_accepted":0,"violations":[{"name":"b","version":"1.0","license":"GPL-3.0","reason":"denied by --deny"}]}
	}`, stdout)

	stdout, _, err = runLicensesCmd(t, mods, nil, licensesRun{json: true, check: true, summary: true, allow: "MIT,GPL-3.0"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"summary":{"MIT":1,"GPL-3.0":1},"unchecked":0,"overridden":0,"check":{"passed":true,"total":2,"unknown_accepted":0,"overridden_accepted":0,"violations":[]}}`, stdout)
}

func TestLicensesCmd_EmptyWorkspaceJSONHasTheSameShape(t *testing.T) {
	for _, o := range []licensesRun{
		{json: true},
		{json: true, summary: true},
		{json: true, check: true, deny: "GPL-3.0"},
	} {
		stdout, _, err := runLicensesCmd(t, map[string]testutil.TestModule{}, nil, o)
		require.NoError(t, err)
		switch {
		case o.check:
			assert.JSONEq(t, `{"modules":[],"summary":{},"unchecked":0,"overridden":0,"check":{"passed":true,"total":0,"unknown_accepted":0,"overridden_accepted":0,"violations":[]}}`, stdout)
		case o.summary:
			assert.JSONEq(t, `{"summary":{},"unchecked":0,"overridden":0}`, stdout)
		default:
			assert.JSONEq(t, `{"modules":[],"summary":{},"unchecked":0,"overridden":0}`, stdout)
		}
	}
}

func TestLicensesCmd_TerminalEscapesInLicenseAreQuoted(t *testing.T) {
	mods := map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}, License: "MIT\x1b[31m"}}

	stdout, _, err := runLicensesCmd(t, mods, nil, licensesRun{})
	require.NoError(t, err)
	assert.Equal(t, "Module  Version  License\n------  -------  -------\n"+
		"m       1.0      \"MIT\\x1b[31m\"\n\nSummary: 1 \"MIT\\x1b[31m\"\n", stdout)

	stdout, _, err = runLicensesCmd(t, mods, nil, licensesRun{summary: true})
	require.NoError(t, err)
	assert.Equal(t, "License        Count\n-------        -----\n\"MIT\\x1b[31m\"  1\n", stdout)
}

func TestLicensesCmd_NoAssertionAndUnknownValuesAreUnknown(t *testing.T) {
	for _, value := range []string{"NOASSERTION", "unknown"} {
		t.Run(value, func(t *testing.T) {
			_, _, err := runLicensesCmd(t, map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}, License: value}}, nil,
				licensesRun{check: true, deny: "GPL-3.0-only"})
			require.EqualError(t, err, "license policy violation: 1 of 1 modules failed the check\n"+
				"  - m@1.0: \"Unknown\" (license unknown; pass --allow-unknown to accept)")
		})
	}
}

func TestLicensesCmd_DeprecatedIDDoesNotMatchCurrentIDs(t *testing.T) {
	_, _, err := runLicensesCmd(t, map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}, License: "GPL-3.0-or-later"}}, nil,
		licensesRun{check: true, deny: "GPL-3.0"})
	require.NoError(t, err, "identifiers match exactly; the docs tell users to deny the current IDs")

	_, _, err = runLicensesCmd(t, map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}, License: "GPL-3.0-or-later"}}, nil,
		licensesRun{check: true, deny: "GPL-3.0-only,GPL-3.0-or-later"})
	require.EqualError(t, err, "license policy violation: 1 of 1 modules failed the check\n  - m@1.0: \"GPL-3.0-or-later\" (denied by --deny)")
}

func TestLicensesCmd_NoneIsItsOwnStatusAndNeverAccepted(t *testing.T) {
	mods := map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}, License: "NONE"}}

	stdout, _, err := runLicensesCmd(t, mods, nil, licensesRun{})
	require.NoError(t, err)
	assert.Equal(t, "Module  Version  License\n------  -------  -------\nm       1.0      NONE\n\nSummary: 1 NONE\n", stdout)

	const want = "license policy violation: 1 of 1 modules failed the check\n  - m@1.0: \"NONE\" (the module declares it has no license)"
	for _, o := range []licensesRun{
		{check: true, deny: "GPL-3.0-only"},
		{check: true, deny: "GPL-3.0-only", allowUnknown: true},
		{check: true, allow: "NONE", allowUnknown: true},
	} {
		_, _, err = runLicensesCmd(t, mods, nil, o)
		require.EqualError(t, err, want)
	}

	stdout, _, err = runLicensesCmd(t, mods, nil, licensesRun{json: true})
	require.NoError(t, err)
	assert.JSONEq(t, `{"modules":[{"name":"m","version":"1.0","license":"NONE"}],"summary":{"NONE":1},"unchecked":0,"overridden":0}`, stdout)
}

func TestLicensesCmd_UncheckedHelpSeparatesFetchFromMalformed(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"gone": {Versions: []string{"1.0"}, License: "MIT"},
		"bad":  {Versions: []string{"1.0"}, License: "MIT"},
	}
	damage := func(registryDir string) {
		removeSource("gone", "1.0")(registryDir)
		require.NoError(t, os.WriteFile(filepath.Join(registryDir, "modules", "bad", "1.0", "source.json"), []byte(`{"license": 7}`), 0o644))
	}
	_, _, err := runLicensesCmd(t, mods, damage, licensesRun{})
	require.EqualError(t, err, "could not check the license of 2 of 2 modules\n"+
		"help: check --registry and your network connection, then retry; the registry's source.json is malformed for 1 of them; report it to the registry owner (see the unchecked list above)")

	_, _, err = runLicensesCmd(t, mods, damage, licensesRun{check: true, allow: "MIT"})
	require.EqualError(t, err, "license policy violation: 2 of 2 modules failed the check\n"+
		"  - bad@1.0: license data is malformed: source.json: license is not a string\n"+
		"  - gone@1.0: license lookup failed: fetch source.json: version not found")
}

func TestLicensesCmd_LowercaseNoneIsStillNone(t *testing.T) {
	_, _, err := runLicensesCmd(t, map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}, License: "none"}}, nil,
		licensesRun{check: true, deny: "GPL-3.0-only", allowUnknown: true})
	require.EqualError(t, err, "license policy violation: 1 of 1 modules failed the check\n  - m@1.0: \"none\" (the module declares it has no license)")
}

func TestLicensesCmd_MalformedSourceJSONIsUncheckedAndTaggedInJSON(t *testing.T) {
	damage := func(registryDir string) {
		require.NoError(t, os.WriteFile(filepath.Join(registryDir, "modules", "m", "1.0", "source.json"), []byte(`{not json`), 0o644))
	}
	stdout, _, err := runLicensesCmd(t, map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}}}, damage, licensesRun{json: true})
	require.Error(t, err)
	var got LicensesOutput
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.Equal(t, "malformed", got.Modules[0].ErrorKind)
	assert.Contains(t, got.Modules[0].Error, "parse source.json:")

	stdout, _, err = runLicensesCmd(t, map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}}}, removeSource("m", "1.0"), licensesRun{json: true})
	require.Error(t, err)
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.Equal(t, "fetch", got.Modules[0].ErrorKind)
}
