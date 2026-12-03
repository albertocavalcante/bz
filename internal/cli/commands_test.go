package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/bzconfig"
)

func TestCommandDisabledError_Error(t *testing.T) {
	err := &CommandDisabledError{
		Command: "audit",
		Reason:  "disabled in configuration",
	}

	assert.Contains(t, err.Error(), "audit")
	assert.Contains(t, err.Error(), "disabled")
}

func TestCommandDisabledError_Is(t *testing.T) {
	err1 := &CommandDisabledError{Command: "audit", Reason: "test"}
	err2 := &CommandDisabledError{Command: "sync", Reason: "other"}

	// Same type should match
	assert.True(t, err1.Is(err2))
}

func TestCheckOfflineAllowed_NotOffline(t *testing.T) {
	tmpDir := t.TempDir()
	oldWd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(tmpDir))
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)

	// Clear global state
	Global = Options{}

	err := CheckOfflineAllowed("audit")
	assert.NoError(t, err)
}

func TestCheckOfflineAllowed_OfflineMode(t *testing.T) {
	tmpDir := t.TempDir()
	oldWd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(tmpDir))
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)

	// Set offline mode via global options
	yes := true
	Global = Options{Offline: &yes}
	t.Cleanup(func() { Global = Options{} })

	err := CheckOfflineAllowed("audit")
	require.Error(t, err)

	var offlineErr *OfflineModeError
	assert.ErrorAs(t, err, &offlineErr)
	assert.Equal(t, "audit", offlineErr.Command)
}

func TestCheckOfflineAllowed_OfflineViaEnv(t *testing.T) {
	tmpDir := t.TempDir()
	oldWd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(tmpDir))
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)

	// Set offline via env var
	t.Setenv("BZ_OFFLINE", "1")
	Global = Options{}

	err := CheckOfflineAllowed("audit")
	require.Error(t, err)

	var offlineErr *OfflineModeError
	assert.ErrorAs(t, err, &offlineErr)
	assert.Equal(t, "audit", offlineErr.Command)
}

func TestOfflineModeError_Error(t *testing.T) {
	const head = "'bz audit' requires network access and cannot run in offline mode\n"
	const rerun = "pass --offline=false for this run"
	tests := []struct {
		name       string
		source     bzconfig.Source
		userConfig string
		want       string
	}{
		{
			name:   "flag",
			source: bzconfig.Source{Layer: bzconfig.LayerFlag, Origin: "--offline"},
			want:   head + "note: offline mode is set by flag --offline\nhelp: run it without --offline",
		},
		{
			name:   "environment",
			source: bzconfig.Source{Layer: bzconfig.LayerEnv, Origin: "BZ_OFFLINE"},
			want:   head + "note: offline mode is set by environment BZ_OFFLINE\nhelp: set BZ_OFFLINE=0 or unset it, or " + rerun,
		},
		{
			name:   "user file",
			source: bzconfig.Source{Layer: bzconfig.LayerUser, Origin: "/home/u/.config/bz/config.toml"},
			want: head + "note: offline mode is set by user config /home/u/.config/bz/config.toml\n" +
				`help: set [network] mode = "online" in that file, or ` + rerun,
		},
		{
			name:       "system file",
			source:     bzconfig.Source{Layer: bzconfig.LayerSystem, Origin: "/etc/bz/config.toml"},
			userConfig: "/home/u/.config/bz/config.toml",
			want: head + "note: offline mode is set by system config /etc/bz/config.toml\n" +
				`help: set [network] mode = "online" in your user config /home/u/.config/bz/config.toml, which overrides the system file, or ` + rerun,
		},
		{
			name: "unknown source",
			want: head + "help: remove --offline, unset BZ_OFFLINE, or " + rerun,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := &OfflineModeError{Command: "audit", Source: tt.source, UserConfig: tt.userConfig}
			assert.Equal(t, tt.want, err.Error())
		})
	}
}

func TestOfflineModeError_Is(t *testing.T) {
	err1 := &OfflineModeError{Command: "audit"}
	err2 := &OfflineModeError{Command: "sync"}

	// Same type should match
	assert.True(t, err1.Is(err2))
}

func TestCheckOfflineAllowed_OfflineViaConfig(t *testing.T) {
	tmpDir := t.TempDir()
	oldWd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(tmpDir))
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)

	configContent := `
[network]
mode = "offline"
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bzconfig.toml"), []byte(configContent), 0o644))

	// Clear global state
	Global = Options{}

	err := CheckOfflineAllowed("audit")
	require.Error(t, err)

	var offlineErr *OfflineModeError
	assert.ErrorAs(t, err, &offlineErr)
}

func TestEffective_FlagBeatsConfigMode(t *testing.T) {
	tmpDir := t.TempDir()
	t.Chdir(tmpDir)
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bz.toml"), []byte("[network]\nmode = \"offline\"\n"), 0o600))
	online := false
	Global = Options{Offline: &online}
	t.Cleanup(func() { Global = Options{} })

	eff, err := Effective()
	require.NoError(t, err)
	assert.Equal(t, bzconfig.NetworkModeOnline, eff.Network.Mode)
	assert.Equal(t, "flag --offline=false", eff.Source(bzconfig.KeyMode).String())
}

func TestCheckOfflineAllowed_InvalidConfigFailsClosed(t *testing.T) {
	// The error names the resolved path (/private/var on macOS).
	tmpDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Chdir(tmpDir)
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)
	Global = Options{}
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bz.toml"), []byte("[network]\nmode = \"ofline\"\n"), 0o600))

	err = CheckOfflineAllowed("audit")
	require.EqualError(t, err, `invalid network mode "ofline" in project config `+filepath.Join(tmpDir, ".bz.toml")+` (want "online" or "offline")`)
}

// TestLoadEffective_Precedence runs the system, user, project, environment
// and flag layers through the path the binary takes: the cached
// environment, LoadLayers and the flag layer from Global. Each key is won
// by one layer, and where a lower layer also sets it, that layer loses.
func TestLoadEffective_Precedence(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ownership rules differ on Windows")
	}
	configHome, ws, systemDir := t.TempDir(), t.TempDir(), t.TempDir()
	systemPath := filepath.Join(systemDir, "config.toml")
	require.NoError(t, os.WriteFile(systemPath, []byte("[network]\nregistry = \"https://system.example\"\n[cache]\ndir = \"/from/system\"\n[commands]\ndisabled = [\"sbom\"]\n"), 0o600))
	userPath := filepath.Join(configHome, "bz", "config.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(userPath), 0o700))
	require.NoError(t, os.WriteFile(userPath, []byte("[network]\nmode = \"offline\"\nregistry = \"https://user.example\"\n[cache]\ndir = \"/from/user\"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "MODULE.bazel"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".bz.toml"), []byte("[network]\nmode = \"online\"\n"), 0o600))
	t.Chdir(ws)

	type want struct {
		layer bzconfig.LayerKind
		value string
	}
	tests := []struct {
		name     string
		cacheDir string // BZ_CACHE_DIR
		flags    Options
		want     map[bzconfig.Key]want
	}{
		{
			name: "files only",
			want: map[bzconfig.Key]want{
				bzconfig.KeyDisabled: {bzconfig.LayerSystem, "sbom"},
				bzconfig.KeyRegistry: {bzconfig.LayerUser, "https://user.example"}, // beats system
				bzconfig.KeyMode:     {bzconfig.LayerProject, "online"},            // beats user, back to the default
				bzconfig.KeyCacheDir: {bzconfig.LayerUser, "/from/user"},           // beats system
			},
		},
		{
			name: "environment and flag", cacheDir: "/from/env", flags: Options{Offline: new(false)},
			want: map[bzconfig.Key]want{
				bzconfig.KeyDisabled: {bzconfig.LayerSystem, "sbom"},
				bzconfig.KeyRegistry: {bzconfig.LayerUser, "https://user.example"},
				bzconfig.KeyMode:     {bzconfig.LayerFlag, "online"},   // beats the user file
				bzconfig.KeyCacheDir: {bzconfig.LayerEnv, "/from/env"}, // beats the user file
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := bzconfig.OSEnvironment().Isolated(configHome).WithEnv(map[string]string{
				bzconfig.EnvCacheDir: tt.cacheDir, bzconfig.EnvOffline: "", bzconfig.EnvRegistry: "",
				bzconfig.EnvDisableCommands: "",
				// The test's system file is not root's, so its directory is trusted explicitly.
				bzconfig.EnvTrustedConfigDirs: systemDir,
			})
			env.SystemConfigPath = systemPath
			t.Cleanup(SetEnvironment(env))
			Global = tt.flags
			t.Cleanup(func() { Global = Options{} })

			eff, warnings, err := LoadEffective()
			require.NoError(t, err)
			assert.Empty(t, warnings)
			got := map[bzconfig.Key]want{
				bzconfig.KeyDisabled: {eff.Source(bzconfig.KeyDisabled).Layer, strings.Join(eff.Commands.Disabled, ",")},
				bzconfig.KeyRegistry: {eff.Source(bzconfig.KeyRegistry).Layer, eff.Network.Registry},
				bzconfig.KeyMode:     {eff.Source(bzconfig.KeyMode).Layer, string(eff.Network.Mode)},
				bzconfig.KeyCacheDir: {eff.Source(bzconfig.KeyCacheDir).Layer, eff.Cache.Dir},
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

// With no home directory and no XDG_CACHE_HOME the default is a relative
// path; it would land in the working directory, where a cloned repository
// could supply the cache, so the resolver refuses it.
func TestCacheDir_RefusesRelativeDefault(t *testing.T) {
	env := bzconfig.OSEnvironment().Isolated(t.TempDir()).WithEnv(map[string]string{
		bzconfig.EnvCacheDir: "", "XDG_CACHE_HOME": "",
	})
	env.UserHomeDir = nil
	t.Cleanup(SetEnvironment(env))

	dir, _, err := CacheDir()
	require.EqualError(t, err, `the cache directory ".cache/bz" (default) is not an absolute path, so it would depend on the working directory`+"\n"+
		"help: set HOME or BZ_CACHE_DIR to an absolute path")
	assert.Empty(t, dir)
}

// Registry names the layer that chose the registry, from the system file up
// to the flag, so every message can say where the value came from.
func TestRegistry_SourceOfEachLayer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ownership rules differ on Windows")
	}
	configHome, ws, systemDir := t.TempDir(), t.TempDir(), t.TempDir()
	systemPath := filepath.Join(systemDir, "config.toml")
	userPath := filepath.Join(configHome, "bz", "config.toml")
	projectPath := filepath.Join(ws, ".bz.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(userPath), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "MODULE.bazel"), nil, 0o600))
	t.Chdir(ws)
	resolvedWS, err := filepath.EvalSymlinks(ws)
	require.NoError(t, err)

	write := func(path, registry string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte("[network]\nregistry = \""+registry+"\"\n"), 0o600))
	}

	tests := []struct {
		name     string
		files    map[string]string // path to registry
		env      string
		flag     string
		wantURL  string
		wantFrom string
		wantExpl bool
	}{
		{name: "default", wantURL: bzconfig.DefaultRegistry, wantFrom: "default"},
		{name: "system", files: map[string]string{systemPath: "https://system.example"},
			wantURL: "https://system.example", wantFrom: "system config " + systemPath, wantExpl: true},
		{name: "user beats system", files: map[string]string{systemPath: "https://system.example", userPath: "https://user.example"},
			wantURL: "https://user.example", wantFrom: "user config " + userPath, wantExpl: true},
		{name: "project beats user", files: map[string]string{userPath: "https://user.example", projectPath: "https://project.example"},
			wantURL: "https://project.example", wantFrom: "project config " + filepath.Join(resolvedWS, ".bz.toml"), wantExpl: true},
		{name: "environment beats project", files: map[string]string{projectPath: "https://project.example"}, env: "https://env.example",
			wantURL: "https://env.example", wantFrom: "environment BZ_REGISTRY", wantExpl: true},
		{name: "flag beats environment", files: map[string]string{projectPath: "https://project.example"}, env: "https://env.example", flag: "https://flag.example",
			wantURL: "https://flag.example", wantFrom: "flag --registry", wantExpl: true},
		{name: "a trailing slash on the default URL is explicit", files: map[string]string{userPath: bzconfig.DefaultRegistry + "/"},
			wantURL: bzconfig.DefaultRegistry + "/", wantFrom: "user config " + userPath, wantExpl: true},
		{name: "http for the default host is explicit", files: map[string]string{userPath: "http://bcr.bazel.build"},
			wantURL: "http://bcr.bazel.build", wantFrom: "user config " + userPath, wantExpl: true},
		{name: "userinfo on the default URL is explicit", files: map[string]string{userPath: "https://u:p@bcr.bazel.build"},
			wantURL: "https://u:p@bcr.bazel.build", wantFrom: "user config " + userPath, wantExpl: true},
		{name: "the default URL named in a file is not explicit", files: map[string]string{userPath: bzconfig.DefaultRegistry},
			wantURL: bzconfig.DefaultRegistry, wantFrom: "user config " + userPath, wantExpl: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for path, reg := range tt.files {
				write(path, reg)
				t.Cleanup(func() { _ = os.Remove(path) })
			}
			env := bzconfig.OSEnvironment().Isolated(configHome).WithEnv(map[string]string{
				bzconfig.EnvOffline: "", bzconfig.EnvRegistry: tt.env, bzconfig.EnvCacheDir: "",
				bzconfig.EnvDisableCommands: "", bzconfig.EnvTrustedConfigDirs: systemDir,
			})
			env.SystemConfigPath = systemPath
			t.Cleanup(SetEnvironment(env))
			Global = Options{Registry: tt.flag}
			t.Cleanup(func() { Global = Options{} })

			url, src, err := Registry()

			require.NoError(t, err)
			assert.Equal(t, tt.wantURL, url)
			assert.Equal(t, tt.wantFrom, src.String())
			assert.Equal(t, tt.wantExpl, ExplicitRegistry(url, src))
		})
	}
}
