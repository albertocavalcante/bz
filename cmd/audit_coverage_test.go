package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/osv"
	"github.com/albertocavalcante/bz/internal/testutil"
)

const (
	sevenModules = `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "gazelle", version = "0.38.0")
bazel_dep(name = "rules_python", version = "0.34.0")
bazel_dep(name = "abseil-cpp", version = "20240116.2")
bazel_dep(name = "protobuf", version = "27.1")
bazel_dep(name = "rules_cc", version = "0.0.9")
bazel_dep(name = "zlib", version = "1.3.1")
`
	unmappedModules = `module(name = "app", version = "1.0.0")

bazel_dep(name = "abseil-cpp", version = "20240116.2")
bazel_dep(name = "protobuf", version = "27.1")
bazel_dep(name = "rules_cc", version = "0.0.9")
bazel_dep(name = "zlib", version = "1.3.1")
`
	mappedModules = `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "gazelle", version = "0.38.0")
`
)

// osvServer starts a fake OSV endpoint answering with status and body, and
// points the audit command at it. It returns a counter of requests served.
func osvServer(t *testing.T, status int, body string) *atomic.Int32 {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)

	old := osvClient
	osvClient = osv.NewClient(osv.WithAPIURL(srv.URL))
	t.Cleanup(func() { osvClient = old })
	return &hits
}

func auditProject(t *testing.T, content string) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte(content), 0o644))
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	for _, k := range []string{"BZ_OFFLINE", "BZ_PREFER_OFFLINE", "BZ_REGISTRY", "BZ_DISABLE_COMMANDS"} {
		t.Setenv(k, "")
	}
}

func TestAudit_AllowUncheckedStillFailsOnVulnerabilities(t *testing.T) {
	auditProject(t, sevenModules)
	osvServer(t, http.StatusOK, `{"vulns":[{"id":"GHSA-x","summary":"bad"}]}`)

	stdout, stderr, code := runCLI(t, "audit", "--ecosystem=Go", "--allow-unmatchable")

	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, "GHSA-x")
	assert.Equal(t, 1, countErrorLines(stderr), stderr)
	assert.Contains(t, stderr, "vulnerabilities found")
}

func TestAudit_AllQueriesFail(t *testing.T) {
	auditProject(t, mappedModules)
	osvServer(t, http.StatusInternalServerError, "boom")

	for _, allow := range []bool{false, true} {
		args := []string{"audit", "--ecosystem=Go"}
		if allow {
			args = append(args, "--allow-unmatchable")
		}
		stdout, stderr, code := runCLI(t, args...)

		assert.Equal(t, 1, code, "allow-unchecked=%v", allow)
		assert.Equal(t, "Queried 0 of 2 direct dependencies as Go packages named after the module.\n"+
			"Failed (2):\n"+
			"  - rules_go@0.50.1: query failed: OSV API returned status 500: boom\n"+
			"  - gazelle@0.38.0: query failed: OSV API returned status 500: boom\n"+
			"No direct dependency could be queried; no OSV data was obtained.\n", stdout)
		assert.Equal(t, "Error: lookups failed for 2 of 2 direct dependencies\n", stderr)
	}
}

func TestAudit_AllQueriesFailJSON(t *testing.T) {
	auditProject(t, mappedModules)
	osvServer(t, http.StatusInternalServerError, "boom")

	stdout, stderr, code := runCLI(t, "audit", "--format=json", "--ecosystem=Go")

	assert.Equal(t, 1, code)
	assert.Equal(t, 1, countErrorLines(stderr), stderr)

	var got AuditResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &got), stdout)
	assert.Equal(t, AuditSummary{Scope: "direct", Ecosystem: "Go", Total: 2, Checked: 0, Unmatchable: 0, Failed: 2}, got.Summary)
	require.Len(t, got.Modules, 2)
	assert.Equal(t, ModuleCoverage{Module: "rules_go", Version: "0.50.1", Status: "failed",
		Query: &Upstream{Ecosystem: "Go", Name: "rules_go", Version: "0.50.1"}, Reason: "query failed: OSV API returned status 500: boom"}, got.Modules[0])
	assert.Equal(t, 2, got.Total)
	assert.NotNil(t, got.Vulnerabilities)
}

// firstQueryOnlyOSV answers the first query with no records and fails the rest.
func firstQueryOnlyOSV(t *testing.T) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			fmt.Fprint(w, `{}`)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)
	old := osvClient
	osvClient = osv.NewClient(osv.WithAPIURL(srv.URL))
	t.Cleanup(func() { osvClient = old })
}

func TestAudit_PartialFailure(t *testing.T) {
	auditProject(t, mappedModules)
	firstQueryOnlyOSV(t)

	stdout, stderr, code := runCLI(t, "audit", "--ecosystem=Go", "--allow-unmatchable")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Queried 1 of 2 direct dependencies as Go packages named after the module.\n"+
		"Failed (1):\n"+
		"  - gazelle@0.38.0: query failed: OSV API returned status 502: \n"+
		"No OSV records found for the 1 direct dependency that could be queried, under its name in Go; this does not show the modules are free of vulnerabilities.\n", stdout)
	assert.Equal(t, "Error: lookups failed for 1 of 2 direct dependencies\n", stderr)
}

func TestAudit_PartialFailureJSON(t *testing.T) {
	auditProject(t, mappedModules)
	firstQueryOnlyOSV(t)

	stdout, stderr, code := runCLI(t, "audit", "--format=json", "--ecosystem=Go")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: lookups failed for 1 of 2 direct dependencies\n", stderr)
	assert.Equal(t, `{
  "total": 2,
  "vulnerable": 0,
  "vulnerabilities": [],
  "summary": {
    "scope": "direct",
    "ecosystem": "Go",
    "total": 2,
    "checked": 1,
    "unmatchable": 0,
    "failed": 1,
    "hidden": 0
  },
  "modules": [
    {
      "module": "rules_go",
      "version": "0.50.1",
      "status": "checked",
      "query": {
        "ecosystem": "Go",
        "name": "rules_go",
        "version": "0.50.1"
      }
    },
    {
      "module": "gazelle",
      "version": "0.38.0",
      "status": "failed",
      "query": {
        "ecosystem": "Go",
        "name": "gazelle",
        "version": "0.38.0"
      },
      "reason": "query failed: OSV API returned status 502: "
    }
  ]
}
`, stdout)
}

func TestAudit_UnreachableRegistryDoesNotReportClean(t *testing.T) {
	auditProject(t, unmappedModules)
	osvServer(t, http.StatusOK, `{}`)

	stdout, stderr, code := runCLI(t, "audit", "--registry", "http://127.0.0.1:1")

	assert.Equal(t, 1, code)
	assert.NotContains(t, stdout, "No vulnerabilities found")
	assert.Equal(t, 1, countErrorLines(stderr), stderr)
}

func TestAudit_FileRegistryProject(t *testing.T) {
	reg := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	auditProject(t, mappedModules)
	osvServer(t, http.StatusOK, `{}`)

	stdout, stderr, code := runCLI(t, "audit", "--ecosystem=Go", "--registry", "file://"+reg)

	assert.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "Queried 2 of 2 direct dependencies as Go packages named after the module.")
}

func TestAudit_InvalidSeverity(t *testing.T) {
	auditProject(t, mappedModules)
	hits := osvServer(t, http.StatusOK, `{}`)

	stdout, stderr, code := runCLI(t, "audit", "--ecosystem=Go", "--min-severity=bogus")

	assert.Equal(t, 1, code)
	assert.Zero(t, hits.Load())
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: invalid --min-severity \"bogus\": want critical, high, medium or low\n"+
		"Run 'bz audit --help' for usage.\n", stderr)
}

func TestAudit_UnknownSeveritySurvivesThreshold(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)
	// No severity data: the finding's severity cannot be determined.
	osvServer(t, http.StatusOK, `{"vulns":[{"id":"GHSA-unrated","summary":"unrated"}]}`)

	stdout, _, code := runCLI(t, "audit", "--ecosystem=Go", "--min-severity=high")

	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, "GHSA-unrated")
	assert.Contains(t, stdout, "UNKNOWN")
}

func TestAudit_HiddenCountInJSON(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)
	// A LOW finding (CVSS 3.1 3.1) is below the HIGH threshold.
	osvServer(t, http.StatusOK, `{"vulns":[{"id":"A","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:H/PR:N/UI:R/S:U/C:L/I:N/A:N"}]}]}`)

	stdout, _, code := runCLI(t, "audit", "--ecosystem=Go", "--min-severity=high", "--format=json")

	assert.Equal(t, 0, code)
	var got AuditResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.Empty(t, got.Vulnerabilities)
	assert.Equal(t, AuditSummary{Scope: "direct", Ecosystem: "Go", Total: 1, Checked: 1, Hidden: 1}, got.Summary)
}

func TestSeverityFiltered(t *testing.T) {
	assert.False(t, severityFiltered(osv.SeverityUnknown, osv.SeverityCritical))
	assert.False(t, severityFiltered(osv.SeverityLow, osv.SeverityUnknown))
	assert.True(t, severityFiltered(osv.SeverityLow, osv.SeverityHigh))
	assert.False(t, severityFiltered(osv.SeverityHigh, osv.SeverityHigh))
	assert.True(t, severityFiltered(osv.SeverityNone, osv.SeverityLow))
}

func TestAudit_Grammar(t *testing.T) {
	const one = `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	auditProject(t, one)
	osvServer(t, http.StatusOK, `{"vulns":[{"id":"GHSA-one","summary":"one"}]}`)

	stdout, stderr, code := runCLI(t, "audit", "--ecosystem=Go")

	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, "Queried 1 of 1 direct dependency as a Go package named after the module.")
	assert.Equal(t, "Error: 1 vulnerability found\n", stderr)

	osvServer(t, http.StatusOK, `{}`)
	auditRegistry(t, "rules_go", `{"versions":["0.50.1"]}`)
	stdout, stderr, code = runCLI(t, "audit")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Queried 0 of 1 direct dependency at its upstream GitHub tag.\n"+
		"Unmatchable (1):\n"+
		"  - rules_go@0.50.1: the registry has no source.json for this version\n"+
		"No direct dependency could be queried; no OSV data was obtained.\n", stdout)
	assert.Equal(t, "Error: 1 of 1 direct dependency was unmatchable (use --allow-unmatchable to accept this)\n", stderr)
}

func TestAudit_SeverityThresholdWording(t *testing.T) {
	proj := `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`
	// Both vectors score LOW: 3.1 and 2.8.
	two := `{"vulns":[{"id":"A","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:H/PR:N/UI:R/S:U/C:L/I:N/A:N"}]},{"id":"B","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:L/AC:L/PR:L/UI:R/S:U/C:L/I:N/A:N"}]}]}`
	one := `{"vulns":[{"id":"A","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:H/PR:N/UI:R/S:U/C:L/I:N/A:N"}]}]}`

	auditProject(t, proj)
	osvServer(t, http.StatusOK, two)
	stdout, stderr, code := runCLI(t, "audit", "--ecosystem=Go", "--min-severity=high")
	assert.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "No OSV records at or above HIGH found under these names in Go")
	assert.NotContains(t, stdout, "No vulnerabilities")
	assert.Contains(t, stdout, "2 vulnerabilities below the HIGH threshold were not shown.")

	osvServer(t, http.StatusOK, one)
	stdout, _, code = runCLI(t, "audit", "--ecosystem=Go", "--min-severity=high")
	assert.Equal(t, 0, code)
	assert.Contains(t, stdout, "1 vulnerability below the HIGH threshold was not shown.")

	// Threshold low: the finding is shown and fails the run.
	stdout, _, code = runCLI(t, "audit", "--ecosystem=Go", "--min-severity=low")
	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, "LOW")
}

// The OSV client is built when an audit runs, after TestMain installed the
// network guard, so an audit test that forgets to set osvClient cannot reach
// the live API.
func TestAudit_DefaultOSVClientIsGuarded(t *testing.T) {
	require.Nil(t, osvClient, "tests must not leave a client behind")

	_, err := auditOSVClient().Query(context.Background(), "github.com/x/y", "1.0.0", "GIT")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "test network guard: connection to api.osv.dev:443 refused")
}
