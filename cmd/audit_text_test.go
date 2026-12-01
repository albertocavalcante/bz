package cmd

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/albertocavalcante/bz/internal/cli"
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
	assert.Equal(t, "Module    Version  ID                   Severity  Summary\n"+
		"------    -------  --                   --------  -------\n"+
		`rules_go  0.9.0    GHSA-aaaa-bbbb-cccc  UNKNOWN   Title with \x1b]8;;https://evil.example\x07a link\x1b]8;;\x07…`+"\n"+
		"\n"+
		"Queried 1 of 1 direct dependency as a Go package named after the module.\n", stdout)
}

func TestAudit_FixSuggestionIsEscaped(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.9.0")
`)
	auditRegistry(t, "rules_go", `{"versions":["0.9.0","1.0"]}`)
	osvServer(t, http.StatusOK, `{"vulns":[{"id":"GHSA-x\u001b[2J","summary":"s","affected":[{"package":{"name":"rules_go","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"1.0"}]}]}]}]}`)

	stdout, _, code := runCLI(t, "audit", "--ecosystem=Go", "--fix")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Module    Version  ID             Severity  Summary  Fixed In\n"+
		"------    -------  --             --------  -------  --------\n"+
		`rules_go  0.9.0    GHSA-x\x1b[2J  UNKNOWN   s        -`+"\n"+
		"\n"+
		"Suggested fixes:\n"+
		`  rules_go 0.9.0: cannot tell which versions are affected: OSV record GHSA-x\x1b[2J does not cover 0.9.0 in Bazel version order`+"\n"+
		"\n"+
		"Queried 1 of 1 direct dependency as a Go package named after the module.\n", stdout)
}

// MODULE.bazel loading rejects such names and versions today; the coverage
// list escapes them anyway.
func TestPrintAuditCoverage_EscapesUncheckedModules(t *testing.T) {
	var buf bytes.Buffer

	printAuditCoverage(&buf, nil, []UncheckedModule{{Module: "a\x1b[2Jb", Version: "1.0\a"}}, AuditSummary{Total: 1, Unchecked: 1}, osv.SeverityUnknown)

	assert.Equal(t, "Checked 0 of 1 direct dependency.\n"+
		"Not checked (1): "+reasonNoMapping+"\n"+
		`  - a\x1b[2Jb@1.0\x07`+"\n"+
		"help: vulnerability matching for Bazel modules is not available yet; --allow-unchecked accepts that and audits nothing\n"+
		cli.Warning("No direct dependency could be checked; no vulnerability data was obtained.")+"\n", buf.String())
}
