package publish

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/registry"
)

// CheckLocal compares an entry with a local registry rooted above modules/.
// It makes no reservation. Recheck the destination before applying a plan.
func CheckLocal(root *os.Root, name, version string, proposed map[string][]byte) (State, error) {
	if err := coord.Validate(name, version); err != nil {
		return "", err
	}
	var s Snapshot
	module, err := openModule(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return s.Compare(name, version, proposed)
	}
	if err != nil {
		return "", err
	}
	defer module.Close()
	if err := s.readMetadata(module); err != nil {
		return "", fmt.Errorf("%s/metadata.json: %w", name, err)
	}
	if err := s.readVersion(module, version); err != nil {
		return "", fmt.Errorf("%s@%s: %w", name, version, err)
	}
	return s.Compare(name, version, proposed)
}

func openModule(root *os.Root, name string) (*os.Root, error) {
	modules, err := openDirectory(root, registry.ModulesDir)
	if err != nil {
		return nil, err
	}
	defer modules.Close()
	return openDirectory(modules, name)
}

// Do not follow registry symlinks, even within the root. A dangling link
// would otherwise look like a free destination.
func openDirectory(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a registry directory", name)
	}
	return parent.OpenRoot(registry.DirectoryPath(name))
}

func (s *Snapshot) readMetadata(root *os.Root) error {
	info, err := root.Lstat(registry.MetadataFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("expected a regular file")
	}
	raw, err := registry.ReadBounded(root, registry.MetadataFile)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &s.Metadata); err != nil {
		return err
	}
	if s.Metadata == nil {
		return errors.New("expected a metadata object")
	}
	return nil
}

// A minimal index need not list versions in metadata. Inspect the actual
// directory names as well so a build suffix cannot hide an occupied version.
func hasVersion(root *os.Root, version string) (bool, error) {
	dir, err := root.Open(".")
	if err != nil {
		return false, err
	}
	defer dir.Close()
	found := false
	for {
		names, err := dir.Readdirnames(128)
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		for _, name := range names {
			if name == version {
				found = true
				continue
			}
			if registry.NormalizeVersion(name) == version {
				return false, fmt.Errorf("%w: another directory resolves to this version", ErrConflict)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if found {
		return true, nil
	}
	// On a case-insensitive filesystem, v1 can open V1 despite having no
	// exact match in the directory listing. A new file would collide.
	_, err = root.Lstat(version)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return false, fmt.Errorf("%w: directory lookup differs from the listing", ErrConflict)
}

func (s *Snapshot) readVersion(root *os.Root, version string) error {
	exists, err := hasVersion(root, version)
	if err != nil || !exists {
		return err
	}
	dir, err := openDirectory(root, version)
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	// Two required files and an optional presubmit are the only supported layout.
	names, err := f.Readdirnames(4)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if len(names) > 3 {
		return fmt.Errorf("%w: additional version files", ErrConflict)
	}
	slices.Sort(names)
	s.Files = make(map[string][]byte, len(names))
	for _, file := range names {
		if !supportedFile(file) {
			return fmt.Errorf("%w: unexpected file %q", ErrConflict, file)
		}
		info, err := dir.Lstat(file)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%q is not a regular file", file)
		}
		data, err := registry.ReadBounded(dir, file)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		s.Files[file] = data
	}
	return nil
}
