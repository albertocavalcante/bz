// Package builtins provides common Starlark builtin functions for the bz CLI.
//
// This package contains Bazel-inspired builtins that can be used in Starlark
// scripts processed by bz. The builtins include:
//
//   - env: Access to the environment variables a user config allows, with optional defaults
//   - print: Output function (customizable per interpreter)
//   - fail: Error raising function for validation failures
//
// Usage:
//
//	globals := builtins.All(builtins.EnvPolicy{})
//	// Add to starlark.ExecFile globals or merge with other builtins
//
// Individual builtins can also be accessed directly:
//
//	globals := starlark.StringDict{
//	    "env":  builtins.NewEnv(builtins.EnvPolicy{Allowed: []string{"HOME"}}),
//	}
package builtins
