package cmd

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/display"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/osv"
	"github.com/albertocavalcante/bz/internal/registry"
)

var (
	auditFormat       string
	auditSeverity     string
	auditSuggestFixes bool
	auditEcosystem    string
	auditUnverified   bool

	auditAllowUnchecked bool
)

// osvClient replaces the OSV API client in tests. It is nil in production, where
// the client is built when an audit runs, so nothing is created at package init.
var osvClient osv.Client

func auditOSVClient() osv.Client {
	if osvClient != nil {
		return osvClient
	}
	return osv.NewClient()
}

var auditCmd = &cobra.Command{
	Use:   "audit",
	Args:  cmdutil.NoArgs,
	Short: "Scan direct dependencies for known vulnerabilities in OSV",
	Long: `Scan the direct dependencies in MODULE.bazel for known security
vulnerabilities using the Open Source Vulnerabilities (OSV) database.

OSV files records under upstream names, not Bazel module names. bz reads each
module's source.json from the registry and, when it fetches a GitHub release
asset, tag archive or git_repository tag, queries OSV's GIT ecosystem for that
repository at that tag. Other modules are listed as unmatchable, with the
reason. OSV knows only the repositories and tags its records name, so finding
nothing does not show a module is free of vulnerabilities.

--ecosystem instead queries that OSV ecosystem for every module, using the
Bazel module name as the package name. It only finds modules whose name equals
the upstream package name; bz says so and prints a note on stderr.

A module pinned by single_version_override is queried at the pinned version;
other overridden modules (git, archive, local_path, multiple_version, or an
override that names a registry) are unmatchable. Transitive dependencies are not
audited; direct dependencies include dev_dependency modules. Every run reports
how many direct dependencies were queried and lists each one that was not,
with the reason.

The Fixed In column is the record's lowest fixed version above the module's
version, or - when the record names none that bz can compare in Bazel version
order. A - is not "no fix": an ECOSYSTEM or GIT range can name a fix that bz
cannot order.

--suggest-fixes suggests per module the lowest non-yanked registry version
that none of the reported vulnerabilities affect, compared in Bazel version
order; only advisories with SEMVER ranges of introduced and fixed events can
be compared. Each suggestion comes with the command that applies it,
"bz mod update <module>@<target>", or says why there is none. It needs
--ecosystem, and each suggestion names the ecosystem that matched the module
by name, so check that the module is that project. --format=json includes the
same suggestions under "fixes".

Exit status is non-zero when vulnerabilities are found, when any lookup fails,
or when any module is unmatchable. --allow-unchecked accepts unmatchable
modules; failed lookups and vulnerabilities still fail the run.

Examples:
  bz audit                                 # Query each module's upstream repository at its tag
  bz audit --format=json                   # Output as JSON
  bz audit --severity=high                 # Only show high/critical vulnerabilities
  bz audit --allow-unchecked               # Do not fail on unmatchable modules
  bz audit --ecosystem=Go                  # Query every module as a Go package named after the module
  bz audit --ecosystem=Go --suggest-fixes  # Also suggest registry versions that fix the findings`,
	RunE:          runAudit,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configureAuditCmd() {
	cmdutil.AddFormatFlag(auditCmd, &auditFormat)
	auditCmd.Flags().StringVar(&auditSeverity, "severity", "", "Minimum severity to report (critical, high, medium, low)")
	auditCmd.Flags().BoolVar(&auditSuggestFixes, "suggest-fixes", false,
		"Suggest the registry version that fixes each finding and the bz mod update command for it; needs --ecosystem (matches are by module name) and reads the registry")
	auditCmd.Flags().StringVar(&auditEcosystem, "ecosystem", "", "OSV ecosystem to query for every module, with the module name as the package name (e.g., Go, PyPI, crates.io, npm, Maven)")
	auditCmd.Flags().BoolVar(&auditUnverified, "ecosystem-unverified", false, "Accept an --ecosystem name that is not in bz's list of OSV ecosystems (a misspelling then matches nothing)")
	auditCmd.Flags().BoolVar(&auditAllowUnchecked, "allow-unchecked", false, "Do not fail on unmatchable modules (failed lookups and vulnerabilities still fail)")
	rootCmd.AddCommand(auditCmd)
}

// AuditResult represents the JSON output structure for audit results.
type AuditResult struct {
	Total           int              `json:"total"`
	Vulnerable      int              `json:"vulnerable"`
	Vulnerabilities []AuditVuln      `json:"vulnerabilities"`
	Summary         AuditSummary     `json:"summary"`
	Modules         []ModuleCoverage `json:"modules"`
	Fixes           []AuditFix       `json:"fixes,omitempty"`
}

// AuditVuln represents a single vulnerability finding.
type AuditVuln struct {
	Module   string   `json:"module"`
	Version  string   `json:"version"`
	ID       string   `json:"id"`
	Summary  string   `json:"summary"`
	Severity string   `json:"severity"`
	Fixed    string   `json:"fixed,omitempty"`
	Link     string   `json:"link,omitempty"`
	Aliases  []string `json:"aliases,omitempty"`
}

// validSeverities lists the values accepted by --severity.
var validSeverities = []string{"critical", "high", "medium", "low"}

// parseSeverityFlag validates the --severity value. An empty value means no filter.
func parseSeverityFlag(value string) (osv.Severity, error) {
	if value == "" {
		return osv.SeverityUnknown, nil
	}
	sev := osv.ParseSeverity(value)
	if sev == osv.SeverityUnknown {
		return sev, fmt.Errorf("invalid --severity %q: must be one of %s", value, strings.Join(validSeverities, ", "))
	}
	return sev, nil
}

// severityFiltered reports whether a finding is hidden by the threshold.
// A finding whose severity could not be determined is never hidden: it could
// be anything, so a threshold must not silently drop it.
func severityFiltered(found, threshold osv.Severity) bool {
	if threshold == osv.SeverityUnknown || found == osv.SeverityUnknown {
		return false
	}
	return found.Order() < threshold.Order()
}

// auditScope is reported in the JSON summary: transitive dependencies are not audited.
const auditScope = "direct"

// plural returns "1 thing" or "N things".
func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, pluralForm)
}

func deps(n int) string   { return plural(n, "direct dependency", "direct dependencies") }
func vulnsN(n int) string { return plural(n, "vulnerability", "vulnerabilities") }

func wasWere(n int) string {
	if n == 1 {
		return "was"
	}
	return "were"
}

// AuditSummary counts the direct dependencies by coverage status.
type AuditSummary struct {
	// Scope says what Total counts: only direct dependencies are audited.
	Scope string `json:"scope"`
	// Ecosystem is set when --ecosystem forced it for every module.
	Ecosystem   string `json:"ecosystem,omitempty"`
	Total       int    `json:"total"`
	Checked     int    `json:"checked"`
	Unmatchable int    `json:"unmatchable"`
	Failed      int    `json:"failed"`
	// Hidden counts findings below the --severity threshold.
	Hidden int `json:"hidden"`
}

func runAudit(cmd *cobra.Command, args []string) error {
	// Check if command is disabled
	if err := cli.CheckCommandAllowed("audit"); err != nil {
		return err
	}

	// Check if offline mode is enabled
	if err := cli.CheckOfflineAllowed("audit"); err != nil {
		var offlineErr *cli.OfflineModeError
		if errors.As(err, &offlineErr) {
			offlineErr.Description = "to query OSV database"
		}
		return err
	}

	minSeverity, err := parseSeverityFlag(auditSeverity)
	if err != nil {
		return err
	}

	ecosystem, err := resolveEcosystem(cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}

	var reg registry.Registry
	var registrySetting string
	if ecosystem == "" || auditSuggestFixes {
		if reg, registrySetting, err = openAuditRegistry(); err != nil {
			return err
		}
	}

	out := cmd.OutOrStdout()

	if len(f.Deps) == 0 {
		if auditFormat == cmdutil.FormatJSON {
			return printAuditJSON(out, nil, nil, nil, AuditSummary{Scope: auditScope})
		}
		fmt.Fprintln(out, "No dependencies found in MODULE.bazel")
		return nil
	}

	ctx := cmdutil.CommandContext(cmd)

	var allVulns []AuditVuln
	var modules []ModuleCoverage
	var fixes []AuditFix
	summary := AuditSummary{Scope: auditScope, Ecosystem: ecosystem, Total: len(f.Deps)}

	osvAPI := auditOSVClient()

	for _, dep := range f.Deps {
		cov := planQuery(ctx, f, reg, ecosystem, dep.Name.String(), dep.VersionArg.Value)
		var vulns []osv.Vulnerability
		if cov.Query != nil {
			var err error
			if vulns, err = osvAPI.Query(ctx, cov.Query.Name, cov.Query.Version, cov.Query.Ecosystem); err != nil {
				cov.Status, cov.Reason = statusFailed, "query failed: "+err.Error()
			} else {
				cov.Status = statusChecked
			}
		}
		modules = append(modules, cov)
		switch cov.Status {
		case statusChecked:
			summary.Checked++
		case statusFailed:
			summary.Failed++
			continue
		default:
			summary.Unmatchable++
			continue
		}

		shown, found, hidden := findings(cov, vulns, minSeverity)
		allVulns = append(allVulns, found...)
		summary.Hidden += hidden
		if auditSuggestFixes && len(shown) > 0 {
			fixes = append(fixes, moduleFix(ctx, f, reg, cov, shown, registrySetting))
		}
	}

	if auditFormat == cmdutil.FormatJSON {
		if err := printAuditJSON(out, allVulns, modules, fixes, summary); err != nil {
			return err
		}
	} else {
		if err := printAuditTable(out, allVulns); err != nil {
			return err
		}
		printAuditFixes(out, fixes)
		printAuditCoverage(out, allVulns, modules, summary, minSeverity)
	}

	verdict := auditVerdict(len(allVulns), summary)
	// An empty answer proves little: say so where CI logs show the exit status.
	switch {
	case verdict != nil || summary.Checked == 0:
	case ecosystem != "":
		fmt.Fprintf(cmd.ErrOrStderr(), "note: --ecosystem=%s queries module names as package names; exit status 0 does not mean the modules were audited\n", ecosystem)
	default:
		fmt.Fprintln(cmd.ErrOrStderr(), "note: OSV knows only the repositories and tags its records name; exit status 0 does not mean the modules are free of vulnerabilities")
	}
	return verdict
}

// findings turns one module's OSV records into reported findings, leaving out
// those below the --severity threshold; shown are the records reported.
func findings(cov ModuleCoverage, vulns []osv.Vulnerability, threshold osv.Severity) (shown []*osv.Vulnerability, found []AuditVuln, hidden int) {
	for i := range vulns {
		v := &vulns[i]
		if severityFiltered(v.Severity, threshold) {
			hidden++
			continue
		}
		shown = append(shown, v)
		// An error leaves Fixed empty, shown as -; --suggest-fixes explains it.
		fixed, _ := fixedVersion(v, cov.Version)
		found = append(found, AuditVuln{
			Module:   cov.Module,
			Version:  cov.Version,
			ID:       v.ID,
			Summary:  v.Summary,
			Severity: string(v.Severity),
			Fixed:    fixed,
			Link:     v.Link,
			Aliases:  v.Aliases,
		})
	}
	return shown, found, hidden
}

// resolveEcosystem validates --ecosystem. A name outside bz's list is an error
// unless --ecosystem-unverified opts in, because OSV matches names exactly and
// a typo would otherwise look like a clean result.
func resolveEcosystem(stderr io.Writer) (string, error) {
	if auditEcosystem == "" {
		if auditUnverified {
			return "", errors.New("--ecosystem-unverified needs --ecosystem")
		}
		if auditSuggestFixes {
			return "", errors.New("--suggest-fixes needs --ecosystem: bz suggests versions only for modules matched by name in an OSV ecosystem\n" +
				"note: a module matched by its GitHub tag has OSV records with commits, not registry versions\n" +
				"help: add --ecosystem=<name>, or drop --suggest-fixes")
		}
		return "", nil
	}
	eco, err := osv.ParseEcosystem(auditEcosystem)
	if err == nil {
		return eco, nil
	}
	if !auditUnverified {
		return "", fmt.Errorf("invalid --ecosystem: %w", err)
	}
	if !osv.IsSaneEcosystemName(auditEcosystem) {
		return "", fmt.Errorf("invalid --ecosystem %q: not a plausible ecosystem name", osv.Truncate(auditEcosystem, 64))
	}
	fmt.Fprintf(stderr, "warning: --ecosystem=%s is not in bz's list of OSV ecosystems (2026-11-24); a misspelling would silently match nothing\n", auditEcosystem)
	return auditEcosystem, nil
}

// auditVerdict turns the findings and coverage into the command's exit status.
// Vulnerabilities and failed lookups always fail the run; unmatchable modules
// fail it unless --allow-unchecked is set.
func auditVerdict(vulns int, s AuditSummary) error {
	var parts []string
	if vulns > 0 {
		parts = append(parts, vulnsN(vulns)+" found")
	}
	if s.Failed > 0 {
		parts = append(parts, fmt.Sprintf("lookups failed for %d of %s", s.Failed, deps(s.Total)))
	}
	if n := s.Unmatchable; n > 0 && !auditAllowUnchecked {
		parts = append(parts, fmt.Sprintf("%d of %s %s unmatchable (use --allow-unchecked to accept this)", n, deps(s.Total), wasWere(n)))
	}
	if len(parts) == 0 {
		return nil
	}
	return errors.New(strings.Join(parts, "; "))
}

// printAuditCoverage states what was and was not queried, so a clean-looking
// result can never be mistaken for full coverage. It says "queried", never
// "checked" or "clean": OSV answers only for what its records name.
func printAuditCoverage(w io.Writer, vulns []AuditVuln, modules []ModuleCoverage, s AuditSummary, threshold osv.Severity) {
	if len(vulns) > 0 {
		fmt.Fprintln(w)
	}
	if s.Ecosystem != "" {
		as := fmt.Sprintf("as %s packages", s.Ecosystem)
		if s.Total == 1 {
			as = fmt.Sprintf("as a %s package", s.Ecosystem)
		}
		fmt.Fprintf(w, "Queried %d of %s %s named after the module.\n", s.Checked, deps(s.Total), as)
	} else {
		// OSV matches the repository name case-sensitively and answers an
		// unknown tag as if it were clean, so show what was asked.
		at, end := "their upstream GitHub tags", "."
		if s.Total == 1 {
			at = "its upstream GitHub tag"
		}
		if s.Checked > 0 {
			end = ":"
		}
		fmt.Fprintf(w, "Queried %d of %s at %s%s\n", s.Checked, deps(s.Total), at, end)
		for _, m := range modules {
			if m.Status == statusChecked {
				fmt.Fprintf(w, "  - %s@%s: %s at %s\n", display.Escape(m.Module), display.Escape(m.Version), display.Escape(m.Query.Name), display.Escape(m.Query.Version))
			}
		}
	}
	for _, group := range []struct {
		status, title string
		n             int
	}{{statusUnmatchable, "Unmatchable", s.Unmatchable}, {statusFailed, "Failed", s.Failed}} {
		if group.n == 0 {
			continue
		}
		fmt.Fprintf(w, "%s (%d):\n", group.title, group.n)
		for _, m := range modules {
			if m.Status == group.status {
				fmt.Fprintf(w, "  - %s@%s: %s\n", display.Escape(m.Module), display.Escape(m.Version), display.Escape(m.Reason))
			}
		}
	}
	if s.Hidden > 0 {
		fmt.Fprintf(w, "%s below the %s threshold %s not shown.\n", vulnsN(s.Hidden), threshold, wasWere(s.Hidden))
	}
	if len(vulns) == 0 {
		printNoRecords(w, s, threshold)
	}
}

func printAuditJSON(w io.Writer, vulns []AuditVuln, modules []ModuleCoverage, fixes []AuditFix, summary AuditSummary) error {
	summary.Scope = auditScope
	// Count unique vulnerable modules
	vulnModules := make(map[string]bool)
	for i := range vulns {
		v := &vulns[i]
		vulnModules[v.Module+"@"+v.Version] = true
	}

	result := AuditResult{
		Total:           summary.Total,
		Vulnerable:      len(vulnModules),
		Vulnerabilities: vulns,
		Summary:         summary,
		Modules:         modules,
		Fixes:           fixes,
	}
	if result.Modules == nil {
		result.Modules = []ModuleCoverage{}
	}

	if result.Vulnerabilities == nil {
		result.Vulnerabilities = []AuditVuln{}
	}

	var buf bytes.Buffer
	if err := cmdutil.WriteJSON(&buf, result); err != nil {
		return err
	}
	_, err := w.Write(display.EscapeJSON(buf.Bytes()))
	return err
}

func printAuditTable(w io.Writer, vulns []AuditVuln) error {
	if len(vulns) == 0 {
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)

	// Header
	fmt.Fprintln(tw, "Module\tVersion\tID\tSeverity\tSummary\tFixed In")
	fmt.Fprintln(tw, "------\t-------\t--\t--------\t-------\t--------")

	for i := range vulns {
		v := &vulns[i]
		// 49 runes and "…" keep the column at the 50 characters it always had.
		summary := display.Escape(osv.Truncate(v.Summary, 49))
		severityColored := colorizeSeverity(v.Severity)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", display.Escape(v.Module), display.Escape(v.Version), display.Escape(v.ID),
			severityColored, summary, cmp.Or(display.Escape(v.Fixed), "-"))
	}

	return tw.Flush()
}

// colorizeSeverity returns the severity string with appropriate color.
func colorizeSeverity(severity string) string {
	switch strings.ToUpper(severity) {
	case "CRITICAL", "HIGH":
		return cli.Error(severity) // Red for critical/high
	case "MEDIUM":
		return cli.Warning(severity) // Yellow for medium
	case "LOW":
		return cli.Info(severity) // Blue for low
	default:
		return severity
	}
}

// printNoRecords words an empty result so it only claims what was actually
// queried; failed and unmatchable modules produced no data at all.
func printNoRecords(w io.Writer, s AuditSummary, threshold osv.Severity) {
	if s.Checked == 0 {
		fmt.Fprintln(w, "No direct dependency could be queried; no OSV data was obtained.")
		return
	}
	found := "No OSV records found"
	if threshold != osv.SeverityUnknown {
		found = fmt.Sprintf("No OSV records at or above %s found", threshold)
	}
	if s.Ecosystem == "" {
		where := "for these repositories and tags"
		if s.Checked < s.Total {
			at := "at their upstream tags"
			if s.Checked == 1 {
				at = "at its upstream tag"
			}
			where = fmt.Sprintf("for the %s that could be queried, %s", deps(s.Checked), at)
		}
		fmt.Fprintf(w, "%s %s; this does not show the modules are free of vulnerabilities.\n", found, where)
		return
	}
	if s.Checked == s.Total {
		fmt.Fprintf(w, "%s under these names in %s; this does not show the modules are free of vulnerabilities.\n", found, s.Ecosystem)
		return
	}
	names := "their names"
	if s.Checked == 1 {
		names = "its name"
	}
	fmt.Fprintf(w, "%s for the %s that could be queried, under %s in %s; this does not show the modules are free of vulnerabilities.\n",
		found, deps(s.Checked), names, s.Ecosystem)
}
