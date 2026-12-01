package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/osv"
)

func TestAudit_RedirectingOSVServerFailsEachModuleInOneLine(t *testing.T) {
	auditProject(t, mappedModules)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{}`) }))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/v1/query?token=secret", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	old := osvClient
	osvClient = osv.NewClient(osv.WithAPIURL(srv.URL))
	t.Cleanup(func() { osvClient = old })

	stdout, stderr, code := runCLI(t, "audit", "--ecosystem=Go")

	line := fmt.Sprintf("query failed: send request: Post %q: redirect leaves the OSV API origin: %q -> %q\n", other.URL+"/v1/query", srv.URL, other.URL+"/v1/query")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Queried 0 of 2 direct dependencies as Go packages named after the module.\n"+
		"Not queried (2):\n"+
		"  - rules_go@0.50.1: "+line+
		"  - gazelle@0.38.0: "+line+
		"No direct dependency could be queried; no OSV data was obtained.\n", stdout)
	assert.Equal(t, "Error: OSV queries failed for 2 of 2 direct dependencies\n", stderr)
}

func TestAudit_JSONFailureReasonCarriesTheOriginalBody(t *testing.T) {
	auditProject(t, mappedModules)
	osvServer(t, http.StatusBadGateway, "upstream \x1b[2J\u009b down")

	stdout, _, code := runCLI(t, "audit", "--json", "--ecosystem=Go")

	assert.Equal(t, 1, code)
	assert.NotContains(t, stdout, "\x1b")
	assert.NotContains(t, stdout, "\u009b")
	var got AuditResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &got), stdout)
	require.NotEmpty(t, got.Unchecked)
	assert.Equal(t, "query failed: OSV API returned status 502: upstream \x1b[2J\u009b down", got.Unchecked[0].Reason)
}
