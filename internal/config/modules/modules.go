package modules

import (
	"go.starlark.net/starlark"
)

// All returns all bz Starlark modules.
// Each module is a StringDict mapping function names to builtins.
func All() map[string]starlark.StringDict {
	return map[string]starlark.StringDict{
		"registry": RegistryModule(),
		"auth":     AuthModule(),
		"sync":     SyncModule(),
	}
}
