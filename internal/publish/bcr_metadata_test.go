package publish

import (
	"bytes"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const bcrTemplate = `{
    "homepage": "https://example.org",
    "maintainers": [{"github":"demo-org","github_user_id":7,"do_not_notify":true}],
    "repository": ["github:old/demo","github:new/demo"],
    "versions": [],
    "deprecated": "moved"
}`

func TestBCRMetadataRules(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{"versions":[]}`, `missing required field "homepage"`},
		{strings.Replace(bcrTemplate, `["github:old/demo","github:new/demo"]`, "[]", 1), "/repository: expected at least 1 item"},
		{strings.Replace(bcrTemplate, `"demo-org"`, `"@private-value"`, 1), "/maintainers/0/github: must match ^[-a-zA-Z0-9]*$"},
		{strings.Replace(bcrTemplate, "true", `"private-value"`, 1), "/maintainers/0/do_not_notify: expected boolean"},
		{strings.Replace(bcrTemplate, `"moved"`, "true", 1), "/deprecated: expected string"},
		{strings.Replace(bcrTemplate, `"github_user_id":7`, `"github_user_id":"7"`, 1), "/maintainers/0/github_user_id: expected integer"},
		{strings.Replace(bcrTemplate, `"homepage"`, `"z":1,"a":2,"homepage"`, 1), `unexpected field "a"`},
	} {
		err := checkBCRMetadata([]byte(tc.input))
		require.EqualError(t, err, "BCR schema: "+tc.want)
	}
}

func TestPlanBCRCatalog(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer root.Close()
	r := Release{Name: "demo", Version: "1.2", URL: "https://example.org/demo.tgz"}
	raw := releaseArchive(t, "MODULE.bazel", `module(name="demo")`)
	plan := func(template string) (CatalogPlan, error) {
		return PlanBCRCatalog(root, r, bytes.NewReader(raw), []byte(template))
	}

	// A personal catalogue can carry fields outside BCR's schema.
	const versions = "[\n        \"1.2\"\n    ]"
	private := strings.Replace(bcrTemplate, `"homepage"`, `"owner_team":"internal","homepage"`, 1)
	public, err := plan(bcrTemplate)
	require.NoError(t, err)
	require.Equal(t, strings.Replace(bcrTemplate, "[]", versions, 1), string(public.Metadata.After))

	checkRejected := func(template string) {
		t.Helper()
		got, err := plan(template)
		require.EqualError(t, err, `demo/metadata.json: BCR schema: unexpected field "owner_team"`)
		require.Empty(t, got)
	}
	checkRejected(private)
	_, err = root.Stat("modules")
	require.ErrorIs(t, err, fs.ErrNotExist)

	general, err := PlanCatalog(root, r, bytes.NewReader(raw), CatalogOptions{Order: BCROrder, Template: []byte(private)})
	require.NoError(t, err)
	require.Equal(t, strings.Replace(private, "[]", versions, 1), string(general.Metadata.After))
	require.NoError(t, root.MkdirAll("modules/demo", 0o755))
	require.NoError(t, root.WriteFile(catalogPath, []byte(private), 0o644))
	checkRejected(bcrTemplate)
	unchanged, err := root.ReadFile(catalogPath)
	require.NoError(t, err)
	require.Equal(t, private, string(unchanged))

	// A byte-identical retry must still check the target's schema.
	require.NoError(t, root.Mkdir("modules/demo/1.2", 0o755))
	for _, file := range general.Files {
		require.NoError(t, root.WriteFile(file.Path, file.Data, 0o644))
	}
	require.NoError(t, root.WriteFile(catalogPath, general.Metadata.After, 0o644))
	checkRejected("")
	require.NoError(t, root.WriteFile(catalogPath, public.Metadata.After, 0o644))
	got, err := plan("")
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestPlanBCRBackport(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer root.Close()
	require.NoError(t, root.MkdirAll("modules/demo", 0o755))
	before := strings.Replace(bcrTemplate, "[]", `["1.1.0","2"]`, 1)
	require.NoError(t, root.WriteFile(catalogPath, []byte(before), 0o644))
	r := Release{Name: "demo", Version: "1.01.1", URL: "https://example.org/demo.tgz"}
	raw := releaseArchive(t, "MODULE.bazel", `module(name="demo")`)
	got, err := PlanBCRCatalog(root, r, bytes.NewReader(raw), nil)
	require.NoError(t, err)
	require.Equal(t, strings.Replace(bcrTemplate, "[]", `["1.1.0","1.01.1","2"]`, 1), string(got.Metadata.After))
	require.NoError(t, got.CheckBase(root))
}

func TestBCRMaintainerIDs(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer root.Close()
	r := Release{Name: "demo", Version: "1.2", URL: "https://example.org/demo.tgz"}
	raw := releaseArchive(t, "MODULE.bazel", `module(name="demo")`)
	for _, id := range []string{"7.0", "7e0", "9223372036854775808"} {
		field := `"github_user_id":` + id
		template := strings.Replace(bcrTemplate, `"github_user_id":7`, field, 1)
		got, err := PlanBCRCatalog(root, r, bytes.NewReader(raw), []byte(template))
		require.NoError(t, err)
		require.Contains(t, string(got.Metadata.After), field)
	}
}
