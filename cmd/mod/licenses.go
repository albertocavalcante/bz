package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

var (
	licensesFormat          string
	licensesCheck           bool
	licensesAllow           []string
	licensesDeny            []string
	licensesAllowUnknown    bool
	licensesAllowOverridden bool
)

var licensesCmd = &cobra.Command{
	Use:   "licenses",
	Args:  cmdutil.NoArgs,
	Short: "Show license information for dependencies",
	Long: `Display license information for all dependencies in MODULE.bazel.
Direct dependencies include dev_dependency modules.

Reads the "license" key of each registry source.json. That key is specific to
bz: the Bazel Central Registry does not publish license data, so against it
every module is Unknown. A module is "unchecked" when its source.json could
not be fetched or parsed, or its license value is not a string. A module whose
override takes it from somewhere other than the registry (git, archive,
local_path, or an override that names a registry) is "overridden": no license
is read, it is listed apart and not counted as checked or unchecked, and
--check fails on it because its license cannot be verified, unless
--allow-overridden accepts it. A
single_version_override that sets "version" is looked up at that version.

--allow, --deny, --allow-unknown and --allow-overridden each turn on the license
check, which --check alone does not: it needs --allow or --deny. The check
fails when any module is unchecked, and when any license is Unknown unless
--allow-unknown is given. --allow and --deny compare single license
identifiers exactly (case-insensitively), such as MIT; bz does not validate
values against the SPDX License List, so GPL-3.0 does not match GPL-3.0-only
or GPL-3.0-or-later and a misspelling such as GPLv3 matches nothing. In --deny,
list every identifier you mean, current and deprecated. Prefer --allow for
compliance gates. A compound expression (OR,
AND, WITH, "+", "/", ",") is reported as not evaluated and fails the check.
NOASSERTION and "unknown" count as Unknown. NONE means the module has no
license: it is shown as NONE and always fails --check, even with
--allow-unknown.

--format=json emits the modules, the summary counts and the check result as one
JSON document, and a failed check still exits non-zero. The text output ends
with a Summary line.

Examples:
  bz mod licenses                         # List all licenses
  bz mod licenses --format=json           # Output as JSON
  bz mod licenses --deny=GPL-3.0-only,GPL-3.0-or-later
  bz mod licenses --allow=MIT,Apache-2.0`,
	RunE: runLicenses,
}

func configureLicensesCmd() {
	cmdutil.AddFormatFlag(licensesCmd, &licensesFormat)
	licensesCmd.Flags().BoolVar(&licensesCheck, "check", false,
		"Check licenses against the policy; implied by --allow, --deny, --allow-unknown and --allow-overridden")
	licensesCmd.Flags().StringSliceVar(&licensesAllow, "allow", nil, "License identifiers to allow, comma-separated or repeated")
	licensesCmd.Flags().BoolVar(&licensesAllowUnknown, "allow-unknown", false, "Accept modules whose license is Unknown (applies to a license check)")
	licensesCmd.Flags().BoolVar(&licensesAllowOverridden, "allow-overridden", false, "Accept modules whose override takes them from outside the registry (applies to a license check)")
	licensesCmd.Flags().StringSliceVar(&licensesDeny, "deny", nil, "License identifiers to deny, comma-separated or repeated")
	Cmd.AddCommand(licensesCmd)
}

// ModuleLicense holds license information for a module.
type ModuleLicense struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	License string `json:"license"`
	// Error is set, and License empty, when the lookup failed.
	Error string `json:"error,omitempty"`
	// ErrorKind is "malformed" when the registry served source.json data bz
	// cannot read, and "fetch" when the lookup failed in transit.
	ErrorKind string `json:"error_kind,omitempty"`
	// Override is the override kind when the module's source is not the
	// registry bz queries (git, archive, local_path, or an override that names
	// a registry), so no license was read. License and Error are empty.
	Override string `json:"override,omitempty"`
}

// LicensesOutput holds the complete licenses output.
type LicensesOutput struct {
	Modules []ModuleLicense `json:"modules"`
	LicensesSummary
}

// LicensesSummary holds the counts of the document. Unchecked counts
// modules whose lookup failed and Overridden those whose source is not the
// registry; modules in either state are not in Summary.
type LicensesSummary struct {
	Summary    map[string]int `json:"summary"`
	Unchecked  int            `json:"unchecked"`
	Overridden int            `json:"overridden"`
	Check      *CheckResult   `json:"check,omitempty"`
}

// CheckResult is the outcome of --check.
type CheckResult struct {
	Passed bool `json:"passed"`
	Total  int  `json:"total"`
	// UnknownAccepted counts Unknown modules let through by --allow-unknown.
	UnknownAccepted int `json:"unknown_accepted"`
	// OverriddenAccepted counts overridden modules let through by
	// --allow-overridden.
	OverriddenAccepted int         `json:"overridden_accepted"`
	Violations         []Violation `json:"violations"`
}

// Violation is a module that fails the policy.
type Violation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	License string `json:"license,omitempty"`
	Reason  string `json:"reason"`
}

const unknownLicense = "Unknown"

func runLicenses(cmd *cobra.Command, args []string) error {
	checking, err := licenseCheckMode(cmd)
	if err != nil {
		return err
	}

	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}

	if len(f.Deps) == 0 && licensesFormat != cmdutil.FormatJSON {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "No dependencies found.")
		return err
	}

	licenses := []ModuleLicense{}
	if len(f.Deps) > 0 {
		reg, err := createNetworkAwareRegistry()
		if err != nil {
			return err
		}
		licenses = collectLicenses(cmdutil.CommandContext(cmd), reg, f)
	}

	out := cmd.OutOrStdout()
	summary := LicensesSummary{Summary: buildSummary(licenses), Unchecked: countUnchecked(licenses), Overridden: countOverridden(licenses)}
	if checking {
		summary.Check = checkLicenses(licenses)
	}

	if licensesFormat == cmdutil.FormatJSON {
		err = cmdutil.WriteJSON(out, LicensesOutput{Modules: licenses, LicensesSummary: summary})
	} else {
		err = printLicensesText(out, licenses, summary)
	}
	if err != nil {
		return err
	}

	switch {
	case summary.Check != nil && !summary.Check.Passed:
		return errors.New(violationMessage(summary.Check))
	case summary.Check == nil && summary.Unchecked > 0:
		where := "see the unchecked list above"
		if licensesFormat == cmdutil.FormatJSON {
			where = `each failed module has an "error" field`
		}
		return fmt.Errorf("could not check the license of %d of %d modules\nhelp: %s (%s)", summary.Unchecked, len(licenses), uncheckedHelp(licenses), where)
	}
	return nil
}

// uncheckedHelp separates modules the registry could not be reached for from
// ones whose source.json it served but bz cannot read.
func uncheckedHelp(licenses []ModuleLicense) string {
	var fetch, malformed int
	for _, lic := range licenses {
		switch {
		case lic.Error == "":
		case lic.ErrorKind == "malformed":
			malformed++
		default:
			fetch++
		}
	}
	var parts []string
	if fetch > 0 {
		parts = append(parts, "check --registry and your network connection, then retry")
	}
	if malformed > 0 {
		parts = append(parts, fmt.Sprintf("the registry's source.json is malformed for %d of them; report it to the registry owner", malformed))
	}
	return strings.Join(parts, "; ")
}

func printLicensesText(w io.Writer, licenses []ModuleLicense, r LicensesSummary) error {
	if r.Check != nil {
		if r.Check.Passed {
			fmt.Fprintln(w, passMessage(r.Check))
		}
		return nil
	}

	if err := printLicensesTable(w, licenses); err != nil {
		return err
	}
	if r.Overridden > 0 {
		fmt.Fprintln(w, "\noverridden: source not from the registry, so no license was read:")
		for _, m := range licenses {
			if m.Override != "" {
				fmt.Fprintf(w, "  %s (%s)\n", bzconfig.DisplayPath(m.Name), m.Override)
			}
		}
	}
	if r.Unchecked > 0 {
		fmt.Fprintln(w, "\nunchecked (license lookup failed):")
		for _, m := range licenses {
			if m.Error != "" {
				fmt.Fprintf(w, "  %s@%s: %s\n", bzconfig.DisplayPath(m.Name), bzconfig.DisplayPath(m.Version), bzconfig.DisplayPath(m.Error))
			}
		}
	}
	return nil
}

func passMessage(c *CheckResult) string {
	accepted := c.UnknownAccepted + c.OverriddenAccepted
	evaluated := c.Total - accepted
	switch {
	case accepted == 0:
		return cli.Success(fmt.Sprintf("\u2713 All %d module licenses satisfy the policy", c.Total))
	case evaluated == 0 && c.OverriddenAccepted == 0:
		return cli.Warning(fmt.Sprintf("No licenses were evaluated: all %d modules are Unknown (accepted by --allow-unknown)", c.Total))
	case evaluated == 0:
		return cli.Warning(fmt.Sprintf("No licenses were evaluated: %s", acceptedNote(c)))
	}
	return cli.Success(fmt.Sprintf("\u2713 %d of %d module licenses satisfy the policy; %s", evaluated, c.Total, acceptedNote(c)))
}

// acceptedNote says which modules the check let through unevaluated.
func acceptedNote(c *CheckResult) string {
	var parts []string
	if c.UnknownAccepted > 0 {
		parts = append(parts, fmt.Sprintf("%d Unknown accepted by --allow-unknown", c.UnknownAccepted))
	}
	if c.OverriddenAccepted > 0 {
		parts = append(parts, fmt.Sprintf("%d overridden accepted by --allow-overridden", c.OverriddenAccepted))
	}
	return strings.Join(parts, "; ")
}

func violationMessage(c *CheckResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "license policy violation: %d of %d modules failed the check\n", len(c.Violations), c.Total)
	var notEvaluated, overridden bool
	for _, v := range c.Violations {
		overridden = overridden || v.Reason == reasonOverridden
		detail := v.Reason
		if v.License != "" {
			detail = fmt.Sprintf("%q (%s)", v.License, v.Reason)
		}
		notEvaluated = notEvaluated || v.Reason == reasonNotEvaluated
		coord := bzconfig.DisplayPath(v.Name)
		if v.Version != "" {
			coord += "@" + bzconfig.DisplayPath(v.Version)
		}
		fmt.Fprintf(&sb, "  - %s: %s\n", coord, detail)
	}
	if overridden {
		sb.WriteString("help: licenses are read from registry source.json; an overridden module's source is elsewhere, so bz cannot check it; pass --allow-overridden to accept them unchecked\n")
	}
	if notEvaluated {
		sb.WriteString("help: --allow and --deny compare single license identifiers such as MIT; evaluate compound expressions by hand\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

func collectLicenses(ctx context.Context, reg registry.Registry, f *module.File) []ModuleLicense {
	licenses := make([]ModuleLicense, 0, len(f.Deps))

	for _, dep := range f.Deps {
		ml := ModuleLicense{Name: dep.Name.String(), Version: dep.VersionArg.Value}
		lookupVersion := ml.Version
		if ov, ok := f.VersionOverride(ml.Name); ok {
			var lookup bool
			if lookupVersion, lookup = ov.LookupVersion(ml.Version); !lookup {
				ml.Override = ov.Kind()
				licenses = append(licenses, ml)
				continue
			}
		}
		var err error
		if ml.License, err = getLicense(ctx, reg, ml.Name, lookupVersion); err != nil {
			ml.Error = err.Error()
			ml.ErrorKind = "fetch"
			if errors.As(err, new(malformedSourceError)) {
				ml.ErrorKind = "malformed"
			}
		}
		licenses = append(licenses, ml)
	}

	sort.Slice(licenses, func(i, j int) bool {
		return licenses[i].Name < licenses[j].Name
	})

	return licenses
}

// getLicense returns Unknown when source.json is readable but names no
// license (absent, empty, NOASSERTION or "unknown"), NONE as is, and an error
// when it could not be fetched or parsed or its license is not a string.
func getLicense(ctx context.Context, reg registry.Registry, moduleName, version string) (string, error) {
	sg, ok := reg.(registry.SourceGetter)
	if !ok {
		return unknownLicense, nil
	}
	sourceData, err := sg.GetSource(ctx, moduleName, version)
	if err != nil {
		return "", fmt.Errorf("fetch source.json: %w", err)
	}

	var source map[string]any
	if err := json.Unmarshal(sourceData, &source); err != nil {
		return "", malformedSourceError{fmt.Errorf("parse source.json: %w", err)}
	}
	raw, present := source["license"]
	if !present {
		return unknownLicense, nil
	}
	license, ok := raw.(string)
	if !ok {
		return "", malformedSourceError{errors.New("source.json: license is not a string")}
	}
	switch strings.ToUpper(license) {
	case "", "NOASSERTION", "UNKNOWN":
		return unknownLicense, nil
	}
	return license, nil
}

// malformedSourceError marks source.json content bz cannot use.
type malformedSourceError struct{ error }

func printLicensesTable(w io.Writer, licenses []ModuleLicense) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)

	fmt.Fprintln(tw, "Module\tVersion\tLicense")
	fmt.Fprintln(tw, "------\t-------\t-------")

	for _, lic := range licenses {
		shown := bzconfig.DisplayPath(lic.License)
		switch {
		case lic.Error != "":
			shown = "unchecked"
		case lic.Override != "":
			shown = "overridden (" + lic.Override + ")"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", bzconfig.DisplayPath(lic.Name), bzconfig.DisplayPath(lic.Version), shown)
	}

	if summary := formatSummary(buildSummary(licenses)); summary != "" {
		fmt.Fprintf(tw, "\nSummary: %s\n", summary)
	}

	return tw.Flush()
}

type licenseCount struct {
	name  string
	count int
}

func sortedCounts(summary map[string]int) []licenseCount {
	counts := make([]licenseCount, 0, len(summary))
	for name, count := range summary {
		counts = append(counts, licenseCount{name: name, count: count})
	}
	sort.Slice(counts, func(i, j int) bool {
		if counts[i].count != counts[j].count {
			return counts[i].count > counts[j].count
		}
		return counts[i].name < counts[j].name
	})
	return counts
}

// buildSummary counts licenses; modules whose lookup failed are not counted
// under any license.
func buildSummary(licenses []ModuleLicense) map[string]int {
	summary := make(map[string]int)
	for _, lic := range licenses {
		if lic.Error == "" && lic.Override == "" {
			summary[lic.License]++
		}
	}
	return summary
}

func countOverridden(licenses []ModuleLicense) int {
	var n int
	for _, lic := range licenses {
		if lic.Override != "" {
			n++
		}
	}
	return n
}

func countUnchecked(licenses []ModuleLicense) int {
	var n int
	for _, lic := range licenses {
		if lic.Error != "" {
			n++
		}
	}
	return n
}

func formatSummary(summary map[string]int) string {
	counts := sortedCounts(summary)
	parts := make([]string, 0, len(counts))
	for _, lc := range counts {
		parts = append(parts, fmt.Sprintf("%d %s", lc.count, bzconfig.DisplayPath(lc.name)))
	}
	return strings.Join(parts, ", ")
}

const reasonOverridden = "overridden: source not from the registry"

const reasonNotEvaluated = "not a single license identifier"

// spdxID matches one SPDX license idstring (letters, digits, "." and "-"):
// no "+", operators, "/", "," or whitespace.
var spdxID = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)

func isSingleSPDXID(s string) bool {
	switch strings.ToUpper(s) {
	case "AND", "OR", "WITH":
		return false
	}
	return spdxID.MatchString(s)
}

func policySet(list []string) map[string]bool {
	set := make(map[string]bool)
	for _, item := range list {
		if item = strings.TrimSpace(item); item != "" {
			set[strings.ToLower(item)] = true
		}
	}
	return set
}

// licenseCheckMode reports whether this run checks licenses. Every policy flag
// turns the check on, so none is silently ignored; a flag that cannot take
// effect is an error, including a policy flag given with no license.
func licenseCheckMode(cmd *cobra.Command) (bool, error) {
	for _, p := range []struct {
		name, example string
		items         []string
	}{{"allow", "MIT,Apache-2.0", licensesAllow}, {"deny", "GPL-3.0-only", licensesDeny}} {
		if cmd.Flags().Changed(p.name) && len(policySet(p.items)) == 0 {
			return false, fmt.Errorf("invalid --%[1]s \"\": want at least one license identifier\nhelp: for example --%[1]s=%[2]s", p.name, p.example)
		}
		for _, item := range p.items {
			if notALicense(item) {
				return false, fmt.Errorf("--%s cannot list %q: it is not a license\nhelp: use --allow-unknown to accept modules whose license is unknown", p.name, strings.TrimSpace(item))
			}
		}
	}

	hasPolicy := len(policySet(licensesAllow))+len(policySet(licensesDeny)) > 0
	switch {
	case hasPolicy:
		return true, nil
	case licensesCheck:
		return false, errors.New("--check needs a policy: pass --allow or --deny\nhelp: for example --allow=MIT,Apache-2.0")
	case licensesAllowUnknown:
		return false, errors.New("--allow-unknown applies to a license check: add --allow or --deny")
	case licensesAllowOverridden:
		return false, errors.New("--allow-overridden applies to a license check: add --allow or --deny")
	}
	return false, nil
}

// notALicense reports whether item is one of the values bz uses for a module
// without usable license data, which no policy can allow or deny by name.
func notALicense(item string) bool {
	switch strings.ToLower(strings.TrimSpace(item)) {
	case "unknown", "none", "noassertion":
		return true
	}
	return false
}

func checkLicenses(licenses []ModuleLicense) *CheckResult {
	allow, deny := policySet(licensesAllow), policySet(licensesDeny)
	res := &CheckResult{Total: len(licenses), Violations: []Violation{}}

	for _, lic := range licenses {
		v := Violation{Name: lic.Name, Version: lic.Version, License: lic.License}
		switch {
		case lic.Override != "" && licensesAllowOverridden:
			res.OverriddenAccepted++
			continue
		case lic.Override != "":
			v.Reason = reasonOverridden
		case lic.Error != "" && lic.ErrorKind == "malformed":
			v.Reason = "license data is malformed: " + bzconfig.DisplayPath(lic.Error)
		case lic.Error != "":
			v.Reason = "license lookup failed: " + bzconfig.DisplayPath(lic.Error)
		case strings.EqualFold(lic.License, "NONE"):
			v.Reason = "the module declares it has no license"
		case lic.License == unknownLicense:
			if licensesAllowUnknown {
				res.UnknownAccepted++
				continue
			}
			v.Reason = "license unknown; pass --allow-unknown to accept"
		case !isSingleSPDXID(lic.License):
			v.Reason = reasonNotEvaluated
		case deny[strings.ToLower(lic.License)]:
			v.Reason = "denied by --deny"
		case len(allow) > 0 && !allow[strings.ToLower(lic.License)]:
			v.Reason = "not allowed by --allow"
		default:
			continue
		}
		res.Violations = append(res.Violations, v)
	}

	res.Passed = len(res.Violations) == 0
	return res
}
