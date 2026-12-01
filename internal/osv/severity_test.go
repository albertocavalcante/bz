package osv

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// querySeverity serves one OSV record and returns the severity Query gives it
// when asked about pkg.
func querySeverity(t *testing.T, record []byte, pkg Package) Severity {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"vulns":[%s]}`, record)
	}))
	defer server.Close()

	vulns, err := NewClient(WithAPIURL(server.URL)).Query(context.Background(), pkg.Name, "", pkg.Ecosystem)

	require.NoError(t, err)
	require.Len(t, vulns, 1)
	return vulns[0].Severity
}

// The fixtures are excerpts of https://api.osv.dev/v1/vulns/<id> retrieved on
// 2026-12-01: id, modified, severity and database_specific unchanged, and the
// affected entries that carry a severity (only BIT-django-2021-33203 has one),
// reduced to their package name, ecosystem and severity.
func TestQuery_SeverityOfRealRecords(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		id   string
		pkg  Package
		want Severity
	}{
		{"CVSS 3.1 base 7.5", "GHSA-4374-p667-p6c8", Package{"golang.org/x/net", "Go"}, SeverityHigh},
		{"CVSS 3.0 base 5.9", "GHSA-cmfg-87vq-g5g4", Package{"com.fasterxml.jackson.core:jackson-databind", "Maven"}, SeverityMedium},
		{"CVSS 4.0 5.3", "GHSA-vvgc-356p-c3xw", Package{"golang.org/x/net", "Go"}, SeverityMedium},
		{"CVSS 4.0 6.9 over 3.1 7.5", "GHSA-fr28-569j-53c4", Package{"django", "PyPI"}, SeverityMedium},
		{"CVSS 4.0 9.3 over 3.1 6.1", "GHSA-78vx-ggch-wghm", Package{"django", "PyPI"}, SeverityCritical},
		{"CVSS 4.0 with E:U 2.7", "GHSA-2f9x-5v75-3qv4", Package{"django", "PyPI"}, SeverityLow},
		{"GitHub rating without a vector", "GHSA-xmmx-7jpf-fx42", Package{"github.com/docker/docker", "Go"}, SeverityMedium},
		{"no severity", "GO-2023-2102", Package{"golang.org/x/net", "Go"}, SeverityUnknown},
		{"package-level CVSS 3.1 4.9", "BIT-django-2021-33203", Package{"django", "Bitnami"}, SeverityMedium},
		{"another package's severity", "BIT-django-2021-33203", Package{"flask", "Bitnami"}, SeverityUnknown},
		{"same name in another ecosystem", "BIT-django-2021-33203", Package{"django", "PyPI"}, SeverityUnknown},
		{"highest of two CVSS 3.1, not the Ubuntu priority", "UBUNTU-CVE-2022-1292", Package{"openssl", "Ubuntu:22.04:LTS"}, SeverityCritical},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			record, err := os.ReadFile(filepath.Join("testdata", tt.id+".json"))
			require.NoError(t, err)

			assert.Equal(t, tt.want, querySeverity(t, record, tt.pkg))
		})
	}
}

func TestQuery_SeverityOfSyntheticRecords(t *testing.T) {
	t.Parallel()
	const v31 = "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"
	const v40 = "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:N/SI:N/SA:N"
	tests := []struct {
		name   string
		record string
		want   Severity
	}{
		{"bare number", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"9.8"}]}`, SeverityUnknown},
		{"Inf", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"Inf"}]}`, SeverityUnknown},
		{"empty", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":""}]}`, SeverityUnknown},
		{"missing base metric", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H"}]}`, SeverityUnknown},
		{"repeated metric", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}]}`, SeverityUnknown},
		{"lowercase value", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:n/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}]}`, SeverityUnknown},
		{"trailing slash", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"` + v31 + `/"}]}`, SeverityUnknown},
		{"unknown minor version", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"CVSS:3.2/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}]}`, SeverityUnknown},
		{"v4 vector typed CVSS_V3", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"` + v40 + `"}]}`, SeverityUnknown},
		{"v3.1 vector typed CVSS_V4", `{"id":"GHSA-test","severity":[{"type":"CVSS_V4","score":"` + v31 + `"}]}`, SeverityUnknown},
		{"v3.0 vector typed CVSS_V4", `{"id":"GHSA-test","severity":[{"type":"CVSS_V4","score":"CVSS:3.0/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}]}`, SeverityUnknown},
		{"v4 metrics out of order", `{"id":"GHSA-test","severity":[{"type":"CVSS_V4","score":"CVSS:4.0/AC:L/AV:N/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:N/SI:N/SA:N"}]}`, SeverityUnknown},
		{"bad v4 beside a good v3", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"` + v31 + `"},{"type":"CVSS_V4","score":"9.3"}]}`, SeverityUnknown},
		{"bad v3 beside a good v4", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"9.8"},{"type":"CVSS_V4","score":"` + v40 + `"}]}`, SeverityUnknown},
		{"bad vector beside a GitHub rating", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"9.8"}],"database_specific":{"severity":"HIGH"}}`, SeverityUnknown},
		{"highest of two v3, listed second", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:L/AC:L/PR:L/UI:R/S:U/C:L/I:N/A:N"},{"type":"CVSS_V3","score":"` + v31 + `"}]}`, SeverityCritical},
		{"v3 metrics in any order", `{"id":"GHSA-test","severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AC:L/AV:N/PR:N/UI:N/S:U/C:H/I:H/A:H"}]}`, SeverityCritical},
		{"score 0.0", `{"id":"GHSA-test","severity":[{"type":"CVSS_V4","score":"CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:N/VI:N/VA:N/SC:N/SI:N/SA:N"}]}`, SeverityNone},
		{"CVSS v2 only", `{"id":"GHSA-test","severity":[{"type":"CVSS_V2","score":"AV:N/AC:L/Au:N/C:C/I:C/A:C"}]}`, SeverityUnknown},
		{"GitHub LOW", `{"id":"GHSA-test","database_specific":{"severity":"LOW"}}`, SeverityLow},
		{"GitHub HIGH", `{"id":"GHSA-test","database_specific":{"severity":"HIGH"}}`, SeverityHigh},
		{"GitHub CRITICAL", `{"id":"GHSA-test","database_specific":{"severity":"CRITICAL"}}`, SeverityCritical},
		{"database_specific outside GitHub", `{"id":"BIT-test","database_specific":{"severity":"HIGH"}}`, SeverityUnknown},
		{"unrecognised GitHub rating", `{"id":"GHSA-test","database_specific":{"severity":"moderate"}}`, SeverityUnknown},
		{"database_specific severity not a string", `{"id":"GHSA-test","database_specific":{"severity":{"level":3}}}`, SeverityUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, querySeverity(t, []byte(tt.record), Package{"pkg", "Go"}))
		})
	}
}
