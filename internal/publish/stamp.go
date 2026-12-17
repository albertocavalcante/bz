package publish

import (
	"fmt"

	"github.com/albertocavalcante/go-bzlmod-ast/edit"

	"github.com/albertocavalcante/bz/internal/registry"
)

// StampModule returns a registry copy of MODULE.bazel for the requested release.
// The caller keeps the original archive and its integrity unchanged.
func StampModule(data []byte, name, version string) ([]byte, error) {
	if err := validateRelease(name, version); err != nil {
		return nil, err
	}
	decl, err := parseIdentity(registry.ModuleBazelFile, data, name)
	if err != nil {
		return nil, err
	}
	stamped, err := edit.SetModuleVersion(data, decl, version)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", registry.ModuleBazelFile, err)
	}
	result, err := parseIdentity(registry.ModuleBazelFile, stamped, name)
	if err != nil {
		return nil, err
	}
	if result.VersionArg.Value != version {
		return nil, fmt.Errorf("%s: expected version %q after stamping, found %q", registry.ModuleBazelFile, version, result.VersionArg.Value)
	}
	return stamped, nil
}
