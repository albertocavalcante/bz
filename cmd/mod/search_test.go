package mod

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestTruncateRunes(t *testing.T) {
	tests := []struct {
		name, in, want string
		limit          int
	}{
		{"short", "https://a.example", "https://a.example", 50},
		{"exact", "abcde", "abcde", 5},
		{"ascii cut", "abcdefgh", "ab...", 5},
		{"multibyte cut", "ééééééé", "éé...", 5},
		{"multibyte fits in bytes over limit", "ééééé", "ééééé", 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, truncateRunes(tt.in, tt.limit))
		})
	}
}

func TestSearchCmd_CountsAllMatchesWhenLimited(t *testing.T) {
	root := t.TempDir()
	for _, m := range []string{"rules_a", "rules_b", "rules_c"} {
		dir := filepath.Join(root, "modules", m)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(`{"versions": ["1.0.0"]}`), 0o644))
	}
	oldRegistry, oldLimit, oldVerbose := registryFlag, searchLimit, searchVerbose
	registryFlag, searchLimit, searchVerbose = root, 2, false
	defer func() { registryFlag, searchLimit, searchVerbose = oldRegistry, oldLimit, oldVerbose }()

	var out bytes.Buffer
	searchCmd.SetOut(&out)
	defer searchCmd.SetOut(os.Stdout)

	require.NoError(t, runSearch(searchCmd, []string{"rules"}))
	assert.Equal(t, "Found 3 module(s) matching \"rules\":\n\n  rules_a\n  rules_b\n"+
		"\nUse -v for version info, or 'bz mod info <module>' for details.\n"+
		"\nShowing 2 of 3 results. Use -n to see more.\n", out.String())
}

func TestSearchCmd_VerboseShowsLatestStable(t *testing.T) {
	root := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions:       []string{"1.10.0", "1.9.0", "37.0-rc3", "1.11.0"},
			YankedVersions: map[string]string{"1.11.0": "bad"},
		},
	})
	oldRegistry, oldLimit, oldVerbose := registryFlag, searchLimit, searchVerbose
	registryFlag, searchLimit, searchVerbose = root, 20, true
	defer func() { registryFlag, searchLimit, searchVerbose = oldRegistry, oldLimit, oldVerbose }()

	var out bytes.Buffer
	searchCmd.SetOut(&out)
	defer searchCmd.SetOut(os.Stdout)

	require.NoError(t, runSearch(searchCmd, []string{"rules_go"}))
	assert.Regexp(t, `rules_go\s+1\.10\.0\n`, out.String())
}

func TestSearchCmd_RegistryWithoutListingFails(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	oldRegistry, oldLimit, oldVerbose := registryFlag, searchLimit, searchVerbose
	registryFlag, searchLimit, searchVerbose = srv.URL, 20, false
	defer func() { registryFlag, searchLimit, searchVerbose = oldRegistry, oldLimit, oldVerbose }()
	var out bytes.Buffer
	searchCmd.SetOut(&out)
	defer searchCmd.SetOut(os.Stdout)

	err := runSearch(searchCmd, []string{"rules"})

	require.EqualError(t, err, "cannot search "+srv.URL+": it does not support module listing\n"+
		"note: bz searches by listing a registry's modules, which needs modules/index.json or a web server directory listing (Apache or nginx autoindex)\n"+
		"help: use `bz mod info <module>` if you know the module name, or search a registry or mirror that provides modules/index.json")
	assert.Empty(t, out.String(), "the reason is the error, not extra output")
}

func TestListingNotSupported_PointsAtTheBCRBrowser(t *testing.T) {
	err := listingNotSupported(registry.NewHTTPRegistry(registry.DefaultBCR))

	assert.EqualError(t, err, "cannot search https://bcr.bazel.build: it does not support module listing\n"+
		"note: bz searches by listing a registry's modules, which needs modules/index.json or a web server directory listing (Apache or nginx autoindex)\n"+
		"help: browse https://registry.bazel.build to find a module, then use `bz mod info <module>`; or search a mirror that provides modules/index.json")
}
