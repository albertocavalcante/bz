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

func writeNewFile(path string, flags int, content string) error {
	f, err := os.OpenFile(path, flags, 0o644) //nolint:gosec // MODULE.bazel is a source file meant to be readable by the whole team
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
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
	// O_EXCL makes the existence check and the creation one atomic step.
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	if err := writeNewFile(modulePath, flags, content); err != nil {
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
