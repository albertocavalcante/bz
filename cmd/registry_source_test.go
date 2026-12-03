package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingRegistry answers every request and counts them.
func countingRegistry(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(server.Close)
	return server, &hits
}

func registryConfig(url string) string {
	return "[network]\nregistry = \"" + url + "\"\n"
}

func registryCheck(t *testing.T, stdout string) DoctorCheck {
	t.Helper()
	var result DoctorResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &result), stdout)
	for _, check := range result.Checks {
		if check.Name == "registry_connectivity" {
			return check
		}
	}
	require.Fail(t, "no registry_connectivity check", stdout)
	return DoctorCheck{}
}

// Doctor checks the registry every other command would use, and says which
// layer chose it, instead of always reaching the public default.
func TestRun_DoctorChecksTheEffectiveRegistry(t *testing.T) {
	flagged, flaggedHits := countingRegistry(t)
	fromEnv, envHits := countingRegistry(t)
	fromProject, projectHits := countingRegistry(t)
	fromUser, userHits := countingRegistry(t)
	ws, userFile := configWorkspace(t, "", registryConfig(fromUser.URL))
	projectFile := filepath.Join(ws, ".bz.toml")
	resolvedProject, err := filepath.EvalSymlinks(ws)
	require.NoError(t, err)
	resolvedProject = filepath.Join(resolvedProject, ".bz.toml")

	tests := []struct {
		name       string
		project    bool
		env        string
		args       []string
		wantServer *httptest.Server
		wantHits   *atomic.Int32
		wantSource string
	}{
		{name: "user config", wantServer: fromUser, wantHits: userHits, wantSource: "user config " + userFile},
		{name: "project config beats user", project: true, wantServer: fromProject, wantHits: projectHits,
			wantSource: "project config " + resolvedProject},
		{name: "environment beats project", project: true, env: fromEnv.URL, wantServer: fromEnv, wantHits: envHits,
			wantSource: "environment BZ_REGISTRY"},
		{name: "flag beats environment", project: true, env: fromEnv.URL, args: []string{"--registry", flagged.URL},
			wantServer: flagged, wantHits: flaggedHits, wantSource: "flag --registry"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.project {
				require.NoError(t, os.WriteFile(projectFile, []byte(registryConfig(fromProject.URL)), 0o600))
				t.Cleanup(func() { _ = os.Remove(projectFile) })
			}
			t.Setenv("BZ_REGISTRY", tt.env)
			for _, hits := range []*atomic.Int32{flaggedHits, envHits, projectHits, userHits} {
				hits.Store(0)
			}

			stdout, _, _ := runCLI(t, append(tt.args, "doctor", "--format=json")...)

			check := registryCheck(t, stdout)
			assert.Equal(t, statusPass, check.Status, check.Message)
			assert.Equal(t, tt.wantSource, check.Source)
			assert.Equal(t, "Registry "+tt.wantServer.URL+" (set by "+tt.wantSource+") reachable", check.Message)
			assert.Equal(t, int32(1), tt.wantHits.Load(), "the effective registry gets the one check request")
			total := flaggedHits.Load() + envHits.Load() + projectHits.Load() + userHits.Load()
			assert.Equal(t, int32(1), total, "no other registry is contacted")
		})
	}
}

// A project file may set the registry for every command, and ping shows the file.
func TestRun_PingUsesTheProjectRegistryAndNamesItsFile(t *testing.T) {
	server, hits := countingRegistry(t)
	ws, _ := configWorkspace(t, registryConfig(server.URL), "")
	resolved, err := filepath.EvalSymlinks(ws)
	require.NoError(t, err)
	t.Setenv("BZ_REGISTRY", "")

	stdout, stderr, code := runCLI(t, "registry", "ping")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "Registry: "+server.URL+" (set by project config "+filepath.Join(resolved, ".bz.toml")+")\n")
	assert.Equal(t, int32(1), hits.Load())
}

func TestRun_PingRegistryGivenTwice(t *testing.T) {
	server, hits := countingRegistry(t)
	configWorkspace(t, "", "")
	t.Setenv("BZ_REGISTRY", "")

	stdout, stderr, code := runCLI(t, "--registry", server.URL, "registry", "ping", server.URL)

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: the registry is given twice: as the argument and with --registry\nhelp: drop one of them\n", stderr)
	assert.Zero(t, hits.Load())
}

// A registry URL with credentials is shown only through DisplayURL, wherever
// the registry came from.
func TestRun_RegistryCredentialsAreNeverPrinted(t *testing.T) {
	const secret = "S3CR3T"
	configWorkspace(t, "", "")
	t.Setenv("BZ_REGISTRY", "")

	for _, args := range [][]string{
		{"--registry", "https://user:" + secret + "@registry.invalid/", "--offline", "mod", "info", "rules_go"},
		{"--registry", "https://user:" + secret + "@", "mod", "info", "rules_go"},
		{"--registry", "https://user:" + secret + "@registry.invalid/", "doctor", "--format=json"},
	} {
		stdout, stderr, _ := runCLI(t, args...)
		assert.NotContains(t, stdout+stderr, secret, args)
	}
}

func TestRun_EmptyRegistryFlagIsRefused(t *testing.T) {
	configWorkspace(t, "", "")

	_, stderr, code := runCLI(t, "--registry=", "mod", "list")

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "invalid registry in flag --registry: empty registry URL")
}

// An explicit registry is never read from bz's cache, so an offline miss names
// where the registry was set and does not suggest filling the cache.
func TestRun_OfflineInfoOfAnExplicitRegistryNamesItsSource(t *testing.T) {
	ws, _ := configWorkspace(t, registryConfig("https://project.example"), "")
	resolved, err := filepath.EvalSymlinks(ws)
	require.NoError(t, err)
	t.Setenv("BZ_REGISTRY", "")

	_, stderr, code := runCLI(t, "--offline", "mod", "info", "rules_go")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "note: the registry https://project.example is set by project config "+filepath.Join(resolved, ".bz.toml")+
		", and bz's cache is not read for an explicitly chosen registry")
	assert.NotContains(t, stderr, "bz cache download")

	_, stderr, code = runCLI(t, "--offline", "--registry", "https://flag.example", "mod", "info", "rules_go@1.0.0")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "set by flag --registry")
	assert.NotContains(t, stderr, "bz cache download")
}
