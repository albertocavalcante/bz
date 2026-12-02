package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.starlark.net/starlark"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/config/modules"
	bzstarlark "github.com/albertocavalcante/bz/internal/starlark"
	"github.com/albertocavalcante/bz/internal/starlark/builtins"
)

// Default configuration file locations.
var defaultConfigPaths = []string{
	"bz.star",
	".bz/config.star",
}

// userConfigPath returns the user-level config path.
func userConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "bz", "config.star")
}

// Loader loads bz.star configuration files.
type Loader struct {
	// workingDir is the directory to search for config files
	workingDir string

	// env says which environment variables env() may read; the zero value
	// allows none.
	env builtins.EnvPolicy
}

// NewLoader creates a new configuration loader.
func NewLoader() *Loader {
	return &Loader{}
}

// WithEnvPolicy sets which environment variables a bz.star may read.
func (l *Loader) WithEnvPolicy(p builtins.EnvPolicy) *Loader {
	l.env = p
	return l
}

// Load loads and parses a bz.star file.
func (l *Loader) Load(filename string) (*Config, error) {
	// Resolve to absolute path
	absPath := filename
	if !filepath.IsAbs(filename) {
		if l.workingDir != "" {
			absPath = filepath.Join(l.workingDir, filename)
		} else {
			var err error
			absPath, err = filepath.Abs(filename)
			if err != nil {
				return nil, fmt.Errorf("resolving path: %w", err)
			}
		}
	}

	// Check if file exists
	if _, err := os.Stat(absPath); err != nil {
		return nil, fmt.Errorf("config file not found: %s", absPath)
	}

	trusted := absPath == userConfigPath()
	if !trusted {
		if err := l.checkEnvAllowlistOutside(absPath); err != nil {
			return nil, err
		}
	}

	// Create interpreter with all bz modules and builtins
	interp := l.createInterpreter(trusted)

	// Set up thread-local storage for workflows
	thread := interp.Thread()
	modules.SetWorkflowRegistry(thread)
	builtins.SetEnvPolicy(thread, l.env)

	// Execute the file
	_, err := interp.ExecFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("executing config file: %w", withRemovedConfigHelp(err))
	}

	// Extract configuration from thread-local storage
	return l.extractConfig(thread), nil
}

// checkEnvAllowlistOutside refuses to evaluate a bz.star whose env_allow list
// lives inside the directory (or workspace) of that same bz.star. A repository
// could have put the user config there, for example through XDG_CONFIG_HOME set
// by direnv, so the names it lists would be the repository's own choice.
func (l *Loader) checkEnvAllowlistOutside(configPath string) error {
	if len(l.env.Allowed) == 0 || l.env.ConfigFile == "" {
		return nil
	}
	resolve := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	home, _ := os.UserHomeDir()
	root := bzconfig.ConfigDirContaining(resolve(configPath), resolve(home))
	if root == "" {
		return nil
	}
	userFile := resolve(l.env.ConfigFile)
	if rel, err := filepath.Rel(root, userFile); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("user config %s is inside %s, which holds the bz.star being evaluated, so its [starlark] env_allow cannot be trusted: a repository could have placed it there\n"+
			"help: keep the user config outside any repository (bz reads $XDG_CONFIG_HOME/bz/config.toml, or ~/.config/bz/config.toml)",
			bzconfig.DisplayPath(l.env.ConfigFile), bzconfig.DisplayPath(root))
	}
	return nil
}

// removedBuiltinHelp maps the error for a name that earlier versions defined
// to the way to get the same result now.
var removedBuiltinHelp = map[string]string{
	"undefined: config": "config.defaults() was removed; set defaults in .bz.toml",
	"undefined: glob":   "glob() was removed; list module names explicitly in modules = [...]",
}

// withRemovedConfigHelp adds a help line to the error a config file gets when
// it still uses a removed builtin.
func withRemovedConfigHelp(err error) error {
	var se *bzstarlark.Error
	if errors.As(err, &se) && se.Help == "" {
		se.Help = removedBuiltinHelp[se.Message]
	}
	return err
}

// LoadDefault loads from default locations:
// 1. ./bz.star (current dir)
// 2. ./.bz/config.star
// 3. ~/.config/bz/config.star
func (l *Loader) LoadDefault() (*Config, error) {
	// Determine base directory
	baseDir := l.workingDir
	if baseDir == "" {
		var err error
		baseDir, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("getting working directory: %w", err)
		}
	}

	// Check local config paths
	for _, relPath := range defaultConfigPaths {
		absPath := filepath.Join(baseDir, relPath)
		if _, err := os.Stat(absPath); err == nil {
			return l.Load(absPath)
		}
	}

	// Check user config path
	userPath := userConfigPath()
	if userPath != "" {
		if _, err := os.Stat(userPath); err == nil {
			return l.Load(userPath)
		}
	}

	return nil, fmt.Errorf("no config file found in default locations: %v, %s", defaultConfigPaths, userPath)
}

// createInterpreter creates a Starlark interpreter with all bz modules and builtins.
//
// The user-level config is trusted: its load() may read outside its directory,
// so a dotfiles tool such as GNU Stow can symlink it. Any other config, in
// particular one shipped in a repository, is confined to its own directory.
func (l *Loader) createInterpreter(trusted bool) *bzstarlark.Interpreter {
	opts := []bzstarlark.Option{}
	if trusted {
		opts = append(opts, bzstarlark.WithTrustedConfig())
	}

	// Add all bz modules
	for name, module := range modules.All() {
		opts = append(opts, bzstarlark.WithModule(name, module))
	}

	// Add all builtins (type assert from starlark.Value to *starlark.Builtin)
	for name, builtin := range builtins.All() {
		if b, ok := builtin.(*starlark.Builtin); ok {
			opts = append(opts, bzstarlark.WithBuiltin(name, b))
		}
	}

	return bzstarlark.New(opts...)
}

// extractConfig extracts the configuration from thread-local storage.
func (l *Loader) extractConfig(thread *starlark.Thread) *Config {
	cfg := &Config{}

	// Extract workflows using the module helper
	workflows := modules.GetWorkflows(thread)
	if len(workflows) > 0 {
		cfg.Workflows = make([]*Workflow, len(workflows))
		for i, wf := range workflows {
			cfg.Workflows[i] = WorkflowFromValue(wf)
		}
	}

	return cfg
}
