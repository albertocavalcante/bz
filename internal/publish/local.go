package publish

import (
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
	s, err := readLocal(root, name, version)
	if err != nil {
		return "", err
	}
	return s.Compare(name, version, proposed)
}

type localSnapshot struct {
	Snapshot
	catalog *catalogDocument
}

func readLocal(root *os.Root, name, version string) (localSnapshot, error) {
	var s localSnapshot
	if err := coord.Validate(name, version); err != nil {
		return localSnapshot{}, err
	}
	module, err := openModule(root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return localSnapshot{}, err
	}
	defer module.Close()
	if err := s.readMetadata(module); err != nil {
		return localSnapshot{}, fmt.Errorf("%s/metadata.json: %w", name, err)
	}
	if err := s.readVersion(module, version); err != nil {
		return localSnapshot{}, fmt.Errorf("%s@%s: %w", name, version, err)
	}
	return s, nil
}

func openModule(root *os.Root, name string) (*os.Root, error) {
	modules, err := openDirectory(root, registry.ModulesDir, false)
	if err != nil {
		return nil, err
	}
	defer modules.Close()
	return openDirectory(modules, name, false)
}

// Do not follow registry symlinks, even within the root. A dangling link
// would otherwise look like a free destination.
func openDirectory(parent *os.Root, name string, version bool) (*os.Root, error) {
	info, err := lookup(parent, name, version)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a registry directory", name)
	}
	return parent.OpenRoot(registry.DirectoryPath(name))
}

func (s *localSnapshot) readMetadata(root *os.Root) error {
	info, err := lookup(root, registry.MetadataFile, false)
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
	s.catalog, err = parseCatalog(raw)
	if err != nil {
		return err
	}
	s.Metadata = s.catalog.Metadata
	return nil
}

// A case-insensitive lookup can succeed for the wrong entry (v1 opens V1).
// For versions, also check aliases like 1+build even without metadata.json.
func lookup(root *os.Root, name string, version bool) (fs.FileInfo, error) {
	info, statErr := root.Lstat(name)
	if statErr != nil && (!version || !errors.Is(statErr, fs.ErrNotExist)) {
		return nil, statErr
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	found := false
	for {
		names, err := dir.Readdirnames(128)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		for _, entry := range names {
			if entry == name {
				found = true
			} else if version && registry.NormalizeVersion(entry) == name {
				return nil, fmt.Errorf("%w: another directory resolves to %q", ErrConflict, name)
			}
		}
		if errors.Is(err, io.EOF) || (found && !version) {
			break
		}
	}
	if found != (statErr == nil) {
		return nil, fmt.Errorf("%w: lookup of %q differs from the directory listing", ErrConflict, name)
	}
	return info, statErr
}

func (s *Snapshot) readVersion(root *os.Root, version string) error {
	dir, err := openDirectory(root, version, true)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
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
