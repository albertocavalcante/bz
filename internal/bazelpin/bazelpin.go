// Package bazelpin finds the Bazel release a workspace selects for Bazelisk,
// without running Bazel.
package bazelpin

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Sources of a pinned version, as Pin.Source names them.
const (
	SourceEnv          = "USE_BAZEL_VERSION"
	SourceBazeliskrc   = ".bazeliskrc"
	SourceBazelversion = ".bazelversion"
)

// Pin is the Bazel version a workspace selects and where it comes from.
type Pin struct {
	// Version is empty when nothing selects one; Bazelisk then uses the
	// latest release.
	Version string
	Source  string
	// DownloadKeys lists the download settings (BAZELISK_BASE_URL,
	// BAZELISK_FORMAT_URL) that the workspace .bazeliskrc sets and the
	// environment does not override: a download host the repository chose.
	DownloadKeys []string
}

// Read returns the Bazel version Bazelisk selects in workspace, in
// Bazelisk's order (README.md and config/config.go at v1.31.0):
// USE_BAZEL_VERSION from the environment, then from the workspace
// .bazeliskrc, then the first line of .bazelversion. A .bazeliskrc in the
// user's home directory or below the workspace root is not read.
func Read(workspace string) (Pin, error) {
	rc, err := readBazeliskrc(filepath.Join(workspace, ".bazeliskrc"))
	if err != nil {
		return Pin{}, err
	}
	var pin Pin
	for _, key := range []string{"BAZELISK_BASE_URL", "BAZELISK_FORMAT_URL"} {
		if rc[key] != "" && os.Getenv(key) == "" {
			pin.DownloadKeys = append(pin.DownloadKeys, key)
		}
	}
	switch {
	case os.Getenv("USE_BAZEL_VERSION") != "":
		pin.Version, pin.Source = os.Getenv("USE_BAZEL_VERSION"), SourceEnv
	case rc["USE_BAZEL_VERSION"] != "":
		pin.Version, pin.Source = rc["USE_BAZEL_VERSION"], SourceBazeliskrc
	default:
		data, err := os.ReadFile(filepath.Join(workspace, ".bazelversion"))
		if errors.Is(err, fs.ErrNotExist) {
			return pin, nil
		}
		if err != nil {
			return Pin{}, err
		}
		line, _, _ := strings.Cut(string(data), "\n")
		if v := strings.TrimSpace(line); v != "" {
			pin.Version, pin.Source = v, SourceBazelversion
		}
	}
	return pin, nil
}

// readBazeliskrc parses a .bazeliskrc as Bazelisk's parseFileConfig does:
// a line starting with "#" is a comment, every other line with "=" sets the
// trimmed key to the trimmed value, and a later line wins. A missing file
// sets nothing.
func readBazeliskrc(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rc := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if strings.HasPrefix(line, "#") || !ok {
			continue
		}
		rc[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return rc, nil
}
