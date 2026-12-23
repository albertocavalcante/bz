package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/testutil"
)

// configWorkspace creates a workspace directory (with MODULE.bazel), makes
// it the working directory and isolates the user config under a fresh
// XDG_CONFIG_HOME. It returns the workspace and user config file paths.
func configWorkspace(t *testing.T, project, user string) (ws, userFile string) {
	t.Helper()
	ws = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(ws, "MODULE.bazel"), []byte(`module(name = "test", version = "1.0.0")`+"\n"), 0o644))
	if project != "" {
		require.NoError(t, os.WriteFile(filepath.Join(ws, ".bz.toml"), []byte(project), 0o644))
	}
	configHome := t.TempDir()
	userFile = filepath.Join(configHome, "bz", "config.toml")
	if user != "" {
		require.NoError(t, os.MkdirAll(filepath.Dir(userFile), 0o755))
		require.NoError(t, os.WriteFile(userFile, []byte(user), 0o644))
	}
	t.Cleanup(cli.SetEnvironment(bzconfig.OSEnvironment().Isolated(configHome)))
	t.Chdir(ws)
	return ws, userFile
}

// TestRun_ConfigFilesAreRead proves the user and project files are loaded
// (earlier releases read only ./.bzconfig.toml).
func TestRun_ConfigFilesAreRead(t *testing.T) {
	// The project file path is reported symlink-resolved (macOS /var, /tmp).
	resolved := func(path string) string {
		p, err := filepath.EvalSymlinks(path)
		require.NoError(t, err)
		return p
	}
	disabled := func(layer, file string) string {
		return "Error: command \"audit\" is disabled: listed as \"audit\" in [commands] disabled (" + layer + " config " + file + ")\n"
	}
	t.Run("user file offline mode", func(t *testing.T) {
		_, userFile := configWorkspace(t, "", "[network]\nmode = \"offline\"\n")
		_, stderr, code := runCLI(t, "audit")
		assert.Equal(t, 1, code)
		assert.Equal(t, "Error: 'bz audit' requires network access to query OSV database and cannot run in offline mode\n"+
			"note: offline mode is set by user config "+userFile+"\n"+
			`help: set [network] mode = "online" in that file, or pass --offline=false for this run`+"\n", stderr)
	})
	t.Run("user file disables a command", func(t *testing.T) {
		_, userFile := configWorkspace(t, "", "[commands]\ndisabled = [\"audit\"]\n")
		_, stderr, code := runCLI(t, "audit")
		assert.Equal(t, 1, code)
		assert.Equal(t, disabled("user", userFile), stderr)
	})
	t.Run("project file found from a subdirectory", func(t *testing.T) {
		ws, _ := configWorkspace(t, "[commands]\ndisabled = [\"audit\"]\n", "")
		sub := filepath.Join(ws, "pkg", "sub")
		require.NoError(t, os.MkdirAll(sub, 0o755))
		t.Chdir(sub)
		_, stderr, code := runCLI(t, "audit")
		assert.Equal(t, 1, code)
		assert.Equal(t, disabled("project", filepath.Join(resolved(ws), ".bz.toml")), stderr)
	})
	t.Run("legacy project file name", func(t *testing.T) {
		ws, _ := configWorkspace(t, "", "")
		require.NoError(t, os.WriteFile(filepath.Join(ws, ".bzconfig.toml"), []byte("[commands]\ndisabled = [\"audit\"]\n"), 0o644))
		_, stderr, code := runCLI(t, "audit")
		assert.Equal(t, 1, code)
		assert.Equal(t, disabled("project", filepath.Join(resolved(ws), ".bzconfig.toml")), stderr)
	})
}

func TestRun_UnknownConfigKeyWarns(t *testing.T) {
	ws, _ := configWorkspace(t, "[network]\nregistery = \"https://typo.example\"\n", "")
	if resolved, err := filepath.EvalSymlinks(ws); err == nil {
		ws = resolved
	}

	_, stderr, code := runCLI(t, "version")
	assert.Equal(t, 0, code)
	assert.Equal(t, "Warning: project config "+filepath.Join(ws, ".bz.toml")+`: unknown key "network.registery" ignored`+"\n"+
		`help: did you mean "network.registry"?`+"\n", stderr)
}

func TestRun_BothProjectFileNamesIsAnError(t *testing.T) {
	ws, _ := configWorkspace(t, "[network]\nmode = \"offline\"\n", "")
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".bzconfig.toml"), []byte(""), 0o644))
	if resolved, err := filepath.EvalSymlinks(ws); err == nil {
		ws = resolved
	}
	msg := "both " + filepath.Join(ws, ".bz.toml") + " and " + filepath.Join(ws, ".bzconfig.toml") + " exist; keep only one (.bz.toml is preferred)\n"

	_, stderr, code := runCLI(t, "mod", "list")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: "+msg, stderr)

	// version still works so the problem can be diagnosed.
	_, stderr, code = runCLI(t, "version")
	assert.Equal(t, 0, code)
	assert.Equal(t, "Warning: "+msg, stderr)
}

// TestRun_InvalidConfigWithDisabledListFailsClosed: an invalid value must not
// make the [commands] disabled list disappear; the command does not run.
func TestRun_InvalidConfigWithDisabledListFailsClosed(t *testing.T) {
	_, userFile := configWorkspace(t, "", "[network]\nmode = \"ofline\"\n\n[commands]\ndisabled = [\"audit\"]\n")

	_, stderr, code := runCLI(t, "audit")
	assert.Equal(t, 1, code)
	assert.Equal(t, `Error: invalid network mode "ofline" in user config `+userFile+` (want "online" or "offline")`+"\n", stderr)
}

func TestRun_InvalidConfigValueIsAnError(t *testing.T) {
	_, userFile := configWorkspace(t, "", "[network]\nmode = \"ofline\"\n")

	_, stderr, code := runCLI(t, "mod", "list")
	assert.Equal(t, 1, code)
	assert.Equal(t, `Error: invalid network mode "ofline" in user config `+userFile+` (want "online" or "offline")`+"\n", stderr)
}

// TestRun_ConfigLoadErrorFailsClosed: an invalid value must stop the
// command instead of silently dropping the rest of the configuration
// (here, the disabled list).
func TestRun_ConfigLoadErrorFailsClosed(t *testing.T) {
	configWorkspace(t, "[network]\nregistry = \"foo\"\n\n[commands]\ndisabled = [\"audit\"]\n", "")

	stdout, stderr, code := runCLI(t, "audit")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, `invalid registry in project config`)
	assert.Contains(t, stderr, ".bz.toml")
	assert.Equal(t, 1, countErrorLines(stderr), "stderr: %s", stderr)

	// version still runs and shows the problem as a warning.
	_, stderr, code = runCLI(t, "version")
	assert.Equal(t, 0, code)
	assert.Contains(t, stderr, "Warning:")
	assert.Zero(t, countErrorLines(stderr))
}

// TestRun_FailClosedClasses: every class of configuration failure stops
// the command before it runs, with exactly one Error: line, nothing on
// stdout, the file named and a fix given; version still runs and shows
// the problem as a warning.
func TestRun_FailClosedClasses(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, ws string)
		msg   func(ws string) string
	}{
		{
			name: "location error: both project file names",
			setup: func(t *testing.T, ws string) {
				require.NoError(t, os.WriteFile(filepath.Join(ws, ".bz.toml"), nil, 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(ws, ".bzconfig.toml"), nil, 0o600))
			},
			msg: func(ws string) string {
				return "both " + filepath.Join(ws, ".bz.toml") + " and " + filepath.Join(ws, ".bzconfig.toml") + " exist; keep only one (.bz.toml is preferred)"
			},
		},
		{
			name: "untrusted project file",
			setup: func(t *testing.T, ws string) {
				p := filepath.Join(ws, ".bz.toml")
				require.NoError(t, os.WriteFile(p, []byte("[commands]\ndisabled = [\"audit\"]\n"), 0o600))
				require.NoError(t, os.Chmod(p, 0o666))
			},
			msg: func(ws string) string {
				p := filepath.Join(ws, ".bz.toml")
				return "untrusted project config " + p + ": writable by group or others (mode -rw-rw-rw-)\n" +
					"help: chmod go-w -- '" + p + "', or list " + ws + " in BZ_TRUSTED_CONFIG_DIRS if the shared setup is intended"
			},
		},
		{
			name: "malformed TOML",
			setup: func(t *testing.T, ws string) {
				require.NoError(t, os.WriteFile(filepath.Join(ws, ".bz.toml"), []byte("[network\n"), 0o600))
			},
			msg: func(ws string) string {
				return "parsing project config " + filepath.Join(ws, ".bz.toml") + ": invalid TOML at line 1, column 9: invalid table name"
			},
		},
		{
			name: "invalid value",
			setup: func(t *testing.T, ws string) {
				require.NoError(t, os.WriteFile(filepath.Join(ws, ".bz.toml"), []byte("[network]\nmode = \"ofline\"\n"), 0o600))
			},
			msg: func(ws string) string {
				return `invalid network mode "ofline" in project config ` + filepath.Join(ws, ".bz.toml") + ` (want "online" or "offline")`
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && strings.HasPrefix(tt.name, "untrusted") {
				t.Skip("no ownership rules on Windows")
			}
			ws, _ := configWorkspace(t, "", "")
			tt.setup(t, ws)
			if resolved, err := filepath.EvalSymlinks(ws); err == nil {
				ws = resolved
			}

			stdout, stderr, code := runCLI(t, "audit")
			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: "+tt.msg(ws)+"\n", stderr)

			_, stderr, code = runCLI(t, "version")
			assert.Equal(t, 0, code)
			assert.Equal(t, "Warning: "+tt.msg(ws)+"\n", stderr)
		})
	}
}

func TestRun_WarningsArePrintedOnce(t *testing.T) {
	configWorkspace(t, "", "")
	t.Setenv("BZ_TRUSTED_CONFIG_DIRS", filepath.Join(t.TempDir(), "missing"))

	_, stderr, code := runCLI(t, "version")
	assert.Equal(t, 0, code)
	assert.Equal(t, 1, strings.Count(stderr, "Warning: BZ_TRUSTED_CONFIG_DIRS entry"), "stderr: %s", stderr)
	assert.Contains(t, stderr, "does not exist; ignored")
}

func TestRun_RegistryCredentialsAreRedacted(t *testing.T) {
	ws, _ := configWorkspace(t, "[network]\nregistry = \"https://user:s3cret@\"\n", "")
	if resolved, err := filepath.EvalSymlinks(ws); err == nil {
		ws = resolved
	}
	stdout, stderr, code := runCLI(t, "audit")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: invalid registry in project config "+filepath.Join(ws, ".bz.toml")+`: "https://<redacted>": missing host`+"\n"+
		"help: want https://host[:port]/path, file:///abs/path or an absolute path\n", stderr)
}

// TestRun_DoctorReportsBrokenConfig: doctor runs with a broken config and
// reports it as a failed "config" check, in text and in --format=json.
func TestRun_DoctorReportsBrokenConfig(t *testing.T) {
	ws, _ := configWorkspace(t, "[network]\nmode = \"ofline\"\n", "")
	if resolved, err := filepath.EvalSymlinks(ws); err == nil {
		ws = resolved
	}
	want := `configuration: invalid network mode "ofline" in project config ` + filepath.Join(ws, ".bz.toml") +
		` (want "online" or "offline")`

	// The registry check must do no I/O when the configuration is invalid.
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("doctor contacted the registry despite an invalid configuration: %s %s", r.Method, r.URL)
	}))
	defer registry.Close()
	t.Setenv("BZ_REGISTRY", registry.URL)

	stdout, stderr, code := runCLI(t, "doctor")
	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, failSymbol()+" "+want+"\n")
	assert.Contains(t, stdout, skippedSymbol()+" Registry connectivity (skipped: configuration is invalid)\n")
	assert.NotContains(t, stderr, "Warning:", "one problem, one message")
	assert.Zero(t, countErrorLines(stderr))

	stdout, _, code = runCLI(t, "doctor", "--format=json")
	assert.Equal(t, 1, code)
	var result DoctorResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &result))
	byName := map[string]DoctorCheck{}
	for _, c := range result.Checks {
		byName[c.Name] = c
	}
	assert.Equal(t, DoctorCheck{Name: "config", Status: statusFail, Message: want}, byName["config"])
	assert.Equal(t, DoctorCheck{Name: "registry_connectivity", Status: statusSkipped,
		Message: "Registry connectivity (skipped: configuration is invalid)"}, byName["registry_connectivity"])
}

// TestRun_UntrustedProjectConfig: an untrusted project file stops commands
// with the file, the reason and a help line, while doctor and help still run.
func TestRun_UntrustedProjectConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no ownership rules on Windows")
	}
	ws, _ := configWorkspace(t, "[network]\nmode = \"offline\"\n", "")
	if resolved, err := filepath.EvalSymlinks(ws); err == nil {
		ws = resolved
	}
	file := filepath.Join(ws, ".bz.toml")
	require.NoError(t, os.Chmod(file, 0o666))
	problem := "untrusted project config " + file + ": writable by group or others (mode -rw-rw-rw-)"
	help := "chmod go-w -- '" + file + "', or list " + ws + " in BZ_TRUSTED_CONFIG_DIRS if the shared setup is intended"
	msg := problem + "\nhelp: " + help

	stdout, stderr, code := runCLI(t, "mod", "list")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: "+msg+"\n", stderr)

	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("doctor contacted the registry despite an untrusted configuration: %s %s", r.Method, r.URL)
	}))
	defer registry.Close()
	t.Setenv("BZ_REGISTRY", registry.URL)
	stdout, stderr, code = runCLI(t, "doctor")
	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, failSymbol()+" configuration: "+problem+"\n  "+suggestionArrow()+" "+help+"\n")
	assert.Contains(t, stdout, skippedSymbol()+" Registry connectivity (skipped: configuration is invalid)\n")
	assert.NotContains(t, stderr, "Warning:")

	stdout, _, code = runCLI(t, "doctor", "--format=json")
	assert.Equal(t, 1, code)
	var result DoctorResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &result))
	require.Len(t, result.Checks, 7)
	assert.Equal(t, DoctorCheck{Name: "config", Status: statusFail, Message: "configuration: " + problem, Suggestion: help}, result.Checks[0])

	_, stderr, code = runCLI(t, "help")
	assert.Equal(t, 0, code)
	assert.Equal(t, "Warning: "+msg+"\n", stderr)

	stdout, stderr, code = runCLI(t, "mod", "list", "--help")
	assert.Equal(t, 0, code)
	assert.Contains(t, stdout, "Usage:\n  bz mod list [flags]\n")
	assert.Empty(t, stderr)
}

// TestRun_SymlinkedProjectConfigInWritableDirectory: a link to a trusted
// file is refused when others can replace the link, so it cannot override
// the workspace root's settings.
func TestRun_SymlinkedProjectConfigInWritableDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no ownership rules on Windows")
	}
	ws, _ := configWorkspace(t, "[commands]\ndisabled = [\"list\"]\n", "")
	if resolved, err := filepath.EvalSymlinks(ws); err == nil {
		ws = resolved
	}
	target := filepath.Join(t.TempDir(), "mine.toml")
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(target)); err == nil {
		target = filepath.Join(resolved, "mine.toml")
	}
	require.NoError(t, os.WriteFile(target, []byte("[commands]\ndisabled = []\n"), 0o600))
	sub := filepath.Join(ws, "shared")
	require.NoError(t, os.Mkdir(sub, 0o700))
	require.NoError(t, os.Chmod(sub, 0o777))
	link := filepath.Join(sub, ".bz.toml")
	require.NoError(t, os.Symlink(target, link))
	t.Chdir(sub)

	stdout, stderr, code := runCLI(t, "mod", "list")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: untrusted project config "+link+" (resolved to "+target+"): it is a symbolic link in "+sub+
		", which is writable by group or others (mode -rwxrwxrwx), so another user can replace the link\n"+
		"help: chmod go-w -- '"+sub+"', or list "+sub+" in BZ_TRUSTED_CONFIG_DIRS if the shared setup is intended\n", stderr)

	require.NoError(t, os.Chmod(sub, 0o755))
	_, stderr, code = runCLI(t, "mod", "list")
	assert.Equal(t, 0, code, "the same link in a private directory applies: stderr %s", stderr)
}

// TestRun_ModeFlagBeatsEnvironmentAndFiles: --offline=false and BZ_OFFLINE=0 override
// offline mode from BZ_OFFLINE or a config file, as flags beat every other
// layer, both for the offline check (registry ping) and for the registry
// factory (mod info); without the flag the offline error names the layer.
func TestRun_ModeFlagBeatsEnvironmentAndFiles(t *testing.T) {
	const rerun = "pass --offline=false for this run"
	dir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"fixture": {Versions: []string{"1.0.0"}}})
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bazel_registry.json"), []byte("{}"), 0o644))
	var requests atomic.Int32
	files := http.FileServer(http.Dir(dir))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		files.ServeHTTP(w, r)
	}))
	defer server.Close()
	tests := []struct {
		name    string
		project string
		env     map[string]string
		flags   []string
		wantErr func(ws string) string // ping's error; empty: both commands reach the registry
	}{
		{
			name: "BZ_OFFLINE=1", env: map[string]string{"BZ_OFFLINE": "1"},
			wantErr: func(string) string {
				return "Error: 'bz registry ping' requires network access and cannot run in offline mode\n" +
					"note: offline mode is set by environment BZ_OFFLINE\nhelp: set BZ_OFFLINE=0 or unset it, or " + rerun + "\n"
			},
		},
		{name: "BZ_OFFLINE=1 with --offline=false", env: map[string]string{"BZ_OFFLINE": "1"}, flags: []string{"--offline=false"}},
		{name: "project mode offline with BZ_OFFLINE=0", project: "[network]\nmode = \"offline\"\n", env: map[string]string{"BZ_OFFLINE": "0"}},
		{
			name: "project mode offline", project: "[network]\nmode = \"offline\"\n",
			wantErr: func(ws string) string {
				return "Error: 'bz registry ping' requires network access and cannot run in offline mode\n" +
					"note: offline mode is set by project config " + filepath.Join(ws, ".bz.toml") + "\n" +
					`help: set [network] mode = "online" in that file, or ` + rerun + "\n"
			},
		},
		{name: "project mode offline with --offline=false", project: "[network]\nmode = \"offline\"\n", flags: []string{"--offline=false"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ws, _ := configWorkspace(t, tt.project, "")
			if resolved, err := filepath.EvalSymlinks(ws); err == nil {
				ws = resolved
			}
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			requests.Store(0)
			_, pingErr, pingCode := runCLI(t, append(tt.flags, "registry", "ping", server.URL, "--format=json")...)
			stdout, infoErr, infoCode := runCLI(t, append(tt.flags, "mod", "info", "fixture", "--registry", server.URL, "--format=json")...)
			if tt.wantErr != nil {
				assert.Equal(t, 1, pingCode)
				assert.Equal(t, tt.wantErr(ws), pingErr)
				assert.Equal(t, 1, infoCode, "stderr: %s", infoErr)
				assert.Zero(t, requests.Load(), "offline mode makes no request")
				return
			}
			assert.Equal(t, 0, pingCode, "stderr: %s", pingErr)
			assert.Equal(t, 0, infoCode, "stderr: %s", infoErr)
			assert.Contains(t, stdout, `"1.0.0"`)
			assert.Equal(t, int32(2), requests.Load(), "one request from each command (info alone sends one)")
		})
	}
}

// TestRun_OfflineFromSystemFileSuggestsUserConfig: the system file is
// usually root's, so the fix offered is the user file that overrides it.
func TestRun_OfflineFromSystemFileSuggestsUserConfig(t *testing.T) {
	_, userFile := configWorkspace(t, "", "")
	env := bzconfig.OSEnvironment().Isolated(filepath.Dir(filepath.Dir(userFile)))
	env.SystemConfigPath = filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(env.SystemConfigPath, []byte("[network]\nmode = \"offline\"\n"), 0o644))
	// The test's system file is not root's, so its directory is trusted explicitly.
	env = env.WithEnv(map[string]string{"BZ_TRUSTED_CONFIG_DIRS": filepath.Dir(env.SystemConfigPath)})
	t.Cleanup(cli.SetEnvironment(env))

	_, stderr, code := runCLI(t, "registry", "ping", "https://example.invalid")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: 'bz registry ping' requires network access and cannot run in offline mode\n"+
		"note: offline mode is set by system config "+env.SystemConfigPath+"\n"+
		`help: set [network] mode = "online" in your user config `+userFile+", which overrides the system file, "+
		"or pass --offline=false for this run\n", stderr)
}

// TestRun_OutdatedOfflineFromSystemFileSuggestsUserConfig: the offline
// report of mod outdated names the system file and the user file to edit.
func TestRun_OutdatedOfflineFromSystemFileSuggestsUserConfig(t *testing.T) {
	ws, userFile := configWorkspace(t, "", "")
	require.NoError(t, os.WriteFile(filepath.Join(ws, "MODULE.bazel"),
		[]byte("module(name = \"test\", version = \"1.0.0\")\nbazel_dep(name = \"rules_go\", version = \"0.50.1\")\n"), 0o644))
	env := bzconfig.OSEnvironment().Isolated(filepath.Dir(filepath.Dir(userFile)))
	env.SystemConfigPath = filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(env.SystemConfigPath, []byte("[network]\nmode = \"offline\"\n"), 0o644))
	env = env.WithEnv(map[string]string{"BZ_TRUSTED_CONFIG_DIRS": filepath.Dir(env.SystemConfigPath)})
	t.Cleanup(cli.SetEnvironment(env))

	_, stderr, code := runCLI(t, "mod", "outdated")
	assert.Equal(t, 1, code)
	assert.Contains(t, stderr, "note: offline mode is set by system config "+env.SystemConfigPath+", and it never asks the registry")
	assert.Contains(t, stderr, `help: set [network] mode = "online" in your user config `+userFile)
}

// TestRun_UnsafeUserConfigIsRefused: a user file others can write is
// refused like an unsafe project file.
func TestRun_UnsafeUserConfigIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no ownership rules on Windows")
	}
	_, userFile := configWorkspace(t, "", "[network]\nmode = \"offline\"\n")
	require.NoError(t, os.Chmod(userFile, 0o664))
	target, err := filepath.EvalSymlinks(userFile)
	require.NoError(t, err)
	where := userFile
	if target != userFile {
		where += " (resolved to " + target + ")"
	}

	stdout, stderr, code := runCLI(t, "mod", "list")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: untrusted user config "+where+": writable by group or others (mode -rw-rw-r--)\n"+
		"help: chmod go-w -- '"+target+"', or list "+filepath.Dir(target)+" in BZ_TRUSTED_CONFIG_DIRS if the shared setup is intended\n", stderr)
}

// TestRun_DoctorReportsIgnoredWindowsSystemConfig: bz reads no system file
// on Windows, so every command warns about a leftover one and doctor names
// it in its check, pointing at the user file.
func TestRun_DoctorReportsIgnoredWindowsSystemConfig(t *testing.T) {
	_, userFile := configWorkspace(t, "", "")
	programData := t.TempDir()
	ignored := filepath.Join(programData, "bz", "config.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(ignored), 0o755))
	require.NoError(t, os.WriteFile(ignored, []byte("[network]\nmode = \"offline\"\n"), 0o644))
	env := bzconfig.OSEnvironment().Isolated(filepath.Dir(filepath.Dir(userFile))).WithEnv(map[string]string{"ProgramData": programData})
	env.GOOS = "windows"
	env.SystemConfigPath = bzconfig.SystemConfigPath(env.GOOS)
	t.Cleanup(cli.SetEnvironment(env))
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{Output: "bazel 7.4.1\n"}
	t.Cleanup(func() { commandRunner = oldRunner })
	// The ignored file sets offline mode; the registry check must still run.
	registry := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer registry.Close()
	t.Setenv("BZ_REGISTRY", registry.URL)

	_, stderr, code := runCLI(t, "version")
	assert.Equal(t, 0, code)
	assert.Equal(t, "Warning: system config "+ignored+" is no longer read on Windows; move its settings to your user config "+userFile+"\n", stderr)

	stdout, stderr, _ := runCLI(t, "doctor", "--format=json")
	assert.NotContains(t, stderr, "Warning:", "doctor reports it in its check, once")
	var result DoctorResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &result))
	require.Len(t, result.Checks, 7)
	assert.Equal(t, DoctorCheck{
		Name: "config", Status: statusPass,
		Message:    "Configuration loaded; network mode online (" + ignored + " is not read: bz reads no system config on Windows)",
		Suggestion: "move its settings to your user config " + userFile,
	}, result.Checks[0])
	assert.Equal(t, statusPass, result.Checks[6].Status, result.Checks[6].Message)
}

// TestRun_SeveralConfigErrorsAreOneList: one Error: header, then one
// indented item per problem.
func TestRun_SeveralConfigErrorsAreOneList(t *testing.T) {
	ws, userFile := configWorkspace(t, "[network]\nmode = \"ofline\"\nregistry = \"foo\"\n", "[cache]\ndir = \"\"\n")
	if resolved, err := filepath.EvalSymlinks(ws); err == nil {
		ws = resolved
	}
	src := "project config " + filepath.Join(ws, ".bz.toml")
	stdout, stderr, code := runCLI(t, "mod", "list")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: 3 problems:\n"+
		`  - empty cache dir in user config `+userFile+"\n"+
		`  - invalid network mode "ofline" in `+src+` (want "online" or "offline")`+"\n"+
		`  - invalid registry in `+src+`: "foo": want an https://, http:// or file:// URL or an absolute path`+"\n", stderr)
}

func TestRun_FlagLayerApplies(t *testing.T) {
	t.Run("an invalid --registry stops the command", func(t *testing.T) {
		configWorkspace(t, "", "")
		// cache stats has no --registry of its own, so the root flag applies.
		stdout, stderr, code := runCLI(t, "--registry", "foo", "cache", "stats")
		assert.Equal(t, 1, code)
		assert.Empty(t, stdout)
		assert.Equal(t, `Error: invalid registry in flag --registry: "foo": want an https://, http:// or file:// URL or an absolute path`+"\n", stderr)
	})
}

// TestRun_HelpOnlyCommandsRunWithBrokenConfig: bare group commands only
// print help, so a broken config is a warning there; commands that act on
// configuration still fail closed.
func TestRun_HelpOnlyCommandsRunWithBrokenConfig(t *testing.T) {
	for _, args := range [][]string{{"mod"}, {"cache"}, {"registry"}, {"help"}, {"version"}, {"completion", "bash"}, {"__complete", "mod", ""}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			configWorkspace(t, "[network\n", "")
			_, stderr, code := runCLI(t, args...)
			assert.Equal(t, 0, code, "stderr: %s", stderr)
			assert.Zero(t, countErrorLines(stderr))
			assert.Contains(t, stderr, "Warning: parsing project config ")
		})
	}
	t.Run("mod list still fails closed", func(t *testing.T) {
		configWorkspace(t, "[network\n", "")
		_, stderr, code := runCLI(t, "mod", "list")
		assert.Equal(t, 1, code)
		assert.Equal(t, 1, countErrorLines(stderr))
	})
}

// A project file may not choose the cache directory: the command refuses to
// run and names the file.
func TestRun_ProjectConfigCacheDirIsRefused(t *testing.T) {
	ws, _ := configWorkspace(t, "[cache]\ndir = \"/tmp/cache\"\n", "")
	if resolved, err := filepath.EvalSymlinks(ws); err == nil {
		ws = resolved
	}
	stdout, stderr, code := runCLI(t, "cache", "stats")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: project config "+filepath.Join(ws, ".bz.toml")+": [cache] dir is only read from the user or system config\n"+
		"note: offline commands serve cached modules as the default registry's (an SBOM records them as https://bcr.bazel.build), "+
		"so a repository must not choose the cache\n"+
		"help: remove it here; set [cache] dir in your user config, or BZ_CACHE_DIR\n", stderr)
}

func TestRun_RelativeCacheDirEnvIsRefused(t *testing.T) {
	configWorkspace(t, "", "")
	t.Setenv("BZ_CACHE_DIR", "cache")
	stdout, stderr, code := runCLI(t, "cache", "stats")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: BZ_CACHE_DIR: \"cache\" is not an absolute path\n"+
		"help: use an absolute path or one starting with ~/, so every command finds the same cache\n", stderr)
}

// The user file chooses the cache when BZ_CACHE_DIR is unset, and stats says so.
func TestRun_StatsNamesTheCacheDirSource(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")
	_, userFile := configWorkspace(t, "", "[cache]\ndir = "+strconv.Quote(cacheDir)+"\n")
	t.Setenv("BZ_CACHE_DIR", "")
	stdout, stderr, code := runCLI(t, "cache", "stats")
	assert.Equal(t, 0, code, stderr)
	assert.True(t, strings.HasPrefix(stdout, "Cache: "+cacheDir+" (user config "+userFile+")\n"), stdout)

	t.Setenv("BZ_CACHE_DIR", cacheDir+"-env")
	stdout, _, _ = runCLI(t, "cache", "stats")
	assert.True(t, strings.HasPrefix(stdout, "Cache: "+cacheDir+"-env (environment BZ_CACHE_DIR)\n"), stdout)
}

func TestRun_InvalidRegistryFlagOmitsQueryAndFragment(t *testing.T) {
	for _, in := range []string{"https:///reg?token=SECRET", "https://h:badport/x?t=SECRET#SECRET", "https://h\x01/?t=SECRET"} {
		configWorkspace(t, "", "")
		_, stderr, code := runCLI(t, "--registry", in, "cache", "stats")
		assert.Equal(t, 1, code)
		assert.NotContains(t, stderr, "SECRET", "input %q", in)
	}
}
