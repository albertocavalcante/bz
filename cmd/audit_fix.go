package cmd

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	bazelversion "github.com/albertocavalcante/go-bzlmod/selection/version"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/display"
	"github.com/albertocavalcante/bz/internal/osv"
	"github.com/albertocavalcante/bz/internal/registry"
	bzversion "github.com/albertocavalcante/bz/internal/version"
)

// AuditFix is the --fix suggestion for one vulnerable module.
type AuditFix struct {
	Module  string `json:"module"`
	Version string `json:"version"`
	// Target is the lowest non-yanked registry version, stable if any is,
	// that none of the module's reported vulnerabilities affects.
	Target string `json:"target,omitempty"`
	// Latest is the version bz mod update would move to.
	Latest string `json:"latest,omitempty"`
	// Command is set when Latest is also unaffected, so running it fixes them.
	Command string `json:"command,omitempty"`
	// Problem says why Target or Command is missing.
	Problem string `json:"problem,omitempty"`
}

// bazelOrder checks that every version parses as a Bazel version, so
// bazelversion.Compare orders them as Bazel does (Version.java, COMPARATOR)
// instead of falling back to string order.
func bazelOrder(versions ...string) error {
	for _, v := range versions {
		if bzversion.Check(v) != nil {
			return fmt.Errorf("%q is not a Bazel version", v)
		}
	}
	return nil
}

// affects reports whether v affects ver, following the OSV schema's
// IsVulnerable (https://ossf.github.io/osv-schema/#evaluation) in Bazel version
// order. GIT ranges name commits, not versions, so they are skipped.
func affects(v *osv.Vulnerability, ver string) (bool, error) {
	if err := bazelOrder(ver); err != nil {
		return false, err
	}
	if slices.Contains(v.Affected, ver) {
		return true, nil
	}
	for _, r := range v.Ranges {
		if r.Type == "GIT" {
			continue
		}
		hit, err := inRange(r.Events, ver)
		if err != nil || hit {
			return hit, err
		}
	}
	return false, nil
}

// inRange evaluates one range's timeline for ver, which bazelOrder accepted.
func inRange(events []osv.Event, ver string) (bool, error) {
	var timeline []osv.Event
	limited, belowLimit := false, false
	for _, e := range events {
		if e.Limit == "" {
			if e.Introduced != "0" {
				if err := bazelOrder(eventVersion(e)); err != nil {
					return false, err
				}
			}
			timeline = append(timeline, e)
			continue
		}
		limited = true
		if strings.Contains(e.Limit, "*") {
			belowLimit = true
			continue
		}
		if err := bazelOrder(e.Limit); err != nil {
			return false, err
		}
		belowLimit = belowLimit || bazelversion.Compare(ver, e.Limit) < 0
	}
	if limited && !belowLimit {
		return false, nil
	}

	slices.SortStableFunc(timeline, func(a, b osv.Event) int {
		// "introduced": "0" sorts before every version.
		switch az, bz := a.Introduced == "0", b.Introduced == "0"; {
		case az && bz:
			return 0
		case az:
			return -1
		case bz:
			return 1
		}
		return bazelversion.Compare(eventVersion(a), eventVersion(b))
	})
	vulnerable := false
	for _, e := range timeline {
		switch {
		case e.Introduced != "":
			vulnerable = vulnerable || e.Introduced == "0" || bazelversion.Compare(ver, e.Introduced) >= 0
		case e.Fixed != "":
			vulnerable = vulnerable && bazelversion.Compare(ver, e.Fixed) < 0
		default:
			vulnerable = vulnerable && bazelversion.Compare(ver, e.LastAffected) <= 0
		}
	}
	return vulnerable, nil
}

// eventVersion is the one version an event carries.
func eventVersion(e osv.Event) string {
	return cmp.Or(e.Introduced, e.Fixed, e.LastAffected, e.Limit)
}

// fixedVersion is the lowest fixed event above current that v does not
// affect, or "" when the record names none (an unfixed range, or only a
// last_affected bound). current must be a version v affects in Bazel order.
func fixedVersion(v *osv.Vulnerability, current string) (string, error) {
	hit, err := affects(v, current)
	if err != nil {
		return "", err
	}
	if !hit {
		if len(v.Affected) == 0 && len(v.Ranges) == 0 {
			return "", fmt.Errorf("OSV record %s lists no affected versions for this package", v.ID)
		}
		return "", fmt.Errorf("OSV record %s does not cover %s in Bazel version order", v.ID, current)
	}
	var best string
	for _, r := range v.Ranges {
		for _, e := range r.Events {
			if r.Type == "GIT" || e.Fixed == "" {
				continue
			}
			if err := bazelOrder(e.Fixed); err != nil {
				return "", err
			}
			if bazelversion.Compare(e.Fixed, current) <= 0 || best != "" && bazelversion.Compare(e.Fixed, best) >= 0 {
				continue
			}
			hit, err := affects(v, e.Fixed)
			if err != nil {
				return "", err
			}
			if !hit {
				best = e.Fixed
			}
		}
	}
	return best, nil
}

// suggestFix chooses the upgrade for one module from its registry metadata.
// vulns are the module's reported vulnerabilities at version current.
func suggestFix(ctx context.Context, reg registry.Registry, name, current string, vulns []*osv.Vulnerability) AuditFix {
	fix := AuditFix{Module: name, Version: current}
	if current == "" {
		fix.Problem = "the bazel_dep has no version, so bz cannot tell which versions are affected"
		return fix
	}
	for _, v := range vulns {
		if _, err := fixedVersion(v, current); err != nil {
			fix.Problem = "cannot tell which versions are affected: " + err.Error()
			return fix
		}
	}
	meta, err := reg.GetMetadata(ctx, name)
	if err != nil {
		fix.Problem = "registry lookup failed: " + err.Error()
		return fix
	}
	unaffected := func(ver string) bool {
		for _, v := range vulns {
			if hit, err := affects(v, ver); err != nil || hit {
				return false
			}
		}
		return true
	}

	stableTarget := false
	for _, cand := range meta.Versions {
		if _, yanked := meta.YankedVersions[cand]; yanked || bzversion.Check(cand) != nil {
			continue
		}
		if bazelversion.Compare(cand, current) <= 0 || !unaffected(cand) {
			continue
		}
		parsed, _ := bazelversion.Parse(cand)
		stable := len(parsed.Prerelease) == 0
		if fix.Target == "" || (stable && !stableTarget) ||
			(stable == stableTarget && bazelversion.Compare(cand, fix.Target) < 0) {
			fix.Target, stableTarget = cand, stable
		}
	}
	if fix.Target == "" {
		fix.Problem = "no registry version is free of these vulnerabilities"
		return fix
	}

	latest, kind, err := bzversion.RegistryUpgrade(current, meta.Versions, meta.YankedVersions)
	switch {
	case err != nil:
		fix.Problem = "cannot tell which version bz mod update would choose: " + err.Error()
	case !kind.IsUpgrade():
		fix.Problem = "bz mod update would keep " + current + "; set the version in MODULE.bazel"
	case !unaffected(latest):
		fix.Latest = latest
		fix.Problem = fmt.Sprintf("bz mod update would move to %s, which is still affected; set the version in MODULE.bazel", latest)
	case coord.ValidateModuleName(name) != nil:
		fix.Latest = latest
		fix.Problem = "the module name is not valid, so no command is suggested"
	default:
		fix.Latest = latest
		fix.Command = "bz mod update " + name
	}
	return fix
}

// printAuditFixes renders the suggestions; every value from OSV, the registry
// or MODULE.bazel goes through display.Escape.
func printAuditFixes(w io.Writer, fixes []AuditFix) {
	if len(fixes) == 0 {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Suggested fixes:")
	for _, f := range fixes {
		if f.Target == "" {
			fmt.Fprintf(w, "  %s %s: %s\n", display.Escape(f.Module), display.Escape(f.Version), display.Escape(f.Problem))
			continue
		}
		fmt.Fprintf(w, "  %s %s -> %s, the lowest registry version none of these vulnerabilities affect\n",
			display.Escape(f.Module), display.Escape(f.Version), display.Escape(f.Target))
		if f.Command != "" {
			fmt.Fprintf(w, "    %s    # moves to %s, the latest version, also unaffected\n", f.Command, display.Escape(f.Latest))
		} else {
			fmt.Fprintf(w, "    note: %s\n", display.Escape(f.Problem))
		}
	}
}
