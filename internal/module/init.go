package module

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/bz/internal/coord"
)

// ErrNameFromDir marks an invalid module name that InitInDir derived from the
// directory name rather than receiving it, so callers can add surface-specific help.
var ErrNameFromDir = errors.New("derived from the directory name")

const (
	// DefaultModuleVersion is used when creating a new MODULE.bazel without an explicit version.
	DefaultModuleVersion = "0.0.0"
)

// ErrModuleFileExists is returned by InitInDir when MODULE.bazel is already
// present and force is false.
var ErrModuleFileExists = errors.New("MODULE.bazel already exists")

// ErrModuleFileNotRegular is returned by InitInDir with force when MODULE.bazel
// exists but is a directory, FIFO, device or other non-regular file.
var ErrModuleFileNotRegular = errors.New("MODULE.bazel exists and is not a regular file")

// createExclusive writes a new file and fails with fs.ErrExist if path exists,
// including as a dangling symlink.
func createExclusive(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:gosec // MODULE.bazel is a source file meant to be readable by the whole team
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// replaceFile swaps path for a new file in one rename, so a failure leaves the
// old file intact and a symlink at path is replaced rather than written through.
func replaceFile(path, content string) error {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return ErrModuleFileNotRegular
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".bz-"+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	if err := writeAndClose(tmp, []byte(content), 0o644); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

// InitInDir creates a MODULE.bazel in dir.
// If name is empty, the directory name is sanitized and used.
func InitInDir(dir, name, version string, force bool) (string, string, error) {
	modulePath := filepath.Join(dir, moduleFileName)

	fromDir := name == ""
	if fromDir {
		name = SanitizeModuleName(filepath.Base(dir))
	}
	if version == "" {
		version = DefaultModuleVersion
	}

	// Validate before writing anything, so a refusal leaves the directory untouched.
	if err := coord.ValidateModuleName(name); err != nil {
		if fromDir {
			return "", "", fmt.Errorf("%w (%w)", err, ErrNameFromDir)
		}
		return "", "", err
	}
	if err := coord.ValidateVersion(version); err != nil {
		return "", "", err
	}

	content := FormatModuleFile(name, version)
	write := createExclusive
	if force {
		write = replaceFile
	}
	if err := write(modulePath, content); err != nil {
		if errors.Is(err, ErrModuleFileNotRegular) {
			return "", "", fmt.Errorf("%w: %s", err, modulePath)
		}
		if errors.Is(err, fs.ErrExist) {
			return "", "", fmt.Errorf("%w in %s", ErrModuleFileExists, dir)
		}
		return "", "", fmt.Errorf("failed to write MODULE.bazel: %w", err)
	}

	return modulePath, name, nil
}

// SanitizeModuleName converts a directory name to a valid Bazel module name.
func SanitizeModuleName(name string) string {
	name = strings.ToLower(name)

	var result strings.Builder
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
			result.WriteRune(r)
		case r >= '0' && r <= '9':
			if i == 0 {
				result.WriteRune('_')
			}
			result.WriteRune(r)
		case r == '_' || r == '.' || r == '-':
			result.WriteRune(r)
		default:
			result.WriteRune('_')
		}
	}

	sanitized := result.String()
	if len(sanitized) > 0 && (sanitized[0] < 'a' || sanitized[0] > 'z') {
		sanitized = "module_" + sanitized
	}

	if sanitized == "" {
		sanitized = "my_module"
	}

	return sanitized
}

// FormatModuleFile generates MODULE.bazel content.
func FormatModuleFile(name, version string) string {
	return fmt.Sprintf(`module(
    name = %q,
    version = %q,
)
`, name, version)
}
