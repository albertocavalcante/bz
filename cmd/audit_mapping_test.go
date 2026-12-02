package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/osv"
)

const rulesetsOnly = `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_python", version = "0.34.0")
bazel_dep(name = "gazelle", version = "0.38.0")
`

const upstreamProject = `module(name = "app", version = "1.0.0")

bazel_dep(name = "zlib", version = "1.3.1.bcr.5")
bazel_dep(name = "bzip2", version = "1.0.8")
bazel_dep(name = "boringssl", version = "0.0.0-20240530-2db0eb3")
bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_cc", version = "0.0.9")
bazel_dep(name = "abseil-cpp", version = "20240116.2")

archive_override(module_name = "rules_cc", urls = ["https://example.com/rules_cc.tar.gz"])
single_version_override(module_name = "abseil-cpp", version = "20240722.0")
`

// upstreamRegistry serves the source.json files of upstreamProject, with URLs
// copied from the BCR; rules_go has none.
func upstreamRegistry(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	for path, body := range map[string]string{
		"zlib/1.3.1.bcr.5":                 `{"url":"https://github.com/madler/zlib/releases/download/v1.3.1/zlib-1.3.1.tar.gz"}`,
		"bzip2/1.0.8":                      `{"url":"https://sourceware.org/pub/bzip2/bzip2-1.0.8.tar.gz"}`,
		"boringssl/0.0.0-20240530-2db0eb3": `{"url":"https://github.com/google/boringssl/archive/2db0eb3f96a5756298dcd7f9319e56a98585bd10.tar.gz"}`,
		"abseil-cpp/20240722.0":            `{"url":"https://github.com/abseil/abseil-cpp/releases/download/20240722.0/abseil-cpp-20240722.0.tar.gz"}`,
	} {
		dir := filepath.Join(root, "modules", path)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "source.json"), []byte(body), 0o644))
	}
	t.Setenv("BZ_REGISTRY", root)
}

// osvRecorder answers each OSV query with answer(body) and records the bodies.
func osvRecorder(t *testing.T, answer func(body string) string) func() []string {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		fmt.Fprint(w, answer(string(b)))
	}))
	t.Cleanup(srv.Close)
	old := osvClient
	osvClient = osv.NewClient(osv.WithAPIURL(srv.URL))
	t.Cleanup(func() { osvClient = old })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(bodies)
	}
}

func TestAudit_QueriesUpstreamTags(t *testing.T) {
	auditProject(t, upstreamProject)
	upstreamRegistry(t)
	queries := osvRecorder(t, func(body string) string {
		if strings.Contains(body, "madler/zlib") {
			return `{"vulns":[{"id":"CVE-2026-22184","summary":"Example"}]}`
		}
		return `{}`
	})

	stdout, stderr, code := runCLI(t, "audit")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Module  Version      ID              Severity  Summary  Fixed In\n"+
		"------  -------      --              --------  -------  --------\n"+
		"zlib    1.3.1.bcr.5  CVE-2026-22184  UNKNOWN   Example  -\n"+
		"\n"+
		"Queried 2 of 6 direct dependencies at their upstream GitHub tags:\n"+
		"  - zlib@1.3.1.bcr.5: https://github.com/madler/zlib at v1.3.1\n"+
		"  - abseil-cpp@20240722.0: https://github.com/abseil/abseil-cpp at 20240722.0\n"+
		"Unmatchable (4):\n"+
		"  - bzip2@1.0.8: the source is on sourceware.org, not on github.com\n"+
		"  - boringssl@0.0.0-20240530-2db0eb3: the source is pinned to a commit, which bz cannot look up yet\n"+
		"  - rules_go@0.50.1: the registry has no source.json for this version\n"+
		"  - rules_cc@0.0.9: overridden (archive) at MODULE.bazel:10:1: Bazel does not take it from the registry\n", stdout)
	assert.Equal(t, "Error: 1 vulnerability found; 4 of 6 direct dependencies were unmatchable (use --allow-unmatchable to accept this)\n", stderr)
	got := queries()
	require.Len(t, got, 2)
	assert.JSONEq(t, `{"package":{"name":"https://github.com/madler/zlib","ecosystem":"GIT"},"version":"v1.3.1"}`, got[0])
	assert.JSONEq(t, `{"package":{"name":"https://github.com/abseil/abseil-cpp","ecosystem":"GIT"},"version":"20240722.0"}`, got[1])
}

func TestAudit_QueriesUpstreamTagsJSON(t *testing.T) {
	auditProject(t, upstreamProject)
	upstreamRegistry(t)
	osvRecorder(t, func(string) string { return `{}` })

	stdout, stderr, code := runCLI(t, "audit", "--format=json", "--allow-unmatchable")

	assert.Equal(t, 0, code)
	assert.Equal(t, "note: OSV knows only the repositories and tags its records name; exit status 0 does not mean the modules are free of vulnerabilities\n", stderr)
	var got AuditResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &got), stdout)
	assert.Equal(t, AuditSummary{Scope: "direct", Total: 6, Checked: 2, Unmatchable: 4}, got.Summary)
	assert.Equal(t, []ModuleCoverage{
		{Module: "zlib", Version: "1.3.1.bcr.5", Status: "checked", Query: &Upstream{"GIT", "https://github.com/madler/zlib", "v1.3.1"}},
		{Module: "bzip2", Version: "1.0.8", Status: "unmatchable", Reason: "the source is on sourceware.org, not on github.com"},
		{Module: "boringssl", Version: "0.0.0-20240530-2db0eb3", Status: "unmatchable", Reason: "the source is pinned to a commit, which bz cannot look up yet"},
		{Module: "rules_go", Version: "0.50.1", Status: "unmatchable", Reason: "the registry has no source.json for this version"},
		{Module: "rules_cc", Version: "0.0.9", Status: "unmatchable", Reason: "overridden (archive) at MODULE.bazel:10:1: Bazel does not take it from the registry"},
		{Module: "abseil-cpp", Version: "20240722.0", Status: "checked", Query: &Upstream{"GIT", "https://github.com/abseil/abseil-cpp", "20240722.0"}},
	}, got.Modules)
}

const forcedNote = "note: --ecosystem=Go queries module names as package names; exit status 0 does not mean the modules were audited\n"

func TestAudit_ForcedEcosystemNeverClaimsClean(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStdout string
	}{
		{"text", []string{"audit", "--ecosystem=Go"},
			"Queried 3 of 3 direct dependencies as Go packages named after the module.\n" +
				"No OSV records found under these names in Go; this does not show the modules are free of vulnerabilities.\n"},
		{"lowercase is normalised", []string{"audit", "--ecosystem=go"},
			"Queried 3 of 3 direct dependencies as Go packages named after the module.\n" +
				"No OSV records found under these names in Go; this does not show the modules are free of vulnerabilities.\n"},
		{"threshold", []string{"audit", "--ecosystem=Go", "--min-severity=high"},
			"Queried 3 of 3 direct dependencies as Go packages named after the module.\n" +
				"No OSV records at or above HIGH found under these names in Go; this does not show the modules are free of vulnerabilities.\n"},
		{"json", []string{"audit", "--format=json", "--ecosystem=Go"}, `{
  "total": 3,
  "vulnerable": 0,
  "vulnerabilities": [],
  "summary": {
    "scope": "direct",
    "ecosystem": "Go",
    "total": 3,
    "checked": 3,
    "unmatchable": 0,
    "failed": 0,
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
      "module": "rules_python",
      "version": "0.34.0",
      "status": "checked",
      "query": {
        "ecosystem": "Go",
        "name": "rules_python",
        "version": "0.34.0"
      }
    },
    {
      "module": "gazelle",
      "version": "0.38.0",
      "status": "checked",
      "query": {
        "ecosystem": "Go",
        "name": "gazelle",
        "version": "0.38.0"
      }
    }
  ]
}
`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auditProject(t, rulesetsOnly)
			hits := osvServer(t, http.StatusOK, `{}`)

			stdout, stderr, code := runCLI(t, tt.args...)

			assert.Equal(t, tt.wantStdout, stdout)
			assert.Equal(t, forcedNote, stderr)
			assert.Equal(t, 0, code)
			assert.EqualValues(t, 3, hits.Load())
		})
	}
}

func TestAudit_ForcedEcosystemSingular(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "protobuf", version = "27.1")
`)
	osvServer(t, http.StatusOK, `{}`)

	stdout, _, code := runCLI(t, "audit", "--ecosystem=PyPI")

	assert.Equal(t, 0, code)
	assert.Equal(t, "Queried 1 of 1 direct dependency as a PyPI package named after the module.\n"+
		"No OSV records found under these names in PyPI; this does not show the modules are free of vulnerabilities.\n", stdout)
}

func TestAudit_ForcedEcosystemWithFindings(t *testing.T) {
	const fixture = `{"vulns":[{"id":"GHSA-0000-0000-0000","summary":"Example advisory from a test fixture","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:H/PR:N/UI:N/S:U/C:H/I:H/A:H"}]}]}`
	const want = "Module    Version  ID                   Severity  Summary                               Fixed In\n" +
		"------    -------  --                   --------  -------                               --------\n" +
		"rules_go  0.50.1   GHSA-0000-0000-0000  HIGH      Example advisory from a test fixture  -\n" +
		"\n" +
		"Queried 1 of 1 direct dependency as a Go package named after the module.\n"
	const wantErr = "Error: 1 vulnerability found\n"

	for _, args := range [][]string{
		{"audit", "--ecosystem=Go"},
		{"audit", "--ecosystem=Go", "--allow-unmatchable"},
	} {
		auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)
		osvServer(t, http.StatusOK, fixture)

		stdout, stderr, code := runCLI(t, args...)

		assert.Equal(t, want, stdout, args)
		assert.Equal(t, wantErr, stderr, args)
		assert.Equal(t, 1, code, args)
	}
}

func TestAudit_EcosystemValidation(t *testing.T) {
	const tail = "bz's list is from the OSV schema of 2026-11-24 (see https://ossf.github.io/osv-schema/#affectedpackage-field); if the spelling is right and OSV added it since, pass --ecosystem-unverified\n"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"typo", []string{"--ecosystem=pypy"}, `Error: invalid --ecosystem: unknown OSV ecosystem "pypy": did you mean "PyPI"? ` + tail},
		{"near miss", []string{"--ecosystem=Mavn"}, `Error: invalid --ecosystem: unknown OSV ecosystem "Mavn": did you mean "Maven"? ` + tail},
		{"unknown", []string{"--ecosystem=Brandnew"}, `Error: invalid --ecosystem: unknown OSV ecosystem "Brandnew": ` + tail},
		{"long value", []string{"--ecosystem=" + strings.Repeat("x", 100)}, `Error: invalid --ecosystem: unknown OSV ecosystem "` + strings.Repeat("x", 64) + `…": ` + tail},
		{"opt-in without ecosystem", []string{"--ecosystem-unverified"}, "Error: --ecosystem-unverified needs --ecosystem\n"},
		{"opt-in rejects garbage", []string{"--ecosystem=a/b", "--ecosystem-unverified"}, `Error: invalid --ecosystem "a/b": not a plausible ecosystem name` + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auditProject(t, rulesetsOnly)
			hits := osvServer(t, http.StatusOK, `{}`)

			stdout, stderr, code := runCLI(t, append([]string{"audit"}, tt.args...)...)

			assert.Empty(t, stdout)
			assert.Equal(t, tt.want, stderr)
			assert.Equal(t, 1, code)
			assert.Zero(t, hits.Load())
		})
	}
}

func TestAudit_UnverifiedEcosystemIsSentAsGiven(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		fmt.Fprint(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	old := osvClient
	osvClient = osv.NewClient(osv.WithAPIURL(srv.URL))
	t.Cleanup(func() { osvClient = old })

	stdout, stderr, code := runCLI(t, "audit", "--ecosystem=Brandnew", "--ecosystem-unverified")

	assert.JSONEq(t, `{"package":{"name":"rules_go","ecosystem":"Brandnew"},"version":"0.50.1"}`, got)
	assert.Equal(t, "Queried 1 of 1 direct dependency as a Brandnew package named after the module.\n"+
		"No OSV records found under these names in Brandnew; this does not show the modules are free of vulnerabilities.\n", stdout)
	assert.Equal(t, "warning: --ecosystem=Brandnew is not in bz's list of OSV ecosystems (2026-11-24); a misspelling would silently match nothing\n"+
		"note: --ecosystem=Brandnew queries module names as package names; exit status 0 does not mean the modules were audited\n", stderr)
	assert.Equal(t, 0, code)
}

// A module matched by its GitHub tag has OSV records with commits, so there is
// no registry version to suggest; the run stops before any lookup.
func TestAudit_SuggestFixesNeedsEcosystem(t *testing.T) {
	auditProject(t, upstreamProject)
	requests := recordingRegistry(t, nil)
	queries := osvRecorder(t, func(string) string { return `{}` })

	stdout, stderr, code := runCLI(t, "audit", "--suggest-fixes")

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: --suggest-fixes needs --ecosystem: bz suggests versions only for modules matched by name in an OSV ecosystem\n"+
		"note: a module matched by its GitHub tag has OSV records with commits, not registry versions\n"+
		"help: add --ecosystem=<name>, or drop --suggest-fixes\n", stderr)
	assert.Empty(t, requests())
	assert.Empty(t, queries())
}

func TestAudit_FixFlagIsGone(t *testing.T) {
	stdout, stderr, code := runCLI(t, "audit", "--fix")

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: unknown flag: --fix\n"+
		"help: \"Fixed In\" is always shown now; for upgrade commands use --suggest-fixes with --ecosystem\n"+
		"Run 'bz audit --help' for usage.\n", stderr)
}

func TestAudit_RenamedFlagsHint(t *testing.T) {
	tests := []struct{ flag, help string }{
		{"--allow-unchecked", "renamed to --allow-unmatchable"},
		{"--severity=high", "renamed to --min-severity"},
	}
	for _, tt := range tests {
		t.Run(tt.flag, func(t *testing.T) {
			stdout, stderr, code := runCLI(t, "audit", tt.flag)

			assert.Equal(t, 1, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: unknown flag: "+strings.SplitN(tt.flag, "=", 2)[0]+"\n"+
				"help: "+tt.help+"\n"+
				"Run 'bz audit --help' for usage.\n", stderr)
		})
	}
}

// The stderr note explains an exit status of 0, so a failing run has none.
func TestAudit_NoEmptyAnswerNoteWhenTheRunFails(t *testing.T) {
	auditProject(t, upstreamProject)
	upstreamRegistry(t)
	osvRecorder(t, func(string) string { return `{}` })

	_, stderr, code := runCLI(t, "audit")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: 4 of 6 direct dependencies were unmatchable (use --allow-unmatchable to accept this)\n", stderr)
}

// An override that names a registry takes the module from a source bz does
// not query, even when it pins a version. Under multiple_version_override
// Bazel may build several versions, none necessarily the bazel_dep one.
func TestAudit_OverridesDecideWhatIsQueried(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "zlib", version = "1.2.11")
bazel_dep(name = "abseil-cpp", version = "20240722.0")
bazel_dep(name = "bzip2", version = "1.0.8")
bazel_dep(name = "rules_cc")

single_version_override(module_name = "zlib", version = "1.2.11", registry = "https://registry.example.invalid")
multiple_version_override(module_name = "abseil-cpp", versions = ["20240116.2", "20240722.0"])
multiple_version_override(module_name = "bzip2", versions = ["1.0.6", "1.0.9"])
multiple_version_override(module_name = "rules_cc", versions = ["0.0.9"])
`)
	upstreamRegistry(t)
	queries := osvRecorder(t, func(string) string { return `{}` })

	stdout, _, code := runCLI(t, "audit", "--format=json", "--allow-unmatchable")

	assert.Equal(t, 0, code)
	var got AuditResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &got), stdout)
	const multiple = "dependents are moved to an allowed version; bz does not choose among them"
	assert.Equal(t, []ModuleCoverage{
		{Module: "zlib", Version: "1.2.11", Status: "unmatchable",
			Reason: "overridden (single_version) at MODULE.bazel:8:1: Bazel fetches it from the override's registry, which bz does not query"},
		{Module: "abseil-cpp", Version: "20240722.0", Status: "unmatchable", Reason: "overridden (multiple_version) at MODULE.bazel:9:1: " + multiple},
		{Module: "bzip2", Version: "1.0.8", Status: "unmatchable", Reason: "overridden (multiple_version) at MODULE.bazel:10:1: " + multiple},
		{Module: "rules_cc", Version: "", Status: "unmatchable", Reason: "overridden (multiple_version) at MODULE.bazel:11:1: " + multiple},
	}, got.Modules)
	assert.Empty(t, queries())
}
