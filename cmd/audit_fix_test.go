package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/osv"
	"github.com/albertocavalcante/bz/internal/registry"
)

// fixedIn is the common single range: every version before fixed is affected.
func fixedIn(fixed string) []osv.Range {
	return []osv.Range{{Type: "SEMVER", Events: []osv.Event{{Introduced: "0"}, {Fixed: fixed}}}}
}

func events(es ...osv.Event) []osv.Range {
	return []osv.Range{{Type: "SEMVER", Events: es}}
}

func TestAffects(t *testing.T) {
	gitFixed := osv.Range{Type: "GIT", Events: []osv.Event{{Introduced: "0"}, {Fixed: "4b1f9c2"}}}
	tests := []struct {
		name    string
		vuln    osv.Vulnerability
		version string
		want    bool
		wantErr string
	}{
		{"before the fix", osv.Vulnerability{Ranges: fixedIn("1.0.2")}, "1.0.1", true, ""},
		{"at the fix", osv.Vulnerability{Ranges: fixedIn("1.0.2")}, "1.0.2", false, ""},
		{"Bazel order, not string order", osv.Vulnerability{Ranges: fixedIn("0.10.0")}, "0.9.0", true, ""},
		{"prerelease of the fix", osv.Vulnerability{Ranges: fixedIn("1.0.0")}, "1.0.0-rc1", true, ""},
		{"between two intervals", osv.Vulnerability{Ranges: events(osv.Event{Introduced: "1.0.0"}, osv.Event{Fixed: "1.0.2"}, osv.Event{Introduced: "2.0.0"}, osv.Event{Fixed: "2.0.4"})}, "1.5.0", false, ""},
		{"second interval", osv.Vulnerability{Ranges: events(osv.Event{Introduced: "1.0.0"}, osv.Event{Fixed: "1.0.2"}, osv.Event{Introduced: "2.0.0"}, osv.Event{Fixed: "2.0.4"})}, "2.0.1", true, ""},
		{"unsorted events", osv.Vulnerability{Ranges: events(osv.Event{Fixed: "2.0"}, osv.Event{Introduced: "1.0"})}, "1.5", true, ""},
		{"listed version", osv.Vulnerability{Affected: []string{"3.0.0"}, Ranges: fixedIn("1.0")}, "3.0.0", true, ""},
		{"unlisted version", osv.Vulnerability{Affected: []string{"3.0.0"}, Ranges: fixedIn("1.0")}, "3.0.1", false, ""},
		{"GIT range with a fix skipped", osv.Vulnerability{Ranges: append(fixedIn("1.0.2"), gitFixed)}, "1.0.3", false, ""},
		{"range without a type", osv.Vulnerability{ID: "GHSA-x", Ranges: []osv.Range{{Events: []osv.Event{{Introduced: "0"}, {Fixed: "1.0"}}}}}, "0.5", false, "OSV record GHSA-x has a range with no type"},
		{"ECOSYSTEM range", osv.Vulnerability{ID: "PYSEC-x", Ranges: []osv.Range{{Type: "ECOSYSTEM", Events: []osv.Event{{Introduced: "3.0rc1"}, {Fixed: "3.0.2"}}}}}, "3.0.1", false, "OSV record PYSEC-x uses ECOSYSTEM ranges, whose version order bz cannot reproduce"},
		{"last_affected", osv.Vulnerability{ID: "GHSA-x", Ranges: events(osv.Event{Introduced: "0"}, osv.Event{LastAffected: "1.2.3"})}, "1.2.3.bcr.1", false, "OSV record GHSA-x ends a range with last_affected or limit, which can leave affected versions out"},
		{"limit", osv.Vulnerability{ID: "GHSA-x", Ranges: events(osv.Event{Introduced: "0"}, osv.Event{Limit: "1.5.0"})}, "1.5.0", false, "OSV record GHSA-x ends a range with last_affected or limit, which can leave affected versions out"},
		{"GIT range without a fix", osv.Vulnerability{ID: "GHSA-x", Ranges: append(fixedIn("1.0"), osv.Range{Type: "GIT", Events: []osv.Event{{Introduced: "4b1f9c2"}}})}, "2.0", false, "OSV record GHSA-x has a GIT range with no fixed commit"},
		{"only listed versions", osv.Vulnerability{ID: "GHSA-x", Affected: []string{"0.3.0"}}, "0.3.1", false, "OSV record GHSA-x has no SEMVER range for this package"},
		{"event outside Bazel versions", osv.Vulnerability{Ranges: fixedIn("1.0.0_beta")}, "0.9.0", false, `"1.0.0_beta" is not a Bazel version`},
		{"empty version", osv.Vulnerability{Ranges: fixedIn("1.0.0")}, "", false, `"" is not a Bazel version`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := affects(&tt.vuln, tt.version)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFixedVersion(t *testing.T) {
	twoBranches := events(osv.Event{Introduced: "0"}, osv.Event{Fixed: "1.2.5"}, osv.Event{Introduced: "1.3.0"}, osv.Event{Fixed: "1.3.2"})
	tests := []struct {
		name    string
		vuln    osv.Vulnerability
		current string
		want    string
		wantErr string
	}{
		{"fix on the first branch", osv.Vulnerability{Ranges: twoBranches}, "1.2.0", "1.2.5", ""},
		{"fix on the second branch", osv.Vulnerability{Ranges: twoBranches}, "1.3.1", "1.3.2", ""},
		{"fix that a later range affects", osv.Vulnerability{Ranges: append(fixedIn("1.1"), events(osv.Event{Introduced: "1.1"}, osv.Event{Fixed: "1.2"})...)}, "1.0", "1.2", ""},
		{"unfixed", osv.Vulnerability{Ranges: events(osv.Event{Introduced: "1.0"})}, "1.5", "", ""},
		{"listed version past every SEMVER fix, never a GIT commit", osv.Vulnerability{Affected: []string{"1.5"}, Ranges: append(fixedIn("1.0"), osv.Range{Type: "GIT", Events: []osv.Event{{Introduced: "c1"}, {Fixed: "abcdef1"}}})}, "1.5", "", ""},
		{"current outside the ranges", osv.Vulnerability{ID: "GHSA-x", Ranges: events(osv.Event{Introduced: "2.0"}, osv.Event{Fixed: "2.1"})}, "1.0", "", "OSV record GHSA-x does not cover 1.0 in Bazel version order"},
		{"no data for the package", osv.Vulnerability{ID: "GHSA-x"}, "1.0", "", "OSV record GHSA-x lists no affected versions for this package"},
		{"ECOSYSTEM range", osv.Vulnerability{ID: "GHSA-x", Ranges: []osv.Range{{Type: "ECOSYSTEM", Events: []osv.Event{{Introduced: "0"}, {Fixed: "2.0"}}}}}, "1.0", "", "OSV record GHSA-x uses ECOSYSTEM ranges, whose version order bz cannot reproduce"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := fixedVersion(&tt.vuln, tt.current)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSuggestFix(t *testing.T) {
	reg := metadataRegistry{
		"rules_go": {
			Versions:       []string{"0.46.0", "0.49.0", "0.50.0-rc1", "0.50.0", "0.50.1", "0.51.0"},
			YankedVersions: map[string]string{"0.50.0": "broken"},
		},
		"order":     {Versions: []string{"0.8.0", "0.9.0", "0.10.0"}},
		"reopened":  {Versions: []string{"1.0", "1.1", "2.0"}},
		"unfixed":   {Versions: []string{"1.0", "1.5"}},
		"preonly":   {Versions: []string{"1.0", "1.1-rc1"}},
		"prefer":    {Versions: []string{"1.0", "1.1-rc1", "1.1"}},
		"stable1st": {Versions: []string{"1.0", "1.1", "1.1-rc1"}},
		"down":      {Versions: []string{"0.9", "1.1", "1.2"}},
		"build":     {Versions: []string{"1.0", "1.1+bcr.1", "1.2"}, YankedVersions: map[string]string{"1.1": "broken"}},
		"bad.name.": {Versions: []string{"1.0", "1.1"}},
		"badevent":  {Versions: []string{"1.0", "1.1"}},
		"snap":      {Versions: []string{"1.0.0", "snapshot"}},
	}
	tests := []struct {
		name, module, current, setting string
		vulns                          []osv.Vulnerability
		want                           AuditFix
	}{
		{
			"lowest stable unyanked unaffected version", "rules_go", "0.46.0", "",
			[]osv.Vulnerability{{Ranges: fixedIn("0.50.0")}},
			AuditFix{Target: "0.50.1", Command: "bz mod update rules_go@0.50.1"},
		},
		{
			"registry set by a flag", "rules_go", "0.46.0", "flag --registry",
			[]osv.Vulnerability{{Ranges: fixedIn("0.50.0")}},
			AuditFix{Target: "0.50.1", Command: "bz mod update rules_go@0.50.1", Note: "this audit read the registry set by flag --registry; run the command with the same setting in effect"},
		},
		{
			"fixes compared in Bazel order", "order", "0.8.0", "",
			[]osv.Vulnerability{{Ranges: fixedIn("0.9.0")}, {Ranges: fixedIn("0.10.0")}},
			AuditFix{Target: "0.10.0", Command: "bz mod update order@0.10.0"},
		},
		{
			"never a downgrade", "down", "1.1", "",
			[]osv.Vulnerability{{Ranges: events(osv.Event{Introduced: "1.0"}, osv.Event{Fixed: "1.2"})}},
			AuditFix{Target: "1.2", Command: "bz mod update down@1.2"},
		},
		{
			"yanked under another build spelling", "build", "1.0", "",
			[]osv.Vulnerability{{Ranges: fixedIn("1.1")}},
			AuditFix{Target: "1.2", Command: "bz mod update build@1.2"},
		},
		{
			"fix below a version affected again", "reopened", "1.0", "",
			[]osv.Vulnerability{{Ranges: append(fixedIn("1.1"), events(osv.Event{Introduced: "2.0"})...)}},
			AuditFix{Target: "1.1", Command: "bz mod update reopened@1.1"},
		},
		{
			"no fixed version in the registry", "unfixed", "1.0", "",
			[]osv.Vulnerability{{Ranges: fixedIn("2.0")}},
			AuditFix{Problem: "no registry version is free of these vulnerabilities"},
		},
		{
			"only a prerelease fixes it", "preonly", "1.0", "",
			[]osv.Vulnerability{{Ranges: fixedIn("1.1-rc1")}},
			AuditFix{Target: "1.1-rc1", Command: "bz mod update preonly@1.1-rc1"},
		},
		{
			"stable preferred over a lower prerelease", "prefer", "1.0", "",
			[]osv.Vulnerability{{Ranges: fixedIn("1.1-rc1")}},
			AuditFix{Target: "1.1", Command: "bz mod update prefer@1.1"},
		},
		{
			"stable kept when a lower prerelease comes later", "stable1st", "1.0", "",
			[]osv.Vulnerability{{Ranges: fixedIn("1.1-rc1")}},
			AuditFix{Target: "1.1", Command: "bz mod update stable1st@1.1"},
		},
		{
			"module missing from the registry", "absent", "1.0", "",
			[]osv.Vulnerability{{Ranges: fixedIn("2.0")}},
			AuditFix{Problem: "registry lookup failed: module not found"},
		},
		{
			"ranges that miss the current version", "rules_go", "0.46.0", "",
			[]osv.Vulnerability{{ID: "GHSA-x", Ranges: events(osv.Event{Introduced: "1.0"})}},
			AuditFix{Problem: "cannot compare versions: OSV record GHSA-x does not cover 0.46.0 in Bazel version order"},
		},
		{
			"ecosystem-specific versions", "rules_go", "0.46.0", "",
			[]osv.Vulnerability{{ID: "GHSA-x", Ranges: []osv.Range{{Type: "ECOSYSTEM", Events: []osv.Event{{Introduced: "0"}, {Fixed: "0.50.0"}}}}}},
			AuditFix{Problem: "cannot compare versions: OSV record GHSA-x uses ECOSYSTEM ranges, whose version order bz cannot reproduce"},
		},
		{
			"candidate that cannot be compared", "badevent", "1.0", "",
			[]osv.Vulnerability{{Affected: []string{"1.0"}, Ranges: events(osv.Event{Introduced: "1.0_beta"})}},
			AuditFix{Problem: `cannot compare versions: "1.0_beta" is not a Bazel version`},
		},
		{
			"text-first target is writable", "snap", "1.0.0", "",
			[]osv.Vulnerability{{Ranges: fixedIn("1.1")}},
			AuditFix{Target: "snapshot", Command: "bz mod update snap@snapshot"},
		},
		{
			"bazel_dep without a version", "rules_go", "", "",
			[]osv.Vulnerability{{Ranges: fixedIn("0.50.0")}},
			AuditFix{Problem: "the bazel_dep has no version, so bz cannot tell which versions are affected"},
		},
		{
			"no command for an invalid module name", "bad.name.", "1.0", "",
			[]osv.Vulnerability{{Ranges: fixedIn("1.1")}},
			AuditFix{Target: "1.1", Problem: "the module name is not valid, so no command is suggested"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var vulns []*osv.Vulnerability
			for i := range tt.vulns {
				vulns = append(vulns, &tt.vulns[i])
			}
			tt.want.Module, tt.want.Version = tt.module, tt.current

			assert.Equal(t, tt.want, suggestFix(context.Background(), reg, tt.module, tt.current, vulns, tt.setting))
		})
	}
}

// metadataRegistry serves module metadata from a map. A real registry rejects
// invalid module names before suggestFix sees them; this one does not.
type metadataRegistry map[string]*registry.Metadata

func (m metadataRegistry) GetMetadata(_ context.Context, name string) (*registry.Metadata, error) {
	if meta, ok := m[name]; ok {
		return meta, nil
	}
	return nil, registry.ErrModuleNotFound
}

func (metadataRegistry) GetModuleBazel(context.Context, string, string) ([]byte, error) {
	return nil, errors.New("not used by audit")
}

func (metadataRegistry) ListModules(context.Context) ([]string, error) {
	return nil, errors.New("not used by audit")
}

func (metadataRegistry) Type() string   { return "test" }
func (metadataRegistry) String() string { return "test registry" }

// auditRegistry writes a file registry holding metadata for one module,
// points BZ_REGISTRY at it and returns its path.
func auditRegistry(t *testing.T, module, metadata string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "modules", module)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(metadata), 0o644))
	root := filepath.Dir(filepath.Dir(dir))
	t.Setenv("BZ_REGISTRY", root)
	return root
}

const fixRecord = `{"vulns":[{"id":"GHSA-aaaa-bbbb-cccc","summary":"Title with \u001b]8;;https://evil.example\u0007a link\u001b]8;;\u0007 and more words","affected":[{"package":{"name":"rules_go","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"0.10.0"}]}]}]},` +
	`{"id":"GHSA-dddd-eeee-ffff","summary":"Second issue","affected":[{"package":{"name":"rules_go","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"0.9.1"}]}]}]}]}`

func TestAudit_SuggestFixes(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.9.0")
`)
	auditRegistry(t, "rules_go", `{"versions":["0.9.0","0.9.1","0.10.0","0.11.0"]}`)
	osvServer(t, http.StatusOK, fixRecord)

	stdout, stderr, code := runCLI(t, "audit", "--ecosystem=Go", "--suggest-fixes")

	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: 2 vulnerabilities found\n", stderr)
	assert.Equal(t, "Module    Version  ID                   Severity  Summary                                                         Fixed In\n"+
		"------    -------  --                   --------  -------                                                         --------\n"+
		`rules_go  0.9.0    GHSA-aaaa-bbbb-cccc  UNKNOWN   Title with \x1b]8;;https://evil.example\x07a link\x1b]8;;\x07…  0.10.0`+"\n"+
		"rules_go  0.9.0    GHSA-dddd-eeee-ffff  UNKNOWN   Second issue                                                    0.9.1\n"+
		"\n"+
		"Suggested fixes:\n"+
		"  rules_go 0.9.0 -> 0.10.0, the lowest registry version none of these vulnerabilities affect (matched by name in Go: check that rules_go is that project)\n"+
		"    bz mod update rules_go@0.10.0\n"+
		"    note: this audit read the registry set by environment BZ_REGISTRY; run the command with the same setting in effect\n"+
		"\n"+
		"Queried 1 of 1 direct dependency as a Go package named after the module.\n", stdout)
}

func TestAudit_SuggestFixesJSON(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.9.0")
`)
	auditRegistry(t, "rules_go", `{"versions":["0.9.0","0.9.1","0.10.0","0.11.0"]}`)
	osvServer(t, http.StatusOK, fixRecord)

	stdout, _, code := runCLI(t, "audit", "--ecosystem=Go", "--suggest-fixes", "--format=json")

	assert.Equal(t, 1, code)
	assert.Contains(t, stdout, `"module": "rules_go",
      "version": "0.9.0",
      "match": "name",
      "ecosystem": "Go",
      "target": "0.10.0",`)
	var got struct {
		Vulnerabilities []AuditVuln `json:"vulnerabilities"`
		Fixes           []AuditFix  `json:"fixes"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	require.Len(t, got.Vulnerabilities, 2)
	assert.Equal(t, "0.10.0", got.Vulnerabilities[0].Fixed)
	assert.Equal(t, "0.9.1", got.Vulnerabilities[1].Fixed)
	assert.Equal(t, "Title with \x1b]8;;https://evil.example\x07a link\x1b]8;;\x07 and more words", got.Vulnerabilities[0].Summary)
	assert.Equal(t, []AuditFix{{Module: "rules_go", Version: "0.9.0", Match: "name", Ecosystem: "Go", Target: "0.10.0", Command: "bz mod update rules_go@0.10.0",
		Note: "this audit read the registry set by environment BZ_REGISTRY; run the command with the same setting in effect"}}, got.Fixes)
}

func TestAudit_SuggestFixesWithRegistryFlag(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.9.0")
`)
	reg := auditRegistry(t, "rules_go", `{"versions":["0.9.0","0.9.1","0.10.0","0.11.0"]}`)
	t.Setenv("BZ_REGISTRY", "")
	osvServer(t, http.StatusOK, fixRecord)

	stdout, _, code := runCLI(t, "--registry", reg, "audit", "--ecosystem=Go", "--suggest-fixes", "--format=json")

	assert.Equal(t, 1, code)
	var got struct {
		Fixes []AuditFix `json:"fixes"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.Equal(t, []AuditFix{{Module: "rules_go", Version: "0.9.0", Match: "name", Ecosystem: "Go", Target: "0.10.0", Command: "bz mod update rules_go@0.10.0",
		Note: "this audit read the registry set by flag --registry; run the command with the same setting in effect"}}, got.Fixes)
}

func TestAudit_SuggestFixesForPinnedModule(t *testing.T) {
	auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.8.0")

single_version_override(module_name = "rules_go", version = "0.9.0")
`)
	auditRegistry(t, "rules_go", `{"versions":["0.9.0","0.9.1","0.10.0","0.11.0"]}`)
	osvServer(t, http.StatusOK, fixRecord)

	stdout, _, code := runCLI(t, "audit", "--ecosystem=Go", "--suggest-fixes", "--format=json")

	assert.Equal(t, 1, code)
	var got struct {
		Fixes []AuditFix `json:"fixes"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.Equal(t, []AuditFix{{Module: "rules_go", Version: "0.9.0", Match: "name", Ecosystem: "Go", Target: "0.10.0",
		Problem: "to move to it, edit the single_version_override at MODULE.bazel:5:1, which bz mod update leaves alone"}}, got.Fixes)
}

// recordingRegistry serves files from an HTTP registry, points BZ_REGISTRY at
// it and returns the paths requested so far.
func recordingRegistry(t *testing.T, files map[string]string) func() []string {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("BZ_REGISTRY", srv.URL)
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(paths)
	}
}

// The Fixed In column comes from the OSV records alone: a GIT-mode audit
// reads only the registry files it needed before the column (metadata.json and
// source.json), and an --ecosystem audit reads nothing from it.
func TestAudit_FixedInNeedsNoRegistryMetadata(t *testing.T) {
	t.Run("GIT", func(t *testing.T) {
		auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "zlib", version = "1.3.1")
`)
		requests := recordingRegistry(t, map[string]string{
			"/modules/zlib/metadata.json":     `{"versions":["1.3.1"]}`,
			"/modules/zlib/1.3.1/source.json": `{"url":"https://github.com/madler/zlib/releases/download/v1.3.1/zlib-1.3.1.tar.gz"}`,
		})
		osvServer(t, http.StatusOK, `{"vulns":[{"id":"CVE-2026-22184","summary":"Example"}]}`)

		stdout, _, code := runCLI(t, "audit")

		assert.Equal(t, 1, code)
		assert.Equal(t, "Module  Version  ID              Severity  Summary  Fixed In\n"+
			"------  -------  --              --------  -------  --------\n"+
			"zlib    1.3.1    CVE-2026-22184  UNKNOWN   Example  -\n"+
			"\n"+
			"Queried 1 of 1 direct dependency at its upstream GitHub tag:\n"+
			"  - zlib@1.3.1: https://github.com/madler/zlib at v1.3.1\n", stdout)
		assert.Equal(t, []string{"/modules/zlib/metadata.json", "/modules/zlib/1.3.1/source.json"}, requests())
	})

	t.Run("ecosystem", func(t *testing.T) {
		auditProject(t, `module(name = "app", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.9.0")
`)
		requests := recordingRegistry(t, nil)
		osvServer(t, http.StatusOK, fixRecord)

		stdout, _, code := runCLI(t, "audit", "--ecosystem=Go")

		assert.Equal(t, 1, code)
		assert.Equal(t, "Module    Version  ID                   Severity  Summary                                                         Fixed In\n"+
			"------    -------  --                   --------  -------                                                         --------\n"+
			`rules_go  0.9.0    GHSA-aaaa-bbbb-cccc  UNKNOWN   Title with \x1b]8;;https://evil.example\x07a link\x1b]8;;\x07…  0.10.0`+"\n"+
			"rules_go  0.9.0    GHSA-dddd-eeee-ffff  UNKNOWN   Second issue                                                    0.9.1\n"+
			"\n"+
			"Queried 1 of 1 direct dependency as a Go package named after the module.\n", stdout)
		assert.Empty(t, requests())
	})
}
