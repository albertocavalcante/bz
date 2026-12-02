package cmd

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/albertocavalcante/bz/internal/osv"
)

func TestAudit_FailedQueryReasonIsEscaped(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.9.0")
`)
	osvServer(t, http.StatusBadGateway, "upstream \x1b[2J down")

	stdout, _, code := runCLI(t, "audit", "--ecosystem=Go")

	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, `  - rules_go@0.9.0: query failed: OSV API returned status 502: upstream \x1b[2J down`+"\n")
	assert.NotContains(t, stdout, "\x1b")
}

func TestAudit_SummaryIsEscaped(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.9.0")
`)
	osvServer(t, http.StatusOK, `{"vulns":[{"id":"GHSA-aaaa-bbbb-cccc","summary":"Title with \u001b]8;;https://evil.example\u0007a link\u001b]8;;\u0007 and more words"}]}`)

	stdout, _, code := runCLI(t, "audit", "--ecosystem=Go")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Module    Version  ID                   Severity  Summary                                                         Fixed In\n"+
		"------    -------  --                   --------  -------                                                         --------\n"+
		`rules_go  0.9.0    GHSA-aaaa-bbbb-cccc  UNKNOWN   Title with \x1b]8;;https://evil.example\x07a link\x1b]8;;\x07…  -`+"\n"+
		"\n"+
		"Queried 1 of 1 direct dependency as a Go package named after the module.\n", stdout)
}

func TestAudit_FixSuggestionIsEscaped(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.9.0")
`)
	auditRegistry(t, "rules_go", `{"versions":["0.9.0","1.0"]}`)
	osvServer(t, http.StatusOK, `{"vulns":[{"id":"GHSA-x\u001b[2J","summary":"s","affected":[{"package":{"name":"rules_go","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"1.0"}]}]}]}]}`)

	stdout, _, code := runCLI(t, "audit", "--ecosystem=Go", "--suggest-fixes")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Module    Version  ID             Severity  Summary  Fixed In\n"+
		"------    -------  --             --------  -------  --------\n"+
		`rules_go  0.9.0    GHSA-x\x1b[2J  UNKNOWN   s        -`+"\n"+
		"\n"+
		"Suggested fixes:\n"+
		`  rules_go 0.9.0: cannot compare versions: OSV record GHSA-x\x1b[2J does not cover 0.9.0 in Bazel version order`+"\n"+
		"\n"+
		"Queried 1 of 1 direct dependency as a Go package named after the module.\n", stdout)
}

// MODULE.bazel loading rejects such names and versions today; the coverage
// list escapes them anyway.
func TestPrintAuditCoverage_EscapesModules(t *testing.T) {
	var buf bytes.Buffer
	modules := []ModuleCoverage{
		{Module: "m", Version: "1.0", Status: statusChecked, Query: &Upstream{Ecosystem: osvGIT, Name: "https://github.com/a/b", Version: "v1\x1b[2J"}},
		{Module: "a\x1b[2Jb", Version: "1.0\a", Status: statusUnmatchable, Reason: "no\x07pe"},
	}

	printAuditCoverage(&buf, nil, modules, AuditSummary{Total: 2, Checked: 1, Unmatchable: 1}, osv.SeverityUnknown)

	assert.Equal(t, "Queried 1 of 2 direct dependencies at their upstream GitHub tags:\n"+
		`  - m@1.0: https://github.com/a/b at v1\x1b[2J`+"\n"+
		"Unmatchable (1):\n"+
		`  - a\x1b[2Jb@1.0\x07: no\x07pe`+"\n"+
		"No OSV records found for the 1 direct dependency that could be queried, at its upstream tag; this does not show the modules are free of vulnerabilities.\n", buf.String())
}
