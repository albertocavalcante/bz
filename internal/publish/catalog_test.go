package publish

import (
	"bytes"
	"crypto/sha256"
	"io/fs"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

const catalogPath = "modules/demo/metadata.json"

func TestPlanCatalog(t *testing.T) {
	const template = "{\n    \"homepage\": \"https://example.org\",\n    \"versions\": [],\n    \"yanked_versions\": {}\n}\n"
	const first = "{\n    \"homepage\": \"https://example.org\",\n    \"versions\": [\n        \"1.10\"\n    ],\n    \"yanked_versions\": {}\n}\n"
	const prefix = `{"repository":["old","new"],"maintainers":[{"name":"A","custom":true}],"versions":`
	const suffix = `,"yanked_versions":{"1.9":"bad"},"internal":{"versions":[1.0]},"deprecated":"moved"}`
	for _, tc := range []struct{ name, original, want string }{
		{"first release", "", first},
		{"backport", prefix + `["1.9","2"]` + suffix, prefix + `["1.9","1.10","2"]` + suffix},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			require.NoError(t, err)
			defer root.Close()
			require.NoError(t, root.MkdirAll("modules/demo", 0o755))
			if tc.original != "" {
				require.NoError(t, root.WriteFile(catalogPath, []byte(tc.original), 0o644))
			}
			release := Release{Name: "demo", Version: "1.10", URL: "https://example.org/demo.tgz"}
			raw := releaseArchive(t, "MODULE.bazel", `module(name="demo")`)
			opts := CatalogOptions{Order: BazelOrder, Template: []byte(template)}
			plan := func() CatalogPlan {
				got, err := PlanCatalog(root, release, bytes.NewReader(raw), opts)
				require.NoError(t, err)
				return got
			}
			got := plan()
			require.Equal(t, got, plan())
			require.Len(t, got.Files, 2)
			require.NotNil(t, got.Metadata)
			require.Equal(t, catalogPath, got.Metadata.Path)
			require.Equal(t, tc.want, string(got.Metadata.After))
			require.Equal(t, tc.original, string(got.Metadata.Before))
			require.Equal(t, sha256.Sum256([]byte(tc.original)), got.Metadata.BaseSHA256)
			require.NoError(t, got.CheckBase(root))
			_, err = root.Stat("modules/demo/1.10")
			require.ErrorIs(t, err, fs.ErrNotExist)
			// Even an unrelated byte change invalidates the reviewed baseline.
			changed := tc.original + " "
			if tc.original == "" {
				require.Nil(t, got.Metadata.Before)
				changed = `{"versions":[]}`
			}
			require.NoError(t, root.WriteFile(catalogPath, []byte(changed), 0o644))
			require.ErrorIs(t, got.CheckBase(root), ErrConflict)
			if tc.original != "" {
				require.NoError(t, root.Remove(catalogPath))
				require.ErrorIs(t, got.CheckBase(root), ErrConflict)
			}

			require.NoError(t, root.WriteFile(catalogPath, got.Metadata.After, 0o644))
			require.NoError(t, root.Mkdir("modules/demo/1.10", 0o755))
			for _, f := range got.Files {
				require.NoError(t, root.WriteFile(f.Path, f.Data, 0o644))
			}
			require.Equal(t, CatalogPlan{}, plan())
			require.Equal(t, template, string(opts.Template))
		})
	}
}

func TestCatalogRequiresAnEmptyModuleForTheFirstRelease(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer root.Close()
	r := Release{Name: "demo", Version: "2", URL: "https://example.org/demo.tgz"}
	raw := releaseArchive(t, "MODULE.bazel", `module(name="demo")`)
	opts := CatalogOptions{Order: BCROrder, Template: []byte(`{"versions":[]}`)}
	plan, err := PlanCatalog(root, r, bytes.NewReader(raw), opts)
	require.NoError(t, err)
	require.NoError(t, plan.CheckBase(root))
	require.NoError(t, root.MkdirAll("modules/demo/1", 0o755))
	require.ErrorIs(t, plan.CheckBase(root), ErrIncomplete)
	got, err := PlanCatalog(root, r, bytes.NewReader(raw), opts)
	require.EqualError(t, err, "incomplete registry entry: demo already has entries without metadata.json")
	require.Equal(t, CatalogPlan{}, got)
	require.NoError(t, root.Mkdir("modules/demo/2", 0o755))
	require.EqualError(t, plan.CheckBase(root), "registry version conflict: demo@2 is no longer vacant")
}

func TestPlanCatalogChecksLatestForBCROrder(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer root.Close()
	require.NoError(t, root.MkdirAll("modules/demo", 0o755))
	require.NoError(t, root.WriteFile(catalogPath, []byte(`{"versions":["1.1.0"]}`), 0o644))
	r := Release{Name: "demo", Version: "1.01.1", URL: "https://example.org/demo.tgz"}
	raw := releaseArchive(t, "MODULE.bazel", `module(name="demo")`)

	got, err := PlanCatalog(root, r, bytes.NewReader(raw), CatalogOptions{Order: BCROrder})
	require.EqualError(t, err, "demo/metadata.json: latest version differs: BCR selects 1.01.1, Bazel selects 1.1.0")
	require.Equal(t, CatalogPlan{}, got)
	got, err = PlanCatalog(root, r, bytes.NewReader(raw), CatalogOptions{Order: BazelOrder})
	require.NoError(t, err)
	require.Equal(t, `{"versions":["1.01.1","1.1.0"]}`, string(got.Metadata.After))
	require.NoError(t, got.CheckBase(root))
}

func TestCatalogRefusals(t *testing.T) {
	r := Release{Name: "demo", Version: "1.10", URL: "https://example.org/demo.tgz"}
	raw := releaseArchive(t, "MODULE.bazel", `module(name="demo")`)
	for _, tc := range []struct{ name, existing, template, want string }{
		{"no template", "", "", "demo/metadata.json: supply a template for the first release"},
		{"invented history", "", `{"versions":["1"]}`, "demo/metadata.json: a first-release template needs empty versions and no yanks"},
		{"invented yank", "", `{"versions":[],"yanked_versions":{"1":"bad"}}`, "demo/metadata.json: a first-release template needs empty versions and no yanks"},
		{"missing field", `{"homepage":"https://example.org"}`, "", "demo/metadata.json: expected a versions array"},
		{"duplicate", `{"versions":[],"vers\u0069ons":[]}`, "", `demo/metadata.json: duplicate key "versions"`},
		{"yanked", `{"versions":[],"yanked_versions":{"1.10+build":"bad"}}`, "", "version is yanked: demo@1.10"},
		{"alias", `{"versions":["1.10+build"]}`, "", `registry version conflict: demo@1.10 already listed as "1.10+build"`},
		{"listed alone", `{"versions":["1.10"]}`, "", "incomplete registry entry: demo@1.10 listed without version files"},
		{"unsorted", `{"versions":["2","1"]}`, "", "demo/metadata.json: versions out of order at \"1\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			require.NoError(t, err)
			defer root.Close()
			if tc.existing != "" {
				require.NoError(t, root.MkdirAll("modules/demo", 0o755))
				require.NoError(t, root.WriteFile(catalogPath, []byte(tc.existing), 0o644))
			}
			got, err := PlanCatalog(root, r, bytes.NewReader(raw), CatalogOptions{Template: []byte(tc.template), Order: BazelOrder})
			require.EqualError(t, err, tc.want)
			require.Equal(t, CatalogPlan{}, got)
			current, err := root.ReadFile(catalogPath)
			if tc.existing == "" {
				require.ErrorIs(t, err, fs.ErrNotExist)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.existing, string(current))
			}
		})
	}
}
