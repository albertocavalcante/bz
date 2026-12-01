// Package version provides version parsing, comparison, and update selection.
package version

import (
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/albertocavalcante/go-bzlmod-ast/label"
	bazelversion "github.com/albertocavalcante/go-bzlmod/selection/version"

	"github.com/albertocavalcante/bz/internal/coord"
)

// UpdateType represents the type of version update.
type UpdateType int

const (
	// None indicates no newer version is available.
	None UpdateType = iota
	// Patch indicates a patch version update (x.y.Z).
	Patch
	// Minor indicates a minor version update (x.Y.z).
	Minor
	// Major indicates a major version update (X.y.z).
	Major
	// Unknown indicates the current version couldn't be compared.
	Unknown
	// NonSemVer indicates a verified Bazel upgrade without a SemVer bump type.
	NonSemVer
)

// String returns a human-readable representation of the update type.
func (u UpdateType) String() string {
	switch u {
	case None:
		return "-"
	case Patch:
		return "patch"
	case Minor:
		return "minor"
	case Major:
		return "major"
	case NonSemVer:
		return "non-semver"
	default:
		return "unknown"
	}
}

// IsUpgrade reports whether the comparison found a newer version.
func (u UpdateType) IsUpgrade() bool {
	switch u {
	case Patch, Minor, Major, NonSemVer:
		return true
	default:
		return false
	}
}

// ErrUnsupportedBazelVersion reports a valid Bazel upgrade that bz cannot read
// back from MODULE.bazel with its current parser.
var ErrUnsupportedBazelVersion = errors.New("bz MODULE.bazel parser does not support this Bazel version")

// RegistryUpgrade compares a dependency against the highest non-yanked stable
// candidate, or the highest prerelease if there is no stable candidate.
// Invalid unyanked registry entries produce an error because they cannot be
// ranked safely. An unparseable current version makes the upgrade unverified.
// A newer candidate must also be accepted by the MODULE.bazel parser.
func RegistryUpgrade(current string, versions []string, yanked map[string]string) (string, UpdateType, error) {
	if current == "" {
		return current, None, nil
	}

	latest, candidate, err := selectRegistryVersion(versions, yanked)
	if err != nil {
		return current, None, err
	}
	if latest == "" {
		return current, None, nil
	}

	if installed, err := bazelversion.Parse(current); err == nil {
		// Both versions parsed successfully, so Compare uses Bazel order.
		if bazelversion.Compare(latest, current) <= 0 {
			return latest, None, nil
		}
		if _, err := label.NewVersion(latest); err != nil {
			return latest, None, fmt.Errorf("%w: %q", ErrUnsupportedBazelVersion, latest)
		}
		return latest, classifyBump(current, latest, installed, candidate), nil
	}
	return latest, Unknown, nil
}

// Check reports why a registry version cannot be used: it must be a valid
// registry coordinate and parse as a Bazel version.
func Check(raw string) error {
	if err := coord.ValidateVersion(raw); err != nil {
		return err
	}
	_, err := bazelversion.Parse(raw)
	return err
}

// LatestVersions returns up to n highest versions in Bazel order, oldest first.
// Candidates for which skip returns true are ignored. Entries that fail Check
// cannot be ranked and are returned separately as rejected; they never take
// one of the n slots. Prereleases are dropped whenever a stable candidate
// remains. Equivalent build variants order by spelling, so the version
// without build metadata wins.
func LatestVersions(versions []string, n int, skip func(string) bool) (latest, rejected []string) {
	var stable, prerelease []string
	for _, raw := range versions {
		if skip != nil && skip(raw) {
			continue
		}
		if Check(raw) != nil {
			rejected = append(rejected, raw)
			continue
		}
		parsed, _ := bazelversion.Parse(raw)
		if len(parsed.Prerelease) == 0 {
			stable = append(stable, raw)
		} else {
			prerelease = append(prerelease, raw)
		}
	}
	kept := stable
	if len(kept) == 0 {
		kept = prerelease
	}
	slices.SortStableFunc(kept, compareDescending)
	kept = kept[:min(max(n, 0), len(kept))]
	slices.Reverse(kept)
	return kept, rejected
}

// Latest returns the highest non-yanked version, or "" if there is none.
// Stable versions win over prereleases, as in RegistryUpgrade. Entries that
// fail Check are ignored.
func Latest(versions []string, yanked map[string]string) string {
	best, _ := LatestVersions(versions, 1, isYanked(yanked))
	if len(best) == 0 {
		return ""
	}
	return best[0]
}

// YankLookup returns a function that reports whether a version is yanked and
// why. Bazel parses yanked version keys, so equivalent build spellings are
// yanked together.
func YankLookup(yanked map[string]string) func(string) (string, bool) {
	normalized := make(map[string]string)
	for _, raw := range slices.Sorted(maps.Keys(yanked)) {
		// Build metadata is ignored for identity. Only a prefix that fits a
		// registry coordinate can match a candidate.
		prefix, _, _ := strings.Cut(raw, "+")
		if len(prefix) > coord.MaxCoordinateLen {
			continue
		}
		if parsed, err := bazelversion.Parse(raw); err == nil {
			if _, seen := normalized[parsed.Normalized]; !seen {
				normalized[parsed.Normalized] = yanked[raw]
			}
		}
	}
	return func(candidate string) (string, bool) {
		if reason, ok := yanked[candidate]; ok {
			return reason, true
		}
		parsed, err := bazelversion.Parse(candidate)
		if err != nil {
			return "", false
		}
		reason, ok := normalized[parsed.Normalized]
		return reason, ok
	}
}

func isYanked(yanked map[string]string) func(string) bool {
	lookup := YankLookup(yanked)
	return func(candidate string) bool {
		_, ok := lookup(candidate)
		return ok
	}
}

// Newest returns up to n versions, highest first in Bazel order. Unlike
// LatestVersions it keeps prereleases and entries Bazel cannot parse, which
// order by spelling.
func Newest(versions []string, n int) []string {
	sorted := slices.Clone(versions)
	slices.SortStableFunc(sorted, func(a, b string) int { return compareDescending(a, b) })
	return sorted[:min(max(n, 0), len(sorted))]
}

func compareDescending(a, b string) int {
	if order := bazelversion.Compare(b, a); order != 0 {
		return order
	}
	return strings.Compare(a, b)
}

func selectRegistryVersion(versions []string, yanked map[string]string) (string, bazelversion.ParsedVersion, error) {
	yankedVersion := isYanked(yanked)
	var eligible []string
	for _, candidate := range versions {
		if yankedVersion(candidate) {
			continue
		}
		if err := Check(candidate); err != nil {
			return "", bazelversion.ParsedVersion{}, err
		}
		eligible = append(eligible, candidate)
	}
	best, _ := LatestVersions(eligible, 1, nil)
	if len(best) == 0 {
		return "", bazelversion.ParsedVersion{}, nil
	}
	parsed, err := bazelversion.Parse(best[0])
	return best[0], parsed, err
}

func classifyBump(current, latest string, installed, candidate bazelversion.ParsedVersion) UpdateType {
	from, fromOK := conventionalRelease(current, installed)
	to, toOK := conventionalRelease(latest, candidate)
	if !fromOK || !toOK {
		return NonSemVer
	}
	switch {
	case to[0] != from[0]:
		return Major
	case to[1] != from[1]:
		return Minor
	case to[2] != from[2] || len(candidate.Release) == len(installed.Release):
		// A newer prerelease spelling of the same release is a patch update.
		return Patch
	default:
		// Appending zero-valued segments advances Bazel's ordering without
		// changing a conventional major, minor, or patch number.
		return NonSemVer
	}
}

// conventionalRelease accepts numeric release shorthand for bump labeling.
// Missing segments are zero here and have already been compared by Bazel.
func conventionalRelease(raw string, parsed bazelversion.ParsedVersion) ([3]uint64, bool) {
	var release [3]uint64
	if len(parsed.Release) > len(release) {
		return release, false
	}
	values := release[:0]
	for _, id := range parsed.Release {
		if !id.IsDigitsOnly || (len(id.AsString) > 1 && id.AsString[0] == '0') {
			return release, false
		}
		values = append(values, id.AsNumber)
	}
	for _, id := range parsed.Prerelease {
		if id.IsDigitsOnly && len(id.AsString) > 1 && id.AsString[0] == '0' {
			return release, false
		}
	}
	if _, build, ok := strings.Cut(raw, "+"); ok {
		for id := range strings.SplitSeq(build, ".") {
			if id == "" {
				return release, false
			}
		}
	}
	return release, true
}

// Placeholder values that mean "not set by -ldflags".
const (
	// UnsetVersion is the default version string of a build without ldflags.
	UnsetVersion = "dev"
	// UnsetCommit is the default commit string of a build without ldflags.
	UnsetCommit = "none"
	// UnsetDate is the default build date of a build without ldflags.
	UnsetDate = "unknown"
)

const shortCommitLen = 7

// Info describes the running binary.
type Info struct {
	Version string
	Commit  string
	Date    string
}

// Resolve merges link-time values with the build metadata embedded by the Go
// toolchain. A link-time value (-ldflags -X) wins when it differs from its
// placeholder; otherwise the module version and vcs.* settings from bi are
// used, which is what `go install module@version` and `go build` in a VCS
// checkout provide. A leading "v" is dropped from the version either way.
// bi may be nil.
func Resolve(ldVersion, ldCommit, ldDate string, bi *debug.BuildInfo) Info {
	info := resolve(ldVersion, ldCommit, ldDate, bi)
	info.Version = trimV(info.Version)
	return info
}

// trimV drops the leading "v" of a semver-looking version ("v1.2.3" becomes
// "1.2.3") so tagged releases and go install builds display the same form.
func trimV(v string) string {
	if len(v) > 1 && v[0] == 'v' && v[1] >= '0' && v[1] <= '9' {
		return v[1:]
	}
	return v
}

func resolve(ldVersion, ldCommit, ldDate string, bi *debug.BuildInfo) Info {
	info := Info{Version: ldVersion, Commit: ldCommit, Date: ldDate}
	if bi == nil {
		return info
	}

	if isUnset(info.Version, UnsetVersion) {
		if v := bi.Main.Version; v != "" && v != "(devel)" {
			info.Version = v
		}
	}

	var revision, vcsTime string
	var modified bool
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.time":
			vcsTime = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}

	if isUnset(info.Commit, UnsetCommit) && revision != "" {
		if len(revision) > shortCommitLen {
			revision = revision[:shortCommitLen]
		}
		if modified {
			revision += "-dirty"
		}
		info.Commit = revision
	}
	if isUnset(info.Date, UnsetDate) && vcsTime != "" {
		info.Date = vcsTime
	}
	return info
}

func isUnset(value, placeholder string) bool {
	return value == "" || value == placeholder
}

// Current resolves Info for the running binary from the given link-time values.
func Current(ldVersion, ldCommit, ldDate string) Info {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		bi = nil
	}
	return Resolve(ldVersion, ldCommit, ldDate, bi)
}
