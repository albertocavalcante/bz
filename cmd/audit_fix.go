package cmd

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	bazelversion "github.com/albertocavalcante/go-bzlmod/selection/version"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/display"
	"github.com/albertocavalcante/bz/internal/module"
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
	// Note qualifies Command, such as the registry setting it needs.
	Note string `json:"note,omitempty"`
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

// orderable reports why bz cannot tell, in Bazel version order, which versions
// v affects. Only SEMVER ranges of introduced and fixed events qualify:
// ECOSYSTEM versions follow each ecosystem's own rules
// (https://ossf.github.io/osv-schema/#affectedrangestype-field), and
// last_affected and limit can leave affected versions out
// (https://ossf.github.io/osv-schema/#affectedrangesevents-fields). A GIT range
// without a fixed commit may mean no version is fixed.
func orderable(v *osv.Vulnerability) error {
	semver := false
	for _, r := range v.Ranges {
		switch r.Type {
		case "SEMVER":
			semver = true
			for _, e := range r.Events {
				if e.LastAffected != "" || e.Limit != "" {
					return fmt.Errorf("OSV record %s ends a range with last_affected or limit, which can leave affected versions out", v.ID)
				}
			}
		case "GIT":
			if !slices.ContainsFunc(r.Events, func(e osv.Event) bool { return e.Fixed != "" }) {
				return fmt.Errorf("OSV record %s has a GIT range with no fixed commit", v.ID)
			}
		case "":
			return fmt.Errorf("OSV record %s has a range with no type", v.ID)
		default:
			return fmt.Errorf("OSV record %s uses %s ranges, whose version order bz cannot reproduce", v.ID, r.Type)
		}
	}
	if !semver {
		return fmt.Errorf("OSV record %s has no SEMVER range for this package", v.ID)
	}
	return nil
}

// affects reports whether v affects ver, following the OSV schema's
// IsVulnerable (https://ossf.github.io/osv-schema/#evaluation) in Bazel version
// order, for records orderable accepts. GIT ranges name commits, not
// versions, so they are skipped.
func affects(v *osv.Vulnerability, ver string) (bool, error) {
	if err := orderable(v); err != nil {
		return false, err
	}
	if err := bazelOrder(ver); err != nil {
		return false, err
	}
	if slices.Contains(v.Affected, ver) {
		return true, nil
	}
	for _, r := range v.Ranges {
		if r.Type != "SEMVER" {
			continue
		}
		hit, err := inRange(r.Events, ver)
		if err != nil || hit {
			return hit, err
		}
	}
	return false, nil
}

// inRange evaluates one SEMVER range of introduced and fixed events for ver.
func inRange(events []osv.Event, ver string) (bool, error) {
	for _, e := range events {
		if e.Introduced != "0" {
			if err := bazelOrder(eventVersion(e)); err != nil {
				return false, err
			}
		}
	}
	timeline := slices.Clone(events)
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
		if e.Introduced != "" {
			vulnerable = vulnerable || e.Introduced == "0" || bazelversion.Compare(ver, e.Introduced) >= 0
		} else {
			vulnerable = vulnerable && bazelversion.Compare(ver, e.Fixed) < 0
		}
	}
	return vulnerable, nil
}

// eventVersion is the version of an introduced or fixed event.
func eventVersion(e osv.Event) string {
	return cmp.Or(e.Introduced, e.Fixed)
}

// fixedVersion is the lowest fixed event above current that v does not
// affect, or "" when the record names none. current must be a version v
// affects in Bazel order.
func fixedVersion(v *osv.Vulnerability, current string) (string, error) {
	if len(v.Affected) == 0 && len(v.Ranges) == 0 {
		return "", fmt.Errorf("OSV record %s lists no affected versions for this package", v.ID)
	}
	hit, err := affects(v, current)
	if err != nil {
		return "", err
	}
	if !hit {
		return "", fmt.Errorf("OSV record %s does not cover %s in Bazel version order", v.ID, current)
	}
	var best string
	for _, r := range v.Ranges {
		for _, e := range r.Events {
			if r.Type != "SEMVER" || e.Fixed == "" || bazelversion.Compare(e.Fixed, current) <= 0 ||
				best != "" && bazelversion.Compare(e.Fixed, best) >= 0 {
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

// moduleFix is the --fix suggestion for a module declared in f. bz mod update
// leaves overridden modules alone, so an overridden module that planQuery
// queried (a single_version_override or multiple_version_override without a
// registry) gets the override to edit instead of a command.
func moduleFix(ctx context.Context, f *module.File, reg registry.Registry, cov ModuleCoverage, vulns []*osv.Vulnerability, registrySetting string) AuditFix {
	name, current := cov.Module, cov.Version
	ov, overridden := f.VersionOverride(name)
	edit := ""
	if overridden {
		edit = fmt.Sprintf("edit the %s_override at %s, which bz mod update leaves alone", ov.Type, ov.Location(filepath.Base(f.Path)))
	}
	if cov.Query != nil && cov.Query.Ecosystem == osvGIT {
		problem := "bz cannot suggest a version for a module matched by its GitHub tag yet: OSV's GIT records list commits and tags, not registry versions"
		if edit != "" {
			problem += "; to change it, " + edit
		}
		return AuditFix{Module: name, Version: current, Problem: problem}
	}
	if !overridden {
		return suggestFix(ctx, reg, name, current, vulns, registrySetting)
	}
	fix := suggestFix(ctx, reg, name, current, vulns, "")
	fix.Latest, fix.Command, fix.Note = "", "", ""
	if fix.Target != "" {
		fix.Problem = "to move to it, " + edit
	}
	return fix
}

// openAuditRegistry opens the registry audit reads source.json and versions from,
// the one bz mod update would use, and names the flag or variable that chose
// it, if any.
func openAuditRegistry() (registry.Registry, string, error) {
	url, setting := cli.GetRegistry(), ""
	switch {
	case cli.Global.Registry != "":
		setting = "--registry"
	case url != "":
		setting = "BZ_REGISTRY"
	default:
		url = registry.DefaultBCR
	}
	reg, err := cmdutil.OpenRegistry("audit", url)
	return reg, setting, err
}

// suggestFix chooses the upgrade for one module from its registry metadata.
// vulns are the module's reported vulnerabilities at version current;
// registrySetting names the flag or variable that chose the registry, if any.
func suggestFix(ctx context.Context, reg registry.Registry, name, current string, vulns []*osv.Vulnerability, registrySetting string) AuditFix {
	fix := AuditFix{Module: name, Version: current}
	if current == "" {
		fix.Problem = "the bazel_dep has no version, so bz cannot tell which versions are affected"
		return fix
	}
	for _, v := range vulns {
		if _, err := fixedVersion(v, current); err != nil {
			fix.Problem = "cannot compare versions: " + err.Error()
			return fix
		}
	}
	meta, err := reg.GetMetadata(ctx, name)
	if err != nil {
		fix.Problem = "registry lookup failed: " + err.Error()
		return fix
	}
	unaffected := func(ver string) (bool, error) {
		for _, v := range vulns {
			if hit, err := affects(v, ver); err != nil || hit {
				return false, err
			}
		}
		return true, nil
	}
	if fix.Target, err = lowestUnaffected(meta, current, unaffected); err != nil {
		fix.Problem = "cannot compare versions: " + err.Error()
		return fix
	}
	if fix.Target == "" {
		fix.Problem = "no registry version is free of these vulnerabilities"
		return fix
	}

	latest, kind, err := bzversion.RegistryUpgrade(current, meta.Versions, meta.YankedVersions)
	if err != nil {
		fix.Problem = "cannot tell which version bz mod update would choose: " + err.Error()
		return fix
	}
	if !kind.IsUpgrade() {
		fix.Problem = "bz mod update would keep " + current + "; set the version in MODULE.bazel"
		return fix
	}
	fix.Latest = latest
	// lowestUnaffected already evaluated latest, so this cannot fail.
	switch ok, _ := unaffected(latest); {
	case !ok:
		fix.Problem = fmt.Sprintf("bz mod update would move to %s, which is still affected; set the version in MODULE.bazel", latest)
	case coord.ValidateModuleName(name) != nil:
		fix.Problem = "the module name is not valid, so no command is suggested"
	default:
		fix.Command = "bz mod update " + name
		if registrySetting != "" {
			// The URL may carry credentials, so only the setting is named.
			fix.Note = "this audit read the registry set by " + registrySetting + "; run the command with the same " + registrySetting
		}
	}
	return fix
}

// lowestUnaffected is the lowest non-yanked registry version above current,
// stable if any is, that unaffected accepts.
func lowestUnaffected(meta *registry.Metadata, current string, unaffected func(string) (bool, error)) (string, error) {
	yanked := bzversion.YankLookup(meta.YankedVersions)
	var target string
	stableTarget := false
	for _, cand := range meta.Versions {
		if _, y := yanked(cand); y || bzversion.Check(cand) != nil || bazelversion.Compare(cand, current) <= 0 {
			continue
		}
		ok, err := unaffected(cand)
		if err != nil {
			return "", err
		}
		if !ok {
			continue
		}
		parsed, _ := bazelversion.Parse(cand)
		stable := len(parsed.Prerelease) == 0
		if target == "" || (stable && !stableTarget) ||
			(stable == stableTarget && bazelversion.Compare(cand, target) < 0) {
			target, stableTarget = cand, stable
		}
	}
	return target, nil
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
		if f.Command == "" {
			fmt.Fprintf(w, "    note: %s\n", display.Escape(f.Problem))
			continue
		}
		// The command stands alone on its line so it can be copied as is.
		fmt.Fprintf(w, "    %s\n", f.Command)
		fmt.Fprintf(w, "    (moves to %s, the latest version, also unaffected)\n", display.Escape(f.Latest))
		if f.Note != "" {
			fmt.Fprintf(w, "    note: %s\n", display.Escape(f.Note))
		}
	}
}
