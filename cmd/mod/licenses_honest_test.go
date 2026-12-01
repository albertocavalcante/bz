package mod

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/testutil"
)

type licensesRun struct {
	json, check, summary, allowUnknown bool
	allow, deny                        string
}

// runLicenses executes `mod licenses` against a registry built from modules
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

	oldRegistry := registryFlag
	registryFlag = registryDir
	licensesJSON, licensesCheck, licensesSummary, licensesAllowUnknown = o.json, o.check, o.summary, o.allowUnknown
	licensesAllow, licensesDeny = o.allow, o.deny
	t.Cleanup(func() {
		registryFlag = oldRegistry
		licensesJSON, licensesCheck, licensesSummary, licensesAllowUnknown = false, false, false, false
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

func TestLicensesCmd_CheckExpressions(t *testing.T) {
	tests := []struct {
		name         string
		license      string
		allow, deny  string
		wantProblem  string
		wantViolated bool
	}{
		{"deny matches single id", "GPL-3.0", "", "GPL-3.0", "denied by --deny", true},
		{"deny matches inside OR", "Apache-2.0 OR MIT", "", "MIT", "denied by --deny", true},
		{"deny matches inside AND", "Apache-2.0 AND GPL-3.0", "", "gpl-3.0", "denied by --deny", true},
		{"deny no match", "Apache-2.0 OR MIT", "", "GPL-3.0", "", false},
		{"allow satisfied by one OR branch", "GPL-3.0 OR MIT", "MIT", "", "", false},
		{"allow needs every AND term", "MIT AND GPL-3.0", "MIT", "", "not allowed by --allow", true},
		{"allow with parentheses", "(MIT OR GPL-3.0) AND Apache-2.0", "MIT,Apache-2.0", "", "", false},
		{"WITH exception falls back to base id", "GPL-2.0 WITH Classpath-exception-2.0", "GPL-2.0", "", "", false},
		{"not an SPDX expression", "see LICENSE file", "MIT", "", "not a valid SPDX expression: unexpected LICENSE", true},
		{"unbalanced parenthesis", "(MIT", "MIT", "", "not a valid SPDX expression: missing )", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, stderr, err := runLicensesCmd(t,
				map[string]testutil.TestModule{"m": {Versions: []string{"1.0"}, License: tt.license}},
				nil, licensesRun{check: true, allow: tt.allow, deny: tt.deny})
			if !tt.wantViolated {
				require.NoError(t, err)
				assert.Empty(t, stderr)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "m@1.0")
			assert.Contains(t, err.Error(), "("+tt.wantProblem+")")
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
		"  - nolicen@1.0: Unknown (license unknown; pass --allow-unknown to accept)")

	stdout, _, err := runLicensesCmd(t, mods, nil, licensesRun{check: true, deny: "GPL-3.0", allowUnknown: true})
	require.NoError(t, err)
	assert.Contains(t, stdout, "1 of 2 module licenses satisfy the policy; 1 Unknown accepted by --allow-unknown")
	assert.NotContains(t, stdout, "All")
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
		require.EqualError(t, err, "could not check the license of 1 of 3 modules")
		assert.Contains(t, stdout, "broken  1.0      unchecked")
		assert.Contains(t, stdout, "nolic   1.0      Unknown")
		assert.Contains(t, stdout, "1 of 3 modules unchecked")
		assert.Contains(t, stdout, "broken@1.0: fetch source.json:")
	})

	t.Run("list json", func(t *testing.T) {
		stdout, stderr, err := runLicensesCmd(t, mods, damage, licensesRun{json: true})
		require.Error(t, err)
		assert.True(t, cmdutil.IsAlreadyReported(err))
		assert.Equal(t, "Error: could not check the license of 1 of 3 modules\n", stderr)

		var got LicensesOutput
		require.NoError(t, json.Unmarshal([]byte(stdout), &got))
		assert.Equal(t, 1, got.Unchecked)
		assert.Equal(t, map[string]int{"MIT": 1, "Unknown": 1}, got.Summary)
		require.Len(t, got.Modules, 3)
		assert.Equal(t, "broken", got.Modules[0].Name)
		assert.Empty(t, got.Modules[0].License)
		assert.NotEmpty(t, got.Modules[0].Error)
		assert.Equal(t, "Unknown", got.Modules[2].License)
		assert.Empty(t, got.Modules[2].Error)
	})

	t.Run("check fails even with allow-unknown", func(t *testing.T) {
		stdout, _, err := runLicensesCmd(t, mods, damage, licensesRun{check: true, allow: "MIT", allowUnknown: true})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "1 of 3 modules failed the check")
		assert.Contains(t, err.Error(), "broken@1.0: license lookup failed: fetch source.json:")
		assert.NotContains(t, stdout, "satisfy")
	})
}

func TestLicensesCmd_JSONComposesWithSummaryAndCheck(t *testing.T) {
	mods := map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0"}, License: "MIT"},
		"b": {Versions: []string{"1.0"}, License: "GPL-3.0"},
	}

	stdout, _, err := runLicensesCmd(t, mods, nil, licensesRun{json: true, summary: true})
	require.NoError(t, err)
	assert.JSONEq(t, `{"summary":{"MIT":1,"GPL-3.0":1}}`, stdout)

	stdout, stderr, err := runLicensesCmd(t, mods, nil, licensesRun{json: true, check: true, deny: "GPL-3.0"})
	require.Error(t, err)
	assert.True(t, cmdutil.IsAlreadyReported(err))
	assert.Equal(t, "Error: license policy violation: 1 of 2 modules failed the check\n  - b@1.0: GPL-3.0 (denied by --deny)\n", stderr)
	assert.JSONEq(t, `{
		"modules":[{"name":"a","version":"1.0","license":"MIT"},{"name":"b","version":"1.0","license":"GPL-3.0"}],
		"summary":{"MIT":1,"GPL-3.0":1},
		"check":{"passed":false,"total":2,"violations":[{"name":"b","version":"1.0","license":"GPL-3.0","reason":"denied by --deny"}]}
	}`, stdout)

	stdout, _, err = runLicensesCmd(t, mods, nil, licensesRun{json: true, check: true, summary: true, allow: "MIT,GPL-3.0"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"summary":{"MIT":1,"GPL-3.0":1},"check":{"passed":true,"total":2}}`, stdout)
}
