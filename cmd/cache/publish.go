package cache

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
)

// moduleFiles is everything fetched for one module version. Nothing is
// written until all of it has been fetched and checked.
type moduleFiles struct {
	metadata    []byte
	moduleBazel []byte
	source      []byte // nil when the registry has no source.json for the version
}

// fileWriter writes one file into the cache; tests substitute a failing one.
type fileWriter func(root *os.Root, rel string, data []byte) error

// publishModule writes a module version into the cache's modules directory.
// Every file is written atomically, and MODULE.bazel goes last: it is the
// per-version commit marker, so a crash before it leaves a version that
// verification and readers reject instead of one that looks whole.
//
// If a write fails, the files this call wrote and the directories it created
// are removed, so a failed download leaves nothing behind. Directories are
// created with Mkdir and "already exists" means someone else's: a concurrent
// download of the same version is never cleaned up by this one, and removal
// stops at the first directory that is not empty.
func publishModule(root *os.Root, name, version string, files moduleFiles, write fileWriter) (err error) {
	versionDir := path.Join(name, version)
	createdModule, err := mkdirOwned(root, name)
	if err != nil {
		return fmt.Errorf("create directory: %w", err)
	}
	createdVersion, err := mkdirOwned(root, versionDir)
	if err != nil {
		cleanupPublish(root, name, versionDir, createdModule, false, nil)
		return fmt.Errorf("create directory: %w", err)
	}

	var written []string
	defer func() {
		if err != nil {
			cleanupPublish(root, name, versionDir, createdModule, createdVersion, written)
		}
	}()

	steps := []struct {
		rel  string
		data []byte
		what string
		skip bool
	}{
		{path.Join(versionDir, "source.json"), files.source, "source.json", files.source == nil},
		{path.Join(name, "metadata.json"), files.metadata, "metadata", false},
		{path.Join(versionDir, "MODULE.bazel"), files.moduleBazel, "MODULE.bazel", false},
	}
	for _, step := range steps {
		if step.skip {
			continue
		}
		if err := write(root, step.rel, step.data); err != nil {
			return fmt.Errorf("write %s: %w", step.what, err)
		}
		written = append(written, step.rel)
	}
	return nil
}

// mkdirOwned creates dir and reports whether this call created it.
func mkdirOwned(root *os.Root, dir string) (bool, error) {
	err := root.Mkdir(dir, 0o755)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrExist):
		return false, nil
	}
	return false, err
}

// cleanupPublish undoes a failed publish. Only what this call created goes:
// a version directory that existed before may hold a complete older version.
func cleanupPublish(root *os.Root, name, versionDir string, createdModule, createdVersion bool, written []string) {
	for _, rel := range written {
		inVersion := path.Dir(rel) == versionDir
		if (inVersion && createdVersion) || (!inVersion && createdModule) {
			_ = root.Remove(rel)
		}
	}
	if createdVersion {
		_ = root.Remove(versionDir) // fails, harmlessly, if another download added files
	}
	if createdModule {
		_ = root.Remove(name)
	}
}

// writeFileAtomic writes data to rel inside root through a temporary file in
// the same directory, then renames it into place. A reader sees the old file
// or the whole new one, never a prefix, and a failed write leaves no file.
// On Windows the rename can fail while another process has the target open;
// that surfaces as a write error and the download is reported as failed.
func writeFileAtomic(root *os.Root, rel string, data []byte) error {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmp := path.Join(path.Dir(rel), "."+path.Base(rel)+"."+hex.EncodeToString(suffix[:])+".tmp")
	if err := writeSynced(root, tmp, data); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	if err := root.Rename(tmp, rel); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return nil
}

// writeSynced creates name exclusively, writes data and flushes it to disk.
func writeSynced(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}
