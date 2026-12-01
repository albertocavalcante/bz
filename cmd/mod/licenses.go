package mod

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

var (
	licensesJSON         bool
	licensesCheck        bool
	licensesSummary      bool
	licensesAllow        string
	licensesDeny         string
	licensesAllowUnknown bool
)

var licensesCmd = &cobra.Command{
	Use:   "licenses",
	Short: "Show license information for dependencies",
	Long: `Display license information for all dependencies in MODULE.bazel.

Fetches the license field of each registry source.json. A module whose
source.json has no license is "Unknown"; a module whose source.json could not
be fetched or parsed is "unchecked". The Bazel Central Registry does not
publish license data, so expect Unknown there.

Use --check with --allow or --deny to verify license compliance. The check
fails when any module is unchecked, and when any license is Unknown unless
--allow-unknown is given. SPDX expressions are understood: --allow is met when
some choice of OR alternatives is allowed (every AND term must be), and --deny
matches any identifier that appears in the expression.

--json composes with --check and --summary: the same facts are emitted as one
JSON document, and a failed check still exits non-zero.

Examples:
  bz mod licenses                         # List all licenses
  bz mod licenses --json                  # Output as JSON
  bz mod licenses --summary               # Show license summary only
  bz mod licenses --check --deny=GPL-3.0  # Check for denied licenses
  bz mod licenses --check --allow=MIT,Apache-2.0`,
	RunE: runLicenses,
}

func configureLicensesCmd() {
	licensesCmd.Flags().BoolVar(&licensesJSON, "json", false, "Output as JSON")
	licensesCmd.Flags().BoolVar(&licensesCheck, "check", false, "Check licenses against policy")
	licensesCmd.Flags().BoolVar(&licensesSummary, "summary", false, "Show license summary only")
	licensesCmd.Flags().StringVar(&licensesAllow, "allow", "", "Comma-separated list of allowed licenses")
	licensesCmd.Flags().BoolVar(&licensesAllowUnknown, "allow-unknown", false, "With --check, accept modules whose license is Unknown")
	licensesCmd.Flags().StringVar(&licensesDeny, "deny", "", "Comma-separated list of denied licenses")
	Cmd.AddCommand(licensesCmd)
}

// ModuleLicense holds license information for a module.
type ModuleLicense struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	License string `json:"license"`
	// Error is set, and License empty, when the lookup failed.
	Error string `json:"error,omitempty"`
}

// LicensesOutput holds the complete licenses output.
type LicensesOutput struct {
	Modules []ModuleLicense `json:"modules"`
	LicensesSummary
}

// LicensesSummary is the whole document under --summary. Unchecked counts
// modules whose lookup failed.
type LicensesSummary struct {
	Summary   map[string]int `json:"summary,omitempty"`
	Unchecked int            `json:"unchecked,omitempty"`
	Check     *CheckResult   `json:"check,omitempty"`
}

// CheckResult is the outcome of --check.
type CheckResult struct {
	Passed          bool        `json:"passed"`
	Total           int         `json:"total"`
	UnknownAccepted int         `json:"unknown_accepted,omitempty"`
	Violations      []Violation `json:"violations,omitempty"`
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
	if err := cli.CheckCommandAllowed("licenses"); err != nil {
		return err
	}

	if licensesCheck && licensesAllow == "" && licensesDeny == "" {
		return fmt.Errorf("--check requires --allow or --deny flag")
	}

	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}

	if len(f.Deps) == 0 {
		if licensesJSON {
			return cmdutil.WriteJSON(cmd.OutOrStdout(), LicensesOutput{Modules: []ModuleLicense{}})
		}
		_, err := fmt.Fprintln(cmd.OutOrStdout(), "No dependencies found.")
		return err
	}

	ctx := cmdutil.CommandContext(cmd)

	reg, err := createNetworkAwareRegistry()
	if err != nil {
		return err
	}

	licenses := collectLicenses(ctx, reg, f)
	out := cmd.OutOrStdout()

	summary := LicensesSummary{Summary: buildSummary(licenses), Unchecked: countUnchecked(licenses)}
	if licensesCheck {
		summary.Check = checkLicenses(licenses)
	}

	switch {
	case licensesJSON && licensesSummary:
		err = cmdutil.WriteJSON(out, summary)
	case licensesJSON:
		err = cmdutil.WriteJSON(out, LicensesOutput{Modules: licenses, LicensesSummary: summary})
	default:
		err = printLicensesText(out, licenses, summary)
	}
	if err != nil {
		return err
	}

	var failure error
	switch {
	case summary.Check != nil && !summary.Check.Passed:
		failure = errors.New(violationMessage(summary.Check))
	case summary.Check == nil && summary.Unchecked > 0:
		failure = fmt.Errorf("could not check the license of %d of %d modules", summary.Unchecked, len(licenses))
	}
	if failure != nil && licensesJSON {
		fmt.Fprintln(cmd.ErrOrStderr(), "Error: "+failure.Error())
		return cmdutil.AlreadyReported(failure)
	}
	return failure
}

func printLicensesText(w io.Writer, licenses []ModuleLicense, r LicensesSummary) error {
	if r.Check != nil {
		if r.Check.Passed {
			fmt.Fprintln(w, cli.Success(passMessage(r.Check)))
		}
		return nil
	}

	var err error
	if licensesSummary {
		err = printLicensesSummary(w, r.Summary)
	} else {
		err = printLicensesTable(w, licenses)
	}
	if err != nil {
		return err
	}
	if r.Unchecked > 0 {
		fmt.Fprintf(w, "\n%d of %d modules unchecked: the license lookup failed.\n", r.Unchecked, len(licenses))
		for _, m := range licenses {
			if m.Error != "" {
				fmt.Fprintf(w, "  %s@%s: %s\n", safe(m.Name), safe(m.Version), safe(m.Error))
			}
		}
	}
	return nil
}

func passMessage(c *CheckResult) string {
	msg := fmt.Sprintf("\u2713 All %d module licenses satisfy the policy", c.Total)
	if n := c.UnknownAccepted; n > 0 {
		msg = fmt.Sprintf("\u2713 %d of %d module licenses satisfy the policy; %d Unknown accepted by --allow-unknown", c.Total-n, c.Total, n)
	}
	return msg
}

func violationMessage(c *CheckResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "license policy violation: %d of %d modules failed the check\n", len(c.Violations), c.Total)
	for _, v := range c.Violations {
		detail := v.Reason
		if v.License != "" {
			detail = safe(v.License) + " (" + v.Reason + ")"
		}
		fmt.Fprintf(&sb, "  - %s@%s: %s\n", safe(v.Name), safe(v.Version), detail)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func collectLicenses(ctx context.Context, reg registry.Registry, f *module.File) []ModuleLicense {
	licenses := make([]ModuleLicense, 0, len(f.Deps))

	for _, dep := range f.Deps {
		ml := ModuleLicense{Name: dep.Name.String(), Version: dep.Version.String()}
		var err error
		if ml.License, err = getLicense(ctx, reg, ml.Name, ml.Version); err != nil {
			ml.Error = err.Error()
		}
		licenses = append(licenses, ml)
	}

	sort.Slice(licenses, func(i, j int) bool {
		return licenses[i].Name < licenses[j].Name
	})

	return licenses
}

// getLicense returns Unknown when source.json is readable but names no
// license, and an error when it could not be fetched or parsed.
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
		return "", fmt.Errorf("parse source.json: %w", err)
	}
	if license, ok := source["license"].(string); ok && license != "" {
		return license, nil
	}
	return unknownLicense, nil
}

func printLicensesTable(w io.Writer, licenses []ModuleLicense) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)

	fmt.Fprintln(tw, "Module\tVersion\tLicense")
	fmt.Fprintln(tw, "------\t-------\t-------")

	for _, lic := range licenses {
		shown := safe(lic.License)
		if lic.Error != "" {
			shown = "unchecked"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", safe(lic.Name), safe(lic.Version), shown)
	}

	fmt.Fprintln(tw)
	fmt.Fprintf(tw, "Summary: %s\n", formatSummary(buildSummary(licenses)))

	return tw.Flush()
}

func printLicensesSummary(w io.Writer, summary map[string]int) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)

	fmt.Fprintln(tw, "License\tCount")
	fmt.Fprintln(tw, "-------\t-----")
	for _, lc := range sortedCounts(summary) {
		fmt.Fprintf(tw, "%s\t%d\n", safe(lc.name), lc.count)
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
		if lic.Error == "" {
			summary[lic.License]++
		}
	}
	return summary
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
		parts = append(parts, fmt.Sprintf("%d %s", lc.count, safe(lc.name)))
	}
	return strings.Join(parts, ", ")
}

// safe quotes registry-supplied text that contains control characters so it
// cannot reach the terminal raw.
func safe(s string) string {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return strconv.Quote(s)
	}
	return s
}

func splitList(s string) map[string]bool {
	set := make(map[string]bool)
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			set[strings.ToLower(item)] = true
		}
	}
	return set
}

// matchID matches a license identifier against a policy list. For
// "GPL-2.0 WITH Classpath-exception-2.0" the full text is tried first, then
// the license without its exception.
func matchID(list map[string]bool) func(string) bool {
	return func(id string) bool {
		id = strings.ToLower(id)
		if list[id] {
			return true
		}
		base, _, found := strings.Cut(id, " with ")
		return found && list[base]
	}
}

func checkLicenses(licenses []ModuleLicense) *CheckResult {
	allow, deny := splitList(licensesAllow), splitList(licensesDeny)
	res := &CheckResult{Total: len(licenses)}

	for _, lic := range licenses {
		v := Violation{Name: lic.Name, Version: lic.Version, License: lic.License}
		switch {
		case lic.Error != "":
			v.Reason = "license lookup failed: " + safe(lic.Error)
			res.Violations = append(res.Violations, v)
			continue
		case lic.License == unknownLicense:
			if !licensesAllowUnknown {
				v.Reason = "license unknown; pass --allow-unknown to accept"
				res.Violations = append(res.Violations, v)
			} else {
				res.UnknownAccepted++
			}
			continue
		}

		expr, err := parseLicenseExpr(lic.License)
		switch {
		case err != nil:
			v.Reason = "not a valid SPDX expression: " + err.Error()
		case len(deny) > 0 && expr.mentions(matchID(deny)):
			v.Reason = "denied by --deny"
		case len(allow) > 0 && !expr.satisfied(matchID(allow)):
			v.Reason = "not allowed by --allow"
		default:
			continue
		}
		res.Violations = append(res.Violations, v)
	}

	res.Passed = len(res.Violations) == 0
	return res
}
