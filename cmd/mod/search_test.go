package mod

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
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

func TestSearchCmd_Limit(t *testing.T) {
	root := t.TempDir()
	for i := range 21 {
		dir := filepath.Join(root, "modules", fmt.Sprintf("rules_%02d", i))
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(`{"versions": ["1.0.0"]}`), 0o644))
	}
	names := func(n int) string {
		var sb strings.Builder
		for i := range n {
			fmt.Fprintf(&sb, "  rules_%02d\n", i)
		}
		return sb.String()
	}
	const head = "Found 21 module(s) matching \"rules\":\n\n"
	const details = "\nUse --details for versions and homepages, or 'bz mod info <module>'.\n"
	note := func(n int) string {
		return fmt.Sprintf("\nnote: showing %d of 21 results\nhelp: pass --limit=0 to list all\n", n)
	}
	tests := []struct {
		name  string
		limit int
		want  string
	}{
		{"default", 20, head + names(20) + details + note(20)},
		{"1", 1, head + names(1) + details + note(1)},
		{"0 lists all", 0, head + names(21) + details},
		{"exactly all", 21, head + names(21) + details},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldRegistry, oldLimit, oldDetails := cli.Global.Registry, searchLimit, searchDetails
			cli.Global.Registry, searchLimit, searchDetails = root, tt.limit, false
			defer func() { cli.Global.Registry, searchLimit, searchDetails = oldRegistry, oldLimit, oldDetails }()
			var out bytes.Buffer
			searchCmd.SetOut(&out)
			defer searchCmd.SetOut(os.Stdout)

			require.NoError(t, runSearch(searchCmd, []string{"rules"}))
			assert.Equal(t, tt.want, out.String())
		})
	}
}

func TestSearchCmd_DetailsShowsLatestStable(t *testing.T) {
	root := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions:       []string{"1.10.0", "1.9.0", "37.0-rc3", "1.11.0"},
			YankedVersions: map[string]string{"1.11.0": "bad"},
		},
	})
	oldRegistry, oldLimit, oldDetails := cli.Global.Registry, searchLimit, searchDetails
	cli.Global.Registry, searchLimit, searchDetails = root, 20, true
	defer func() { cli.Global.Registry, searchLimit, searchDetails = oldRegistry, oldLimit, oldDetails }()

	var out bytes.Buffer
	searchCmd.SetOut(&out)
	defer searchCmd.SetOut(os.Stdout)

	require.NoError(t, runSearch(searchCmd, []string{"rules_go"}))
	assert.Regexp(t, `rules_go\s+1\.10\.0\n`, out.String())
}

func TestSearchCmd_RegistryWithoutListingFails(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	oldRegistry, oldLimit, oldDetails := cli.Global.Registry, searchLimit, searchDetails
	cli.Global.Registry, searchLimit, searchDetails = srv.URL, 20, false
	defer func() { cli.Global.Registry, searchLimit, searchDetails = oldRegistry, oldLimit, oldDetails }()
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

type namedRegistry struct {
	registry.Registry
	name, kind string
}

func (n namedRegistry) String() string { return n.name }
func (n namedRegistry) Type() string   { return n.kind }

func TestListingNotSupported_HidesCredentialsAndEscapes(t *testing.T) {
	const note = "\nnote: bz searches by listing a registry's modules, which needs modules/index.json or a web server directory listing (Apache or nginx autoindex)\n" +
		"help: use `bz mod info <module>` if you know the module name, or search a registry or mirror that provides modules/index.json"
	tests := []struct{ name, registry, shown string }{
		{"credentials", "https://user:s3cret@example.com/reg", "https://xxxxx@example.com/reg"},
		{"control characters", "https://example.com/reg\x1b[2J", `https://example.com/reg%1B[2J`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := listingNotSupported(namedRegistry{name: tt.registry, kind: registry.TypeHTTPS})

			assert.EqualError(t, err, "cannot search "+tt.shown+": it does not support module listing"+note)
		})
	}
}

func runSearchAgainst(t *testing.T, registryURL string, args ...string) (string, error) {
	t.Helper()
	oldRegistry, oldLimit, oldDetails, oldFormat := cli.Global.Registry, searchLimit, searchDetails, searchFormat
	cli.Global.Registry, searchLimit, searchDetails, searchFormat = registryURL, 20, false, "text"
	t.Cleanup(func() {
		cli.Global.Registry, searchLimit, searchDetails, searchFormat = oldRegistry, oldLimit, oldDetails, oldFormat
	})
	var out bytes.Buffer
	searchCmd.SetOut(&out)
	t.Cleanup(func() { searchCmd.SetOut(os.Stdout) })
	err := runSearch(searchCmd, args)
	return out.String(), err
}

func TestSearchCmd_NoMatchesExitsZero(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "modules", "rules_go"), 0o755))

	out, err := runSearchAgainst(t, root, "zzz_nothing")

	require.NoError(t, err)
	assert.Equal(t, "No modules found matching \"zzz_nothing\"\n", out)
}

func TestSearchCmd_RegistryWithoutModulesDirectoryNamesIt(t *testing.T) {
	root := t.TempDir()

	_, err := runSearchAgainst(t, root, "rules")

	require.EqualError(t, err, "cannot search file://"+root+": it has no modules directory\n"+
		"help: point --registry at a registry root, the directory that contains modules/")
}

func TestSearchCmd_UnreachableRegistryIsNotCalledUnlisted(t *testing.T) {
	url := testutil.RefusingURL(t)

	_, err := runSearchAgainst(t, url, "rules")

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "does not support module listing")
	assert.True(t, strings.HasPrefix(err.Error(), "search failed: fetch "+url+"/modules/index.json: "), err.Error())
}

func TestSearchCmd_OfflineIsNotCalledUnlisted(t *testing.T) {
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)
	t.Chdir(t.TempDir())
	t.Setenv("BZ_OFFLINE", "1")

	_, err := runSearchAgainst(t, "", "rules")

	var netErr *registry.NetworkError
	require.ErrorAs(t, err, &netErr)
	assert.NotContains(t, err.Error(), "cannot search", "the offline error is not the unlisted-registry diagnostic")
	assert.Contains(t, netErr.Operation, "offline mode")
}

// The homepage is cut to 50 runes before it is escaped, so an escape near the
// cut is kept whole.
func TestSearchCmd_DetailsEscapesTheHomepage(t *testing.T) {
	long := "https://h.example/" + strings.Repeat("a", 28)
	tests := []struct {
		name, homepage, want string
	}{
		{"short", `https://h.example/\u001b[2J\u202e`, `https://h.example/\x1b[2J\u202e`},
		{"escape at the cut", long + `\u001b[2Jzzzzzz`, long + `\x1b...`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "modules", "rules_go")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "metadata.json"),
				[]byte(`{"versions": ["1.0.0"], "homepage": "`+tt.homepage+`"}`), 0o644))
			oldRegistry, oldLimit, oldDetails := cli.Global.Registry, searchLimit, searchDetails
			cli.Global.Registry, searchLimit, searchDetails = root, 20, true
			defer func() { cli.Global.Registry, searchLimit, searchDetails = oldRegistry, oldLimit, oldDetails }()

			var out bytes.Buffer
			searchCmd.SetOut(&out)
			defer searchCmd.SetOut(os.Stdout)

			require.NoError(t, runSearch(searchCmd, []string{"rules_go"}))
			assert.Contains(t, out.String(), "1.0.0  "+tt.want+"\n")
		})
	}
}

func TestSearchCmd_LocalRegistryPathIsShownAsAPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "C#", "reg?x")
	require.NoError(t, os.MkdirAll(root, 0o755))

	_, err := runSearchAgainst(t, root, "rules")

	require.EqualError(t, err, "cannot search file://"+root+": it has no modules directory\n"+
		"help: point --registry at a registry root, the directory that contains modules/")
}

// searchJSON runs search with --format=json against a file registry.
func searchJSON(t *testing.T, root string, limit int, details bool, query string) string {
	t.Helper()
	oldRegistry, oldLimit, oldDetails, oldFormat := cli.Global.Registry, searchLimit, searchDetails, searchFormat
	cli.Global.Registry, searchLimit, searchDetails, searchFormat = root, limit, details, "json"
	t.Cleanup(func() {
		cli.Global.Registry, searchLimit, searchDetails, searchFormat = oldRegistry, oldLimit, oldDetails, oldFormat
	})
	var out bytes.Buffer
	searchCmd.SetOut(&out)
	t.Cleanup(func() { searchCmd.SetOut(os.Stdout) })
	require.NoError(t, runSearch(searchCmd, []string{query}))
	return out.String()
}

func TestSearchCmd_JSONTruncated(t *testing.T) {
	root := t.TempDir()
	for _, m := range []string{"rules_a", "rules_b", "rules_c"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, "modules", m), 0o755))
	}
	assert.Equal(t, `{
  "query": "rules",
  "total": 3,
  "truncated": true,
  "results": [
    {
      "name": "rules_a"
    },
    {
      "name": "rules_b"
    }
  ]
}
`, searchJSON(t, root, 2, false, "rules"))
}

func TestSearchCmd_JSONNoMatch(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "modules", "rules_go"), 0o755))
	assert.Equal(t, `{
  "query": "zzz_nothing",
  "total": 0,
  "truncated": false,
  "results": []
}
`, searchJSON(t, root, 20, false, "zzz_nothing"))
}

// With --details each result adds the latest version and homepage, escaped, or the
// error that prevented reading them.
func TestSearchCmd_JSONDetails(t *testing.T) {
	root := t.TempDir()
	for name, metadata := range map[string]string{
		"rules_a": `{"versions": ["1.0.0", "1.1.0"], "homepage": "https://h.example/\u202e"}`,
		"rules_b": `not json`,
	} {
		dir := filepath.Join(root, "modules", name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(metadata), 0o644))
	}
	assert.Equal(t, `{
  "query": "rules",
  "total": 2,
  "truncated": false,
  "results": [
    {
      "name": "rules_a",
      "latest_version": "1.1.0",
      "homepage": "https://h.example/\u202e"
    },
    {
      "name": "rules_b",
      "error": "fetch metadata: parse metadata: invalid character 'o' in literal null (expecting 'u')"
    }
  ]
}
`, searchJSON(t, root, 20, true, "rules"))
}
