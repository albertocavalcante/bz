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

// envPolicyKey is the thread-local key for the policy. Every use of an
// environment variable name in a bz.star goes through CheckEnv, whether the
// variable is read immediately (env()) or later (auth.bearer_token(env = ...)).
const envPolicyKey = "env_policy"

// SetEnvPolicy sets the policy for code running on thread. Without one, no
// variable is readable.
func SetEnvPolicy(thread *starlark.Thread, policy EnvPolicy) {
	thread.SetLocal(envPolicyKey, policy)
}

// CheckEnv returns the refusal for name when the thread's policy does not
// allow reading it.
func CheckEnv(thread *starlark.Thread, name string) error {
	policy, _ := thread.Local(envPolicyKey).(EnvPolicy)
	if slices.Contains(policy.Allowed, name) {
		return nil
	}
	return policy.refused(name)
}

// Env is the env() builtin.
//
// Usage in Starlark:
//
//	token = env("REGISTRY_TOKEN")
//	token = env("REGISTRY_TOKEN", default="")
var Env = starlark.NewBuiltin("env", envImpl)

func envImpl(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	var defaultValue starlark.Value

	if err := starlark.UnpackArgs("env", args, kwargs,
		"name", &name,
		"default?", &defaultValue,
	); err != nil {
		return nil, err
	}

	if err := CheckEnv(thread, name); err != nil {
		return nil, err
	}

	value, exists := os.LookupEnv(name)
	if !exists {
		if defaultValue != nil {
			return defaultValue, nil
		}
		return nil, fmt.Errorf("env: %q is not set and no default provided", name)
	}
	return starlark.String(value), nil
}

func (p EnvPolicy) refused(name string) error {
	const lead = "a bz.star may only read variables listed in the user config; "
	var help string
	switch {
	case p.ConfigFile == "":
		help = lead + fmt.Sprintf("set HOME so bz can find ~/.config/bz/config.toml, then add env_allow = [%q] under [starlark]", name)
	case len(p.Allowed) > 0:
		help = lead + fmt.Sprintf("add %q to the env_allow list under [starlark] in %s", name, p.ConfigFile)
	default:
		help = lead + fmt.Sprintf("add env_allow = [%q] under [starlark] in %s", name, p.ConfigFile)
	}
	return bzstarlark.WithHelp(fmt.Errorf("env: reading %q is not allowed", name), help)
}
