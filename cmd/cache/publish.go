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

// publishModule writes a module version into the cache's modules directory.
// Every file is written atomically; MODULE.bazel and source.json go before
// metadata.json. If a write fails, directories this call created are removed,
// so a failed download leaves no empty or half-filled version directory.
func publishModule(root *os.Root, name, version string, files moduleFiles) (err error) {
	versionDir := path.Join(name, version)
	_, statModule := root.Stat(name)
	_, statVersion := root.Stat(versionDir)
	createdModule := errors.Is(statModule, fs.ErrNotExist)
	createdVersion := errors.Is(statVersion, fs.ErrNotExist)

	defer func() {
		if err == nil {
			return
		}
		if createdVersion {
			_ = root.RemoveAll(versionDir)
		}
		if createdModule {
			_ = root.Remove(name) // only succeeds while empty
		}
	}()

	if err := root.MkdirAll(versionDir, 0o755); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}
	if err := writeFileAtomic(root, path.Join(versionDir, "MODULE.bazel"), files.moduleBazel); err != nil {
		return fmt.Errorf("write MODULE.bazel: %w", err)
	}
	if files.source != nil {
		if err := writeFileAtomic(root, path.Join(versionDir, "source.json"), files.source); err != nil {
			return fmt.Errorf("write source.json: %w", err)
		}
	}
	if err := writeFileAtomic(root, path.Join(name, "metadata.json"), files.metadata); err != nil {
		return fmt.Errorf("write metadata: %w", err)
	}
	return nil
}

// writeFileAtomic writes data to rel inside root through a temporary file in
// the same directory, then renames it into place. A reader sees the old file
// or the whole new one, never a prefix, and a failed write leaves no file.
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
