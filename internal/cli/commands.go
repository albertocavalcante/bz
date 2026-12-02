package cli

import (
	"fmt"
	"path/filepath"
	"sync"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/starlark/builtins"
)

// The file and environment layers are read once per process (the root
// command's pre-run calls LoadEffective); the flag layer is overlaid from
// Global on each access so commands always see the parsed flags.
var (
	configMu  sync.Mutex
	configEnv = bzconfig.OSEnvironment()
	loaded    *bzconfig.Loaded
	loadErr   error
	loadDone  bool
)

// SetEnvironment replaces the environment configuration is read from and
// drops any cached configuration. It returns a function restoring the
// previous environment. Tests use it to keep the real home directory and
// /etc out of the picture.
func SetEnvironment(env bzconfig.Environment) (restore func()) {
	configMu.Lock()
	prev := configEnv
	configEnv = env
	loaded, loadErr, loadDone = nil, nil, false
	configMu.Unlock()
	return func() {
		configMu.Lock()
		configEnv = prev
		loaded, loadErr, loadDone = nil, nil, false
		configMu.Unlock()
	}
}

// ResetCachedConfig drops the cached file and environment layers so they
// are read again on next access. This is intended for use in tests.
func ResetCachedConfig() {
	configMu.Lock()
	loaded, loadErr, loadDone = nil, nil, false
	configMu.Unlock()
}

func loadLayers() (*bzconfig.Loaded, error) {
	configMu.Lock()
	defer configMu.Unlock()
	if !loadDone {
		loaded, loadErr = bzconfig.LoadLayers(configEnv)
		loadDone = true
	}
	return loaded, loadErr
}

// IgnoredSystemConfig returns a Windows system config file that exists but
// is not read (see [bzconfig.IgnoredSystemConfig]), or "".
func IgnoredSystemConfig() string {
	configMu.Lock()
	defer configMu.Unlock()
	return bzconfig.IgnoredSystemConfig(configEnv)
}

// UserConfigPath returns the user config file bz reads, or "".
func UserConfigPath() string {
	configMu.Lock()
	defer configMu.Unlock()
	return bzconfig.UserConfigPath(configEnv)
}

// StarlarkEnvPolicy returns which environment variables a bz.star may read:
// the names listed in the user config, and that file's path for messages.
func StarlarkEnvPolicy() (builtins.EnvPolicy, error) {
	cfg, err := Effective()
	if err != nil {
		return builtins.EnvPolicy{}, err
	}
	return builtins.EnvPolicy{Allowed: cfg.Starlark.EnvAllow, ConfigFile: UserConfigPath()}, nil
}

func flagLayer() bzconfig.Layer {
	return bzconfig.FlagLayer(Global.Offline, Global.Registry)
}

// LoadEffective reads every configuration layer afresh and returns the
// effective configuration together with warnings to print once (skipped
// workspace markers, unusable BZ_TRUSTED_CONFIG_DIRS entries). The root
// command calls it once per invocation before running a command.
func LoadEffective() (*bzconfig.Effective, []string, error) {
	ResetCachedConfig()
	l, err := loadLayers()
	var warnings []string
	if l != nil {
		warnings = l.Warnings
	}
	if err != nil {
		return nil, warnings, err
	}
	eff, err := l.Resolve(flagLayer())
	return eff, warnings, err
}

// Effective returns the effective configuration: defaults < system file <
// user file < project file < environment < global flags.
func Effective() (*bzconfig.Effective, error) {
	l, err := loadLayers()
	if err != nil {
		return nil, err
	}
	return l.Resolve(flagLayer())
}

// CommandDisabledError is returned when a command is disabled in configuration.
type CommandDisabledError struct {
	Command string
	Reason  string
}

func (e *CommandDisabledError) Error() string {
	return fmt.Sprintf("command %q is disabled: %s", e.Command, e.Reason)
}

// Is implements errors.Is for CommandDisabledError.
func (e *CommandDisabledError) Is(target error) bool {
	_, ok := target.(*CommandDisabledError)
	return ok
}

// CheckCommandEnabled enforces [commands] disabled for the command at path
// (its command path without the root, e.g. "registry ping"). commands lists
// every command path in the tree so entries can be resolved and checked.
// It returns warnings for entries that match nothing, and an error when the
// command is disabled or an entry is ambiguous. Protected commands (help,
// version, completion) are never disabled.
func CheckCommandEnabled(eff *bzconfig.Effective, path string, commands []string) ([]string, error) {
	source := eff.Source(bzconfig.KeyDisabled)
	set, warnings, err := bzconfig.ResolveDisabled(eff.Commands.Disabled, commands, source)
	if err != nil {
		return warnings, err
	}
	if bzconfig.IsProtectedCommand(path) {
		return warnings, nil
	}
	if entry, ok := set.Match(path); ok {
		return warnings, &CommandDisabledError{
			Command: path,
			Reason:  fmt.Sprintf("listed as %q in [commands] disabled (%s)", entry, source),
		}
	}
	return warnings, nil
}

// OfflineModeError is returned when a command requires network access but offline mode is enabled.
type OfflineModeError struct {
	Command     string
	Description string
	// Source is the layer that selected offline mode.
	Source bzconfig.Source
	// UserConfig is the user config file, suggested when the system file
	// selected offline mode, since it overrides the system file.
	UserConfig string
	// RegistryNote says that offline mode refused the command's explicit
	// registry, and where it is set.
	RegistryNote string
}

func (e *OfflineModeError) Error() string {
	msg := fmt.Sprintf("'bz %s' requires network access", e.Command)
	if e.Description != "" {
		msg += " " + e.Description
	}
	msg += " and cannot run in offline mode"
	if note := OfflineSourceNote(e.Source); note != "" {
		msg += "\nnote: " + note
	}
	if e.RegistryNote != "" {
		msg += "\nnote: " + e.RegistryNote
	}
	return msg + "\nhelp: " + OfflineHelp(e.Source, e.UserConfig)
}

// OfflineSourceNote says which layer selected offline mode, or returns "" when
// it is the default.
func OfflineSourceNote(source bzconfig.Source) string {
	if source.Layer == bzconfig.LayerDefault {
		return ""
	}
	return "offline mode is set by " + source.String()
}

// OfflineHelp says how to leave offline mode for the layer that selected it:
// run without the flag, change the variable or the file, or pass
// --offline=false for one run. userConfig is the user config file, suggested
// when the system file selected offline mode, since it overrides the system
// file.
func OfflineHelp(source bzconfig.Source, userConfig string) string {
	const forRun = "or pass --offline=false for this run"
	switch source.Layer {
	case bzconfig.LayerFlag:
		return "run it without --offline"
	case bzconfig.LayerEnv:
		return "set " + source.Origin + "=0 or unset it, " + forRun
	case bzconfig.LayerDefault:
		return "remove --offline, unset BZ_OFFLINE, " + forRun
	case bzconfig.LayerSystem:
		where := "your user config"
		if userConfig != "" {
			where += " " + bzconfig.DisplayPath(userConfig)
		}
		return `set [network] mode = "online" in ` + where + ", which overrides the system file, " + forRun
	default:
		return `set [network] mode = "online" in that file, ` + forRun
	}
}

// Is implements errors.Is for OfflineModeError.
func (e *OfflineModeError) Is(target error) bool {
	_, ok := target.(*OfflineModeError)
	return ok
}

// CheckOfflineAllowed returns OfflineModeError when offline mode is on, and
// the load error when the configuration is invalid (fail closed).
func CheckOfflineAllowed(cmdName string) error {
	cfg, err := Effective()
	if err != nil {
		return err
	}
	if cfg.Network.Mode == bzconfig.NetworkModeOffline {
		return &OfflineModeError{Command: cmdName, Source: cfg.Source(bzconfig.KeyMode), UserConfig: UserConfigPath()}
	}
	return nil
}

// EffectivelyOffline reports whether flags or configuration select offline
// mode, or the error that keeps the configuration from loading.
func EffectivelyOffline() (bool, error) {
	mode, err := EffectiveNetworkMode()
	return mode == bzconfig.NetworkModeOffline, err
}

// EffectiveNetworkMode reports the mode to use for registry operations. A
// mode flag beats the environment, which beats the config files.
func EffectiveNetworkMode() (bzconfig.NetworkMode, error) {
	cfg, err := Effective()
	if err != nil {
		return "", err
	}
	return cfg.Network.Mode, nil
}

// CacheDir returns the cache directory every command reads and writes, and
// the layer that chose it: BZ_CACHE_DIR, then the user config, then the
// system config, then the platform default (see [bzconfig.DefaultCacheDir]).
func CacheDir() (string, bzconfig.Source, error) {
	cfg, err := Effective()
	if err != nil {
		return "", bzconfig.Source{}, err
	}
	src := cfg.Source(bzconfig.KeyCacheDir)
	if !filepath.IsAbs(cfg.Cache.Dir) {
		return "", src, fmt.Errorf("the cache directory %q (%s) is not an absolute path, so it would depend on the working directory\n"+
			"help: set HOME or BZ_CACHE_DIR to an absolute path", cfg.Cache.Dir, src)
	}
	return cfg.Cache.Dir, src, nil
}

// Registry returns the registry every command reads, and the layer that chose
// it: --registry, BZ_REGISTRY, the project, user or system config, then the
// default (see [bzconfig.DefaultRegistry]).
func Registry() (string, bzconfig.Source, error) {
	cfg, err := Effective()
	if err != nil {
		return "", bzconfig.Source{}, err
	}
	return cfg.Network.Registry, cfg.Source(bzconfig.KeyRegistry), nil
}

// ExplicitRegistry reports whether the user named the registry url, chosen by
// src. Offline mode refuses an explicit remote registry, and serves the default
// one from the cache. Naming the default URL is not explicit: the cache holds
// its data.
func ExplicitRegistry(url string, src bzconfig.Source) bool {
	return src.Layer != bzconfig.LayerDefault && url != bzconfig.DefaultRegistry
}

// RedirectHelp is the help line for a refused registry redirect, naming where
// the registry URL set by src is changed.
func RedirectHelp(src bzconfig.Source) string {
	return "change the registry URL to the redirect target if you trust it: " +
		"it is set by " + src.String() + ", or by the registry attribute of the override in MODULE.bazel"
}
