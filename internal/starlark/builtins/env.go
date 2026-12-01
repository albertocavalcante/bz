package builtins

import (
	"fmt"
	"os"

	"go.starlark.net/starlark"
)

// Env is a Starlark builtin that retrieves environment variables.
//
// Usage in Starlark:
//
//	token = env("REGISTRY_TOKEN")
//	token = env("REGISTRY_TOKEN", default="")
var Env = starlark.NewBuiltin("env", envImpl)

func envImpl(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	var defaultValue starlark.Value

	if err := starlark.UnpackArgs("env", args, kwargs,
		"name", &name,
		"default?", &defaultValue,
	); err != nil {
		return nil, err
	}

	// Look up the environment variable
	value, exists := os.LookupEnv(name)

	if !exists {
		if defaultValue != nil {
			return defaultValue, nil
		}
		return nil, fmt.Errorf("env: %q is not set and no default provided", name)
	}

	return starlark.String(value), nil
}
