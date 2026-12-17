// Package publish checks proposed module versions before preparing registry changes.
package publish

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/registry"
)

// State describes a successful comparison with the destination registry.
type State string

const (
	// New means the registry has no record of the version.
	New State = "new"
	// Unchanged means the complete version directory already matches.
	Unchanged State = "unchanged"
)

// A blocked comparison returns an empty state and one of these errors or a coordinate error.
var (
	ErrIncomplete = errors.New("incomplete registry entry")
	ErrConflict   = errors.New("registry version conflict")
	ErrYanked     = errors.New("version is yanked")
)

// Snapshot holds one module's optional metadata and one complete version directory.
// Files uses version-relative names. Only a missing directory has a nil map.
// Callers must propagate read errors instead of passing a partial snapshot.
type Snapshot struct {
	Metadata *registry.Metadata
	Files    map[string][]byte
}

func validateRelease(name, version string) error {
	if err := coord.Validate(name, version); err != nil {
		return err
	}
	// Bazel omits build metadata when constructing registry URLs. Never create
	// a second, unreachable directory for the same version.
	if canonical := registry.NormalizeVersion(version); canonical != version {
		return fmt.Errorf("%w: %s@%s resolves to %s@%s", ErrConflict, name, version, name, canonical)
	}
	return nil
}

// Compare checks occupancy and byte identity for an archive entry with an optional
// presubmit.yml. It does not validate archive or manifest contents.
func (s Snapshot) Compare(name, version string, proposed map[string][]byte) (State, error) {
	if err := validateRelease(name, version); err != nil {
		return "", err
	}
	if err := checkFiles(name, version, proposed); err != nil {
		return "", err
	}
	names := slices.Sorted(maps.Keys(proposed))
	for _, file := range names {
		if !supportedFile(file) {
			return "", fmt.Errorf("%w: unsupported version file %q", coord.ErrInvalidPath, file)
		}
	}
	if err := s.checkMetadata(name, version); err != nil {
		return "", err
	}
	if s.Files == nil {
		return New, nil
	}
	if err := checkFiles(name, version, s.Files); err != nil {
		return "", err
	}

	for _, file := range names {
		if current, ok := s.Files[file]; !ok || !bytes.Equal(proposed[file], current) {
			return "", fmt.Errorf("%w: %s@%s differs at %q", ErrConflict, name, version, file)
		}
	}
	for _, file := range slices.Sorted(maps.Keys(s.Files)) {
		if _, ok := proposed[file]; !ok {
			return "", fmt.Errorf("%w: %s@%s already contains %q", ErrConflict, name, version, file)
		}
	}
	return Unchanged, nil
}

func supportedFile(name string) bool {
	return name == registry.ModuleBazelFile || name == registry.SourceFile || name == "presubmit.yml"
}

func checkFiles(name, version string, files map[string][]byte) error {
	for _, file := range []string{registry.ModuleBazelFile, registry.SourceFile} {
		if len(files[file]) == 0 {
			return fmt.Errorf("%w: %s@%s needs %s", ErrIncomplete, name, version, file)
		}
	}
	return nil
}

func (s Snapshot) checkMetadata(name, version string) error {
	if s.Metadata == nil {
		return nil
	}
	for key := range s.Metadata.YankedVersions {
		if registry.NormalizeVersion(key) == version {
			return fmt.Errorf("%w: %s@%s", ErrYanked, name, version)
		}
	}
	listed := false
	for _, key := range s.Metadata.Versions {
		if registry.NormalizeVersion(key) != version {
			continue
		}
		if key != version {
			return fmt.Errorf("%w: %s@%s already listed as %q", ErrConflict, name, version, key)
		}
		listed = true
	}
	if listed && s.Files == nil {
		return fmt.Errorf("%w: %s@%s listed without version files", ErrIncomplete, name, version)
	}
	if !listed && s.Files != nil {
		return fmt.Errorf("%w: %s@%s missing from metadata.json", ErrIncomplete, name, version)
	}
	return nil
}
