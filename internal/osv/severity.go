package osv

import (
	"encoding/json"
	"slices"
	"strings"

	gocvss30 "github.com/pandatix/go-cvss/30"
	gocvss31 "github.com/pandatix/go-cvss/31"
	gocvss40 "github.com/pandatix/go-cvss/40"
)

// OSV severity types that bz rates (https://ossf.github.io/osv-schema/#severitytype-field).
// CVSS_V2 vectors and Ubuntu priorities are not used.
const (
	cvssV3 = "CVSS_V3"
	cvssV4 = "CVSS_V4"
)

// recordSeverity rates a record found for pkg. CVSS v4 vectors take precedence
// over v3 ones, as in GitHub's own ratings (GHSA-fr28-569j-53c4 is MODERATE: v4
// 6.9, v3.1 7.5); several vectors of one version give the highest rating. A
// vector that does not parse makes the whole record UNKNOWN, so it is never
// rated lower than its data supports.
func recordSeverity(v *osvVuln, pkg Package) Severity {
	entries := slices.Clone(v.Severity)
	for _, a := range v.Affected {
		// The schema forbids top-level and package-level severities in one
		// record (https://ossf.github.io/osv-schema/#affectedseverity-field);
		// if a record has both, they are merged and the highest rating wins.
		if a.Package.Name == pkg.Name && a.Package.Ecosystem == pkg.Ecosystem {
			entries = append(entries, a.Severity...)
		}
	}

	best := map[string]Severity{}
	for _, e := range entries {
		if e.Type != cvssV3 && e.Type != cvssV4 {
			continue
		}
		sev := cvssSeverity(e.Type, e.Score)
		if sev == SeverityUnknown {
			return SeverityUnknown
		}
		if cur, ok := best[e.Type]; !ok || sev.Order() > cur.Order() {
			best[e.Type] = sev
		}
	}
	for _, typ := range []string{cvssV4, cvssV3} {
		if sev, ok := best[typ]; ok {
			return sev
		}
	}
	return gitHubSeverity(v.ID, v.DatabaseSpecific)
}

// cvssSeverity rates one OSV severity entry, whose score is a CVSS vector string.
// A v3 vector is rated by its base score
// (https://www.first.org/cvss/v3.1/specification-document#7-1-Base-Metrics-Equations).
// A v4 score always includes the threat and environmental metrics the vector
// carries (https://www.first.org/cvss/v4.0/specification-document#Nomenclature),
// as GitHub's ratings do: E:U lowers it.
func cvssSeverity(typ, vector string) Severity {
	switch {
	case typ == cvssV3 && strings.HasPrefix(vector, "CVSS:3.0/"):
		if c, err := gocvss30.ParseVector(vector); err == nil {
			return scoreToSeverity(c.BaseScore())
		}
	case typ == cvssV3 && strings.HasPrefix(vector, "CVSS:3.1/"):
		if c, err := gocvss31.ParseVector(vector); err == nil {
			return scoreToSeverity(c.BaseScore())
		}
	case typ == cvssV4:
		if c, err := gocvss40.ParseVector(vector); err == nil {
			return scoreToSeverity(c.Score())
		}
	}
	return SeverityUnknown
}

// scoreToSeverity maps a CVSS score to its qualitative rating. CVSS v3.1
// (section 5, Table 14) and v4.0 (Table 22) define the same scale
// (https://www.first.org/cvss/v4.0/specification-document#Qualitative-Severity-Rating-Scale).
func scoreToSeverity(score float64) Severity {
	switch {
	case score >= 9.0:
		return SeverityCritical
	case score >= 7.0:
		return SeverityHigh
	case score >= 4.0:
		return SeverityMedium
	case score > 0:
		return SeverityLow
	case score == 0:
		return SeverityNone
	default:
		return SeverityUnknown
	}
}

// gitHubSeverity is GitHub's own rating of a GitHub advisory, kept in
// database_specific.severity (https://github.com/github/advisory-database#database_specific-values).
// The meaning of database_specific is up to each database
// (https://ossf.github.io/osv-schema/#database_specific-field) and GitHub may
// change its format, so only GHSA records and GitHub's four levels are used.
func gitHubSeverity(id string, databaseSpecific json.RawMessage) Severity {
	if !strings.HasPrefix(id, "GHSA-") {
		return SeverityUnknown
	}
	var ds struct {
		Severity string `json:"severity"`
	}
	if json.Unmarshal(databaseSpecific, &ds) != nil {
		return SeverityUnknown
	}
	switch ds.Severity {
	case "LOW":
		return SeverityLow
	case "MODERATE":
		return SeverityMedium
	case "HIGH":
		return SeverityHigh
	case "CRITICAL":
		return SeverityCritical
	default:
		return SeverityUnknown
	}
}
