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

func TestCheckCommandAllowed_NotDisabled(t *testing.T) {
	tmpDir := t.TempDir()
	oldWd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(tmpDir))
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)

	// No config file means no disabled commands
	err := CheckCommandAllowed("info")
	assert.NoError(t, err)
}

func TestCheckCommandAllowed_Disabled(t *testing.T) {
	tmpDir := t.TempDir()
	oldWd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(tmpDir))
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)

	configContent := `
[commands]
disabled = ["audit", "sync"]
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bzconfig.toml"), []byte(configContent), 0o644))

	err := CheckCommandAllowed("audit")
	require.Error(t, err)

	var cmdErr *CommandDisabledError
	assert.ErrorAs(t, err, &cmdErr)
	assert.Equal(t, "audit", cmdErr.Command)
}

func TestCheckCommandAllowed_OtherCommandNotDisabled(t *testing.T) {
	tmpDir := t.TempDir()
	oldWd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(tmpDir))
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)

	configContent := `
[commands]
disabled = ["audit", "sync"]
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bzconfig.toml"), []byte(configContent), 0o644))

	// "info" is not in the disabled list
	err := CheckCommandAllowed("info")
	assert.NoError(t, err)
}

func TestCheckCommandAllowed_DisabledViaEnv(t *testing.T) {
	tmpDir := t.TempDir()
	oldWd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(tmpDir))
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)

	// Set environment variable
	t.Setenv("BZ_DISABLE_COMMANDS", "audit,search")

	err := CheckCommandAllowed("audit")
	require.Error(t, err)

	var cmdErr *CommandDisabledError
	assert.ErrorAs(t, err, &cmdErr)
	assert.Equal(t, "audit", cmdErr.Command)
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
	Global = Options{Offline: true}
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
	const prefer = "pass --prefer-offline to allow network access for this run"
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
			want:   head + "note: offline mode is set by environment BZ_OFFLINE\nhelp: unset BZ_OFFLINE, or " + prefer,
		},
		{
			name:   "user file",
			source: bzconfig.Source{Layer: bzconfig.LayerUser, Origin: "/home/u/.config/bz/config.toml"},
			want: head + "note: offline mode is set by user config /home/u/.config/bz/config.toml\n" +
				`help: set [network] mode = "online" in that file, or ` + prefer,
		},
		{
			name:       "system file",
			source:     bzconfig.Source{Layer: bzconfig.LayerSystem, Origin: "/etc/bz/config.toml"},
			userConfig: "/home/u/.config/bz/config.toml",
			want: head + "note: offline mode is set by system config /etc/bz/config.toml\n" +
				`help: set [network] mode = "online" in your user config /home/u/.config/bz/config.toml, which overrides the system file, or ` + prefer,
		},
		{
			name: "unknown source",
			want: head + "help: remove --offline, unset BZ_OFFLINE, or " + prefer,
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

// TestCheckCommandAllowed_InvalidConfigFailsClosed: an invalid value must
// not make the disabled list disappear; the configuration error is returned
// so the command does not run.
func TestCheckCommandAllowed_InvalidConfigFailsClosed(t *testing.T) {
	tmpDir := t.TempDir()
	t.Chdir(tmpDir)
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)

	configContent := `
[network]
mode = "ofline"

[commands]
disabled = ["audit"]
`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bzconfig.toml"), []byte(configContent), 0o644))

	err := CheckCommandAllowed("audit")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `invalid network mode "ofline"`)

	t.Setenv("BZ_OFFLINE", "ture")
	ResetCachedConfig()
	err = CheckCommandAllowed("audit")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BZ_OFFLINE")
}

func TestEffective_FlagBeatsConfigMode(t *testing.T) {
	tmpDir := t.TempDir()
	t.Chdir(tmpDir)
	ResetCachedConfig()
	t.Cleanup(ResetCachedConfig)
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bz.toml"), []byte("[network]\nmode = \"offline\"\n"), 0o600))
	Global = Options{PreferOffline: true}
	t.Cleanup(func() { Global = Options{} })

	eff, err := Effective()
	require.NoError(t, err)
	assert.Equal(t, bzconfig.NetworkModePreferOffline, eff.Network.Mode)
	assert.Equal(t, "flag --prefer-offline", eff.Source(bzconfig.KeyMode).String())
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
	require.EqualError(t, err, `invalid network mode "ofline" in project config `+filepath.Join(tmpDir, ".bz.toml")+` (want "online", "prefer-offline" or "offline")`)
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
	require.NoError(t, os.WriteFile(systemPath, []byte("[network]\nregistry = \"https://system.example\"\n[commands]\ndisabled = [\"sbom\"]\n"), 0o600))
	userPath := filepath.Join(configHome, "bz", "config.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(userPath), 0o700))
	require.NoError(t, os.WriteFile(userPath, []byte("[network]\nmode = \"offline\"\nregistry = \"https://user.example\"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "MODULE.bazel"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".bz.toml"), []byte("[network]\nmode = \"online\"\n[cache]\ndir = \"/from/project\"\n"), 0o600))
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
				bzconfig.KeyCacheDir: {bzconfig.LayerProject, "/from/project"},
			},
		},
		{
			name: "environment and flag", cacheDir: "/from/env", flags: Options{PreferOffline: true},
			want: map[bzconfig.Key]want{
				bzconfig.KeyDisabled: {bzconfig.LayerSystem, "sbom"},
				bzconfig.KeyRegistry: {bzconfig.LayerUser, "https://user.example"},
				bzconfig.KeyMode:     {bzconfig.LayerFlag, "prefer-offline"}, // beats project
				bzconfig.KeyCacheDir: {bzconfig.LayerEnv, "/from/env"},       // beats project
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := bzconfig.OSEnvironment().Isolated(configHome).WithEnv(map[string]string{
				bzconfig.EnvCacheDir: tt.cacheDir, bzconfig.EnvOffline: "", bzconfig.EnvPreferOffline: "", bzconfig.EnvRegistry: "",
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
