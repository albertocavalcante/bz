package module

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToSummary(t *testing.T) {
	t.Parallel()
	f, err := LoadContent("MODULE.bazel", []byte(`module(name = "demo", version = "1.2.3")

bazel_dep(name = "rules_go", version = "0.50.0", dev_dependency = True)
bazel_dep(name = "gazelle", version = "0.38.0")

go = use_extension("@rules_go//go:extensions.bzl", "go", dev_dependency = True, isolate = True)

single_version_override(module_name = "single_mod", version = "2.0.0", registry = "https://r.example")
single_version_override(module_name = "registry_mod", registry = "https://r.example")
multiple_version_override(module_name = "multi_mod", versions = ["1.0.0", "2.0.0"], registry = "https://m.example")
git_override(module_name = "git_mod", remote = "https://g.example/a.git", commit = "1234567890abcdef")
git_override(module_name = "tag_mod", remote = "https://g.example/b.git", tag = "v1")
git_override(module_name = "branch_mod", remote = "https://g.example/c.git", branch = "main")
archive_override(module_name = "archive_mod", urls = ["https://example.com/a.tar.gz", "https://mirror.example/a.tar.gz"])
local_path_override(module_name = "local_mod", path = "../local_mod")
`))
	require.NoError(t, err)

	assert.Equal(t, Summary{
		Name:    "demo",
		Version: "1.2.3",
		Deps: []Dep{
			{Name: "rules_go", Version: "0.50.0", Dev: true},
			{Name: "gazelle", Version: "0.38.0"},
		},
		Extensions: []Extension{
			{Name: "go", File: "@rules_go//go:extensions.bzl", DevDependency: true, Isolate: true},
		},
		Overrides: []Override{
			{Type: "single_version", Module: "single_mod", Detail: "2.0.0", Pins: true, Registry: "https://r.example", Line: 8, Column: 1},
			{Type: "single_version", Module: "registry_mod", Registry: "https://r.example", Line: 9, Column: 1},
			{Type: "multiple_version", Module: "multi_mod", Detail: "1.0.0, 2.0.0", Registry: "https://m.example", Line: 10, Column: 1},
			{Type: "git", Module: "git_mod", Detail: "1234567890ab", Line: 11, Column: 1},
			{Type: "git", Module: "tag_mod", Detail: "v1", Line: 12, Column: 1},
			{Type: "git", Module: "branch_mod", Detail: "main", Line: 13, Column: 1},
			{Type: "archive", Module: "archive_mod", Detail: "https://example.com/a.tar.gz", Line: 14, Column: 1},
			{Type: "local_path", Module: "local_mod", Detail: "../local_mod", Line: 15, Column: 1},
		},
	}, f.ToSummary())
}

// Text-first override versions load, show in the summary and take part in
// lookups, which label.Version could not do.
func TestOverridesWithTextFirstVersions(t *testing.T) {
	t.Parallel()
	f, err := LoadContent("MODULE.bazel", []byte(`module(name = "m")
bazel_dep(name = "a")
bazel_dep(name = "b")
single_version_override(module_name = "a", version = "snapshot")
multiple_version_override(module_name = "b", versions = ["1.0", "snapshot", "2.0.0-rc1"])
`))
	require.NoError(t, err)
	byModule := map[string]Override{}
	for _, ov := range f.ToSummary().Overrides {
		byModule[ov.Module] = ov
	}
	assert.Equal(t, "snapshot", byModule["a"].Detail)
	assert.Equal(t, "1.0, snapshot, 2.0.0-rc1", byModule["b"].Detail)

	ov, ok := f.VersionOverride("a")
	require.True(t, ok)
	assert.True(t, ov.Pins)
	version, lookup := ov.LookupVersion("")
	assert.Equal(t, "snapshot", version)
	assert.True(t, lookup)
}

// The displayed pin is the normalized version: build metadata is dropped, as
// Bazel ignores it when comparing versions.
func TestPinnedOverrideDetailDropsBuildMetadata(t *testing.T) {
	t.Parallel()
	f, err := LoadContent("MODULE.bazel", []byte(`module(name = "m")
bazel_dep(name = "a")
single_version_override(module_name = "a", version = "1.0+y")
`))
	require.NoError(t, err)
	ov, ok := f.VersionOverride("a")
	require.True(t, ok)
	assert.True(t, ov.Pins)
	assert.Equal(t, "1.0", ov.Detail)
}
