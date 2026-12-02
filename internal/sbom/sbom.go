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

	"github.com/albertocavalcante/bz/internal/coord"
	bzversion "github.com/albertocavalcante/bz/internal/version"
)

// Module is one Bazel module in a document: the root or a dependency.
type Module struct {
	Name       string
	Version    string   // empty for a module with a non-registry override
	Registry   string   // URL of the registry the module came from; empty for the root
	DirectDeps []string // Key of each direct dependency
	// DepsUnknown marks a module whose MODULE.bazel was not read, such as a
	// git_override that bz does not fetch; it has no DirectDeps.
	DepsUnknown bool
	Source      *Source // nil when unknown
	// Yanked marks a version its registry yanked that the user allowed
	// (Bazel's --allow_yanked_versions); the document records it with
	// YankReason, which a registry may leave empty.
	Yanked     bool
	YankReason string
}

// Source is where a module's sources come from: its registry source.json or
// a non-registry override.
type Source struct {
	Type   string // "archive", "git_repository" or "local_path"
	URL    string // archive URL
	Remote string // git remote
	Commit string
	Tag    string
	Branch string
}

// Key returns name@version, with "_" for an empty version as Bazel prints it
// (ModuleKey.toString in src/main/java/com/google/devtools/build/lib/bazel/bzlmod/ModuleKey.java).
// DirectDeps refer to modules by this key.
func (m Module) Key() string {
	return m.Name + "@" + cmp.Or(m.Version, "_")
}

// Graph is the module graph a document describes.
type Graph struct {
	Root Module
	Deps []Module
	// Transitive reports that Deps holds every module reachable from Root,
	// so each dependency's DirectDeps is complete. Otherwise only the root's
	// edges are written.
	Transitive bool
}

// Meta holds the document fields that do not come from the dependency graph.
// A zero Created is omitted where the format allows it.
type Meta struct {
	Created     time.Time
	ToolVersion string
}

// toolVersion returns the bz version to record, or "" for a build without
// one.
func toolVersion(meta Meta) string {
	if meta.ToolVersion == bzversion.UnsetVersion {
		return ""
	}
	return meta.ToolVersion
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

// checked validates g and returns a copy with Deps sorted by name and
// version and each DirectDeps sorted and deduplicated, so the output does not
// depend on input order.
func checked(g Graph) (Graph, error) {
	root := g.Root
	if err := validate(root, true); err != nil {
		return Graph{}, fmt.Errorf("root module %s: %w", displayName(root), err)
	}
	// Bazel resolves any dependency on the root module's name to the root
	// itself (Discovery.applyOverrides, Bazel 9.3.3), so such a module is
	// not listed and edges to it point at the root.
	isRoot := func(name string) bool { return root.Name != "" && name == root.Name }
	edges := func(keys []string) []string {
		out := make([]string, len(keys))
		for i, key := range keys {
			if name, _, _ := strings.Cut(key, "@"); isRoot(name) {
				key = root.Key()
			}
			out[i] = key
		}
		return sortedKeys(out)
	}
	root.DirectDeps = edges(root.DirectDeps)

	known := map[string]bool{root.Key(): true}
	deps := make([]Module, 0, len(g.Deps))
	for _, m := range g.Deps {
		if isRoot(m.Name) {
			continue
		}
		if err := validate(m, false); err != nil {
			return Graph{}, fmt.Errorf("dependency %s: %w", m.Key(), err)
		}
		if known[m.Key()] {
			return Graph{}, fmt.Errorf("dependency %s is listed twice", m.Key())
		}
		known[m.Key()] = true
		m.DirectDeps = edges(m.DirectDeps)
		if !g.Transitive || m.DepsUnknown {
			m.DirectDeps = nil
		}
		deps = append(deps, m)
	}
	slices.SortFunc(deps, func(a, b Module) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Version, b.Version))
	})

	for _, m := range append([]Module{root}, deps...) {
		for _, key := range m.DirectDeps {
			if !known[key] {
				return Graph{}, fmt.Errorf("%s depends on %s, which is not in the dependency list", m.Key(), key)
			}
		}
	}
	return Graph{Root: root, Deps: deps, Transitive: g.Transitive}, nil
}

// validate checks the coordinates that reach purls and SPDX IDs. Only the
// root may be unnamed (a MODULE.bazel without module()); an empty version
// is a module with a non-registry override.
func validate(m Module, isRoot bool) error {
	if m.Name != "" || !isRoot {
		if err := coord.ValidateModuleName(m.Name); err != nil {
			return err
		}
	}
	if m.Version != "" {
		return coord.ValidateVersion(m.Version)
	}
	return nil
}

func sortedKeys(keys []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(keys)))
}

// displayName is the module name, or "<root>" for an unnamed root module as
// Bazel prints it (ModuleKey.toString).
func displayName(m Module) string {
	return cmp.Or(m.Name, "<root>")
}

// yankedComment says that a yanked version is in the graph because the user
// allowed it.
func yankedComment(m Module) string {
	return "Yanked from its registry, for the reason: " + YankReason(m) +
		". Allowed with --allow-yanked-versions or BZLMOD_ALLOW_YANKED_VERSIONS (Bazel's --allow_yanked_versions)."
}

// YankReason is the reason a yanked module's registry gave, or "no reason
// given" when it gave none.
func YankReason(m Module) string {
	return cmp.Or(m.YankReason, "no reason given")
}
