package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
)

// fakeBazel puts a bazel on PATH that records each call in the returned file,
// and makes doctor use the real command runner (the test binary's default
// finds no bazel).
func fakeBazel(t *testing.T) (calls string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake bazel")
	}
	bin := t.TempDir()
	calls = filepath.Join(t.TempDir(), "calls")
	script := "#!/bin/sh\necho \"$@\" >> '" + calls + "'\necho 'bazel 8.4.1'\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "bazel"), []byte(script), 0o755))
	t.Setenv("PATH", bin)
	oldRunner := commandRunner
	commandRunner = &RealCommandRunner{}
	t.Cleanup(func() { commandRunner = oldRunner })
	return calls
}

// onlineRegistry points doctor's registry check at a local server.
func onlineRegistry(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	t.Cleanup(server.Close)
	oldURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldURL })
}

// resolved returns dir with symlinks resolved: doctor finds the workspace
// from the working directory, which the operating system reports that way
// (/var is a link on macOS).
func resolved(t *testing.T, dir string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	return dir
}

func doctorChecks(t *testing.T, stdout string) map[string]DoctorCheck {
	t.Helper()
	var result DoctorResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &result))
	byName := map[string]DoctorCheck{}
	for _, c := range result.Checks {
		byName[c.Name] = c
	}
	return byName
}

// By default doctor reads the pinned version and never starts bazel, which
// Bazelisk may answer by downloading a release.
func TestDoctor_DoesNotRunBazelByDefault(t *testing.T) {
	ws, _ := configWorkspace(t, "", "")
	ws = resolved(t, ws)
	calls := fakeBazel(t)
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".bazelversion"), []byte("8.4.1\n"), 0o644))
	t.Setenv("USE_BAZEL_VERSION", "")
	t.Setenv("BZ_OFFLINE", "0")
	onlineRegistry(t)

	for _, format := range []string{"text", "json"} {
		stdout, stderr, _ := runCLI(t, "doctor", "--format="+format)
		assert.Empty(t, stderr)
		assert.NoFileExists(t, calls, "bazel was run by doctor --format=%s", format)
		if format == "json" {
			checks := doctorChecks(t, stdout)
			assert.Equal(t, "Bazel 8.4.1 selected by "+filepath.Join(ws, ".bazelversion"), checks["bazel_version"].Message)
			assert.Equal(t, DoctorCheck{Name: "bazel_runs", Status: statusSkipped, Message: "bazel --version not run; pass --run-bazel"}, checks["bazel_runs"])
		} else {
			assert.Contains(t, stdout, "not run; pass --run-bazel to check that it starts")
		}
	}
}

func TestDoctor_RunBazelRunsIt(t *testing.T) {
	ws, _ := configWorkspace(t, "", "")
	ws = resolved(t, ws)
	calls := fakeBazel(t)
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".bazelversion"), []byte("8.4.1\n"), 0o644))
	t.Setenv("USE_BAZEL_VERSION", "")
	t.Setenv("BZ_OFFLINE", "0")
	onlineRegistry(t)

	stdout, stderr, _ := runCLI(t, "doctor", "--run-bazel", "--format=json")

	assert.Empty(t, stderr)
	got, err := os.ReadFile(calls)
	require.NoError(t, err)
	assert.Equal(t, "--version\n", string(got))
	checks := doctorChecks(t, stdout)
	assert.Equal(t, DoctorCheck{Name: "bazel_runs", Status: statusPass, Message: "bazel --version reports 8.4.1"}, checks["bazel_runs"])
}

// --run-bazel is refused in offline mode from every source, naming it; it
// fails before any check runs or bazel starts.
func TestDoctor_RunBazelRefusedOffline(t *testing.T) {
	const help = "help: pass --offline=false for this run if network access is allowed (doctor then also pings the registry), or drop --run-bazel\n"
	for _, tc := range []struct {
		name   string
		args   []string
		env    map[string]string
		config func(t *testing.T) (project, user string, system bool)
		source string
		help   string
	}{
		{name: "flag", args: []string{"--offline"}, source: "flag --offline", help: "help: drop --offline or --run-bazel\n"},
		{name: "environment", env: map[string]string{"BZ_OFFLINE": "1"}, source: "environment BZ_OFFLINE", help: help},
		{name: "user config", source: "user config %USER%", help: help,
			config: func(*testing.T) (string, string, bool) { return "", "[network]\nmode = \"offline\"\n", false }},
		{name: "project config", source: "project config %PROJECT%", help: help,
			config: func(*testing.T) (string, string, bool) { return "[network]\nmode = \"offline\"\n", "", false }},
		{name: "system config", source: "system config %SYSTEM%", help: help,
			config: func(*testing.T) (string, string, bool) { return "", "", true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var project, user string
			var system bool
			if tc.config != nil {
				project, user, system = tc.config(t)
			}
			ws, userFile := configWorkspace(t, project, user)
			calls := fakeBazel(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			source := tc.source
			replace := map[string]string{"%USER%": userFile, "%PROJECT%": filepath.Join(resolved(t, ws), ".bz.toml")}
			if system {
				env := bzconfig.OSEnvironment().Isolated(filepath.Dir(filepath.Dir(userFile)))
				env.SystemConfigPath = filepath.Join(t.TempDir(), "config.toml")
				require.NoError(t, os.WriteFile(env.SystemConfigPath, []byte("[network]\nmode = \"offline\"\n"), 0o644))
				env = env.WithEnv(map[string]string{"BZ_TRUSTED_CONFIG_DIRS": filepath.Dir(env.SystemConfigPath)})
				t.Cleanup(cli.SetEnvironment(env))
				replace["%SYSTEM%"] = env.SystemConfigPath
			}
			for k, v := range replace {
				source = strings.ReplaceAll(source, k, v)
			}

			stdout, stderr, code := runCLI(t, append([]string{"doctor", "--run-bazel"}, tc.args...)...)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: --run-bazel cannot be used in offline mode\n"+
				"note: offline mode is set by "+source+"; running bazel lets Bazelisk download the release this checkout selects\n"+
				tc.help, stderr)
			assert.NoFileExists(t, calls)
		})
	}
}

// When the configuration does not load the mode is unknown: doctor still
// diagnoses, and does not run bazel.
func TestDoctor_RunBazelWithInvalidConfigIsSkipped(t *testing.T) {
	configWorkspace(t, "", "")
	calls := fakeBazel(t)
	t.Setenv("BZ_OFFLINE", "maybe")

	stdout, _, _ := runCLI(t, "doctor", "--run-bazel", "--format=json")

	assert.Equal(t, DoctorCheck{Name: "bazel_runs", Status: statusSkipped,
		Message: "bazel --version not run: the network mode is unknown because the configuration did not load (see the config check)"},
		doctorChecks(t, stdout)["bazel_runs"])
	assert.NoFileExists(t, calls)
}

// Every path doctor prints has one form: from a symlinked working directory,
// the workspace root is the resolved one.
func TestDoctor_PathsAreSymlinkResolved(t *testing.T) {
	configWorkspace(t, "", "")
	target := resolved(t, t.TempDir())
	require.NoError(t, os.WriteFile(filepath.Join(target, "MODULE.bazel"), []byte(`module(name = "test", version = "1.0.0")`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(target, ".bazelversion"), []byte("8.4.1\n"), 0o644))
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("cannot create a symlink:", err)
	}
	t.Chdir(link)
	t.Setenv("USE_BAZEL_VERSION", "")
	t.Setenv("BZ_OFFLINE", "1")

	stdout, _, _ := runCLI(t, "doctor", "--format=json")

	checks := doctorChecks(t, stdout)
	assert.Equal(t, "MODULE.bazel found ("+filepath.Join(target, "MODULE.bazel")+")", checks["module_bazel"].Message)
	assert.Equal(t, "Bazel 8.4.1 selected by "+filepath.Join(target, ".bazelversion"), checks["bazel_version"].Message)
}
