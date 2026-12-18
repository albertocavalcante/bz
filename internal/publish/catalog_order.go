package publish

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/albertocavalcante/go-bzlmod-ast/bazelversion"

	"github.com/albertocavalcante/bz/internal/coord"
)

// VersionOrder selects the comparator for metadata.json, independently of
// directory identity. An empty order is invalid.
type VersionOrder string

const (
	BazelOrder VersionOrder = "bazel"
	BCROrder   VersionOrder = "bcr"
)

// BCR's Version.Identifier converts digit-only segments to integers. Bazel
// also compares their spelling, which can reverse the order of 1.01.1 and 1.1.0.
// https://github.com/bazelbuild/bazel-central-registry/blob/208560132f1f15c423ac5839c81b5cc9b639deeb/tools/registry.py#L170-L213
func compareBCR(a, b bazelversion.Version) int {
	compare := func(x, y bazelversion.Identifier) int {
		switch {
		case x.IsNumeric() && y.IsNumeric():
			return cmp.Compare(x.Number(), y.Number())
		case x.IsNumeric():
			return -1
		case y.IsNumeric():
			return 1
		default:
			return cmp.Compare(x.String(), y.String())
		}
	}
	if c := slices.CompareFunc(a.Release(), b.Release(), compare); c != 0 {
		return c
	}
	if a.IsPrerelease() != b.IsPrerelease() {
		if a.IsPrerelease() {
			return -1
		}
		return 1
	}
	return slices.CompareFunc(a.Prerelease(), b.Prerelease(), compare)
}

func catalogVersion(raw string) (bazelversion.Version, error) {
	if err := coord.ValidateVersion(raw); err != nil {
		return bazelversion.Version{}, err
	}
	v, err := bazelversion.Parse(raw)
	if err != nil {
		return bazelversion.Version{}, err
	}
	if v.String() != raw {
		return bazelversion.Version{}, fmt.Errorf("version %q resolves to %q", raw, v.String())
	}
	return v, nil
}

func insertionIndex(versions []string, version string, order VersionOrder) (int, error) {
	compare := bazelversion.Compare
	switch order {
	case BCROrder:
		compare = compareBCR
	case BazelOrder:
	default:
		return 0, errors.New("choose Bazel or BCR version order")
	}
	target, err := catalogVersion(version)
	if err != nil {
		return 0, err
	}
	latest := target
	index := len(versions)
	seen := make(map[string]bool, len(versions))
	var previous bazelversion.Version
	for i, raw := range versions {
		v, err := catalogVersion(raw)
		if err != nil {
			return 0, err
		}
		if seen[raw] {
			return 0, fmt.Errorf("duplicate version %q", raw)
		}
		seen[raw] = true
		if i > 0 && compare(previous, v) > 0 {
			return 0, fmt.Errorf("versions out of order at %q", raw)
		}
		if index == len(versions) && (raw == version || compare(v, target) > 0) {
			index = i
		}
		if v.Compare(latest) > 0 {
			latest = v
		}
		previous = v
	}
	// The BCR validator uses the last entry for its latest-yank check.
	// Surface a disagreement rather than silently changing that decision.
	if order == BCROrder {
		last := version
		if index < len(versions) {
			last = versions[len(versions)-1]
		}
		if latest.String() != last {
			return 0, fmt.Errorf("latest version differs: BCR selects %s, Bazel selects %s", last, latest)
		}
	}
	return index, nil
}
