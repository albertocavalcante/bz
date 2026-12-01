// Package sbom builds SPDX 2.3 and CycloneDX 1.4 documents that describe a
// Bazel module and its dependencies.
package sbom

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/albertocavalcante/bz/internal/registry"
)

// Module identifies the module the document is generated for.
type Module struct {
	Name    string
	Version string
}

// Dependency is one module version listed in the document.
type Dependency struct {
	Name             string
	Version          string
	DownloadLocation string
	License          string
	DirectDeps       []string // name@version of each direct dependency
}

// Meta holds the document fields that do not come from the dependency graph.
// A zero Created is omitted where the format allows it.
type Meta struct {
	Created     time.Time
	ToolVersion string
}

// ParseSourceDateEpoch parses a SOURCE_DATE_EPOCH value. It reports ok=false
// for an empty value. See https://reproducible-builds.org/specs/source-date-epoch/.
func ParseSourceDateEpoch(value string) (created time.Time, ok bool, err error) {
	if value == "" {
		return time.Time{}, false, nil
	}
	secs, err := strconv.ParseInt(value, 10, 64)
	if err != nil || secs < minEpoch || secs > maxEpoch {
		return time.Time{}, false, fmt.Errorf("invalid SOURCE_DATE_EPOCH %q: want an integer number of seconds since "+
			"1970-01-01T00:00:00Z from %d to %d (years 0000 to 9999)\n"+
			"help: set it to a commit time, for example SOURCE_DATE_EPOCH=$(git log -1 --format=%%ct), or unset it",
			value, int64(minEpoch), int64(maxEpoch))
	}
	return time.Unix(secs, 0).UTC(), true, nil
}

// The SPDX "created" field needs a four-digit year.
const (
	minEpoch = -62167219200 // 0000-01-01T00:00:00Z
	maxEpoch = 253402300799 // 9999-12-31T23:59:59Z
)

// sortedDeps returns a copy of deps ordered by name and version, each with
// sorted direct dependencies, so output does not depend on input order.
func sortedDeps(deps []Dependency) []Dependency {
	out := make([]Dependency, len(deps))
	for i, dep := range deps {
		dep.DirectDeps = slices.Sorted(slices.Values(dep.DirectDeps))
		out[i] = dep
	}
	slices.SortFunc(out, func(a, b Dependency) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Version, b.Version))
	})
	return out
}

// DownloadLocation constructs a download URL for a module.
func DownloadLocation(registryURL, name, ver string) string {
	// Handle file:// URLs
	if strings.HasPrefix(registryURL, "file://") || strings.HasPrefix(registryURL, "/") {
		return fmt.Sprintf("%s/modules/%s/%s/source.tar.gz", registryURL, name, ver)
	}

	// For BCR, use the canonical URL format
	if strings.Contains(registryURL, "bcr.bazel.build") || registryURL == registry.DefaultBCR {
		return fmt.Sprintf("https://bcr.bazel.build/modules/%s/%s/source.tar.gz", name, ver)
	}

	// Generic HTTP/HTTPS registry
	return fmt.Sprintf("%s/modules/%s/%s/source.tar.gz", strings.TrimSuffix(registryURL, "/"), name, ver)
}

func rootName(root Module) string {
	if root.Name == "" {
		return "unknown"
	}
	return root.Name
}
