package builtins

import (
	"fmt"
	"os"
	"slices"

	"go.starlark.net/starlark"

	bzstarlark "github.com/albertocavalcante/bz/internal/starlark"
)

// EnvPolicy says which environment variables env() may read. A bz.star can
// come from a repository, so the default is to read none.
type EnvPolicy struct {
	// Allowed lists the readable variable names.
	Allowed []string
	// ConfigFile is the user config file that lists them, named in the error
	// for a refused name. It is "" when bz could not find one.
	ConfigFile string
}

// NewEnv returns the env() builtin for policy.
//
// Usage in Starlark:
//
//	token = env("REGISTRY_TOKEN")
//	token = env("REGISTRY_TOKEN", default="")
func NewEnv(policy EnvPolicy) *starlark.Builtin {
	return starlark.NewBuiltin("env", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var name string
		var defaultValue starlark.Value

		if err := starlark.UnpackArgs("env", args, kwargs,
			"name", &name,
			"default?", &defaultValue,
		); err != nil {
			return nil, err
		}

		if !slices.Contains(policy.Allowed, name) {
			return nil, policy.refused(name)
		}

		value, exists := os.LookupEnv(name)
		if !exists {
			if defaultValue != nil {
				return defaultValue, nil
			}
			return nil, fmt.Errorf("env: %q is not set and no default provided", name)
		}
		return starlark.String(value), nil
	})
}

func (p EnvPolicy) refused(name string) error {
	help := fmt.Sprintf("a bz.star may only read variables listed in the user config; add env_allow = [%q] under [starlark] in %s", name, p.ConfigFile)
	if p.ConfigFile == "" {
		help = fmt.Sprintf("a bz.star may only read variables listed in the user config; set HOME so bz can find ~/.config/bz/config.toml, then add env_allow = [%q] under [starlark]", name)
	}
	return bzstarlark.WithHelp(fmt.Errorf("env: reading %q is not allowed", name), help)
}
