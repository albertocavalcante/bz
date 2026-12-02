// Package bazelpin finds the Bazel release Bazelisk selects, without running
// Bazel.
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

// Pin is the Bazel version Bazelisk selects and where it comes from.
type Pin struct {
	// Version is empty when nothing selects one; Bazelisk then uses the
	// latest release.
	Version string
	// Source is SourceEnv, SourceBazeliskrc or SourceBazelversion.
	Source string
	// Path is the file that selected Version; empty for SourceEnv.
	Path string
	// DownloadKeys lists the download settings (BAZELISK_BASE_URL,
	// BAZELISK_FORMAT_URL) that the nearest .bazeliskrc, DownloadFile, sets
	// and the environment does not override: a download host that file chose.
	DownloadKeys []string
	DownloadFile string
}

// Read returns the Bazel version Bazelisk selects when run in start, in the
// order of MakeDefaultConfig (core/core.go at v1.31.0): USE_BAZEL_VERSION
// from the environment, then from the nearest .bazeliskrc found walking up
// from start, then from ~/.bazeliskrc, then the first line of the nearest
// .bazelversion found walking up from start. A file that exists but cannot be
// read is an error naming it.
func Read(start string) (Pin, error) {
	nearest, nearestPath, err := findUp(start, ".bazeliskrc")
	if err != nil {
		return Pin{}, err
	}
	rcs := []rcFile{{parseBazeliskrc(nearest), nearestPath}}
	if home, err := os.UserHomeDir(); err == nil {
		homeRC := filepath.Join(home, ".bazeliskrc")
		if homeRC != nearestPath {
			data, err := readOptional(homeRC)
			if err != nil {
				return Pin{}, err
			}
			rcs = append(rcs, rcFile{parseBazeliskrc(data), homeRC})
		}
	}
	var pin Pin
	for _, key := range []string{"BAZELISK_BASE_URL", "BAZELISK_FORMAT_URL"} {
		if rcs[0].values[key] != "" && os.Getenv(key) == "" {
			pin.DownloadKeys = append(pin.DownloadKeys, key)
			pin.DownloadFile = nearestPath
		}
	}
	if v := os.Getenv("USE_BAZEL_VERSION"); v != "" {
		pin.Version, pin.Source = v, SourceEnv
		return pin, nil
	}
	for _, rc := range rcs {
		if v := rc.values["USE_BAZEL_VERSION"]; v != "" {
			pin.Version, pin.Source, pin.Path = v, SourceBazeliskrc, rc.path
			return pin, nil
		}
	}
	data, path, err := findUp(start, ".bazelversion")
	if err != nil {
		return Pin{}, err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	if v := strings.TrimSpace(line); v != "" {
		pin.Version, pin.Source, pin.Path = v, SourceBazelversion, path
	}
	return pin, nil
}

type rcFile struct {
	values map[string]string
	path   string
}

// findUp reads the nearest file called name in dir or an ancestor. It returns
// no data and an empty path when there is none.
func findUp(dir, name string) (data []byte, path string, err error) {
	for {
		path = filepath.Join(dir, name)
		data, err = readOptional(path)
		if err != nil {
			return nil, "", err
		}
		if data != nil {
			return data, path, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, "", nil
		}
		dir = parent
	}
}

// readOptional returns nil data for a missing file; an empty file gives
// non-nil empty data.
func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return append([]byte{}, data...), nil
}

// parseBazeliskrc parses a .bazeliskrc as Bazelisk's parseFileConfig does:
// a line starting with "#" is a comment, every other line with "=" sets the
// trimmed key to the trimmed value, and a later line wins.
func parseBazeliskrc(data []byte) map[string]string {
	rc := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if strings.HasPrefix(line, "#") || !ok {
			continue
		}
		rc[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return rc
}
