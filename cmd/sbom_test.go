package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/sbom"
)

func setupSBOMTest(t *testing.T, moduleContent string) string {
	t.Helper()

	tmpDir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(moduleContent),
		0o644,
	))

	t.Chdir(tmpDir)

	return tmpDir
}

// setupSBOMTestRegistry creates a file-based registry with module dependencies.
func setupSBOMTestRegistry(t *testing.T, tmpDir string, modules map[string]sbomModuleInfo) string {
	t.Helper()

	registryDir := filepath.Join(tmpDir, "registry")
	modulesDir := filepath.Join(registryDir, "modules")
	require.NoError(t, os.MkdirAll(modulesDir, 0o755))

	for name, info := range modules {
		moduleDir := filepath.Join(modulesDir, name)
		require.NoError(t, os.MkdirAll(moduleDir, 0o755))

		// Create metadata.json
		metadata := map[string]any{
			"versions": info.versions,
		}
		metadataBytes, err := json.Marshal(metadata)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(
			filepath.Join(moduleDir, "metadata.json"),
			metadataBytes,
			0o644,
		))

		// Create version directories with MODULE.bazel including dependencies
		for _, ver := range info.versions {
			verDir := filepath.Join(moduleDir, ver)
			require.NoError(t, os.MkdirAll(verDir, 0o755))

			// Build MODULE.bazel content with dependencies
			var content strings.Builder
			content.WriteString("module(name = \"" + name + "\", version = \"" + ver + "\")\n")
			if deps, ok := info.deps[ver]; ok {
				for _, dep := range deps {
					content.WriteString("bazel_dep(name = \"" + dep.name + "\", version = \"" + dep.version + "\")\n")
				}
			}
			require.NoError(t, os.WriteFile(
				filepath.Join(verDir, "MODULE.bazel"),
				[]byte(content.String()),
				0o644,
			))

			// Create source.json with download location
			sourceJSON := map[string]any{
				"url": "https://bcr.bazel.build/modules/" + name + "/" + ver + "/source.tar.gz",
			}
			sourceBytes, err := json.Marshal(sourceJSON)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(
				filepath.Join(verDir, "source.json"),
				sourceBytes,
				0o644,
			))
		}
	}

	return registryDir
}

type sbomModuleInfo struct {
	versions []string
	deps     map[string][]sbomDepInfo // version -> dependencies
}

type sbomDepInfo struct {
	name    string
	version string
}

func resetSBOMFlags() {
	sbomFormat = "spdx"
	sbomOutput = ""
	sbomIncludeTransitive = true
	cli.Global.Registry = ""
}

func TestSBOMCmd_SPDXFormat(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_python", version = "0.35.0")
`)

	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"rules_go": {
			versions: []string{"0.50.1"},
			deps:     map[string][]sbomDepInfo{},
		},
		"rules_python": {
			versions: []string{"0.35.0"},
			deps:     map[string][]sbomDepInfo{},
		},
	})

	resetSBOMFlags()
	sbomFormat = "spdx"

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })

	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)
	t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.NoError(t, err)

	var spdx sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(buf.Bytes(), &spdx))

	assert.Equal(t, "SPDX-2.3", spdx.SPDXVersion)
	assert.Equal(t, "CC0-1.0", spdx.DataLicense)
	assert.Equal(t, "SPDXRef-DOCUMENT", spdx.SPDXID)
	assert.Equal(t, "my_module", spdx.Name)

	// Should have packages for both dependencies
	assert.GreaterOrEqual(t, len(spdx.Packages), 2)

	// Find rules_go package
	var foundRulesGo, foundRulesPython bool
	for _, pkg := range spdx.Packages {
		if pkg.Name == "rules_go" {
			foundRulesGo = true
			assert.Equal(t, "0.50.1", pkg.VersionInfo)
			assert.Contains(t, pkg.SPDXID, "SPDXRef-Package-rules")
		}
		if pkg.Name == "rules_python" {
			foundRulesPython = true
			assert.Equal(t, "0.35.0", pkg.VersionInfo)
		}
	}
	assert.True(t, foundRulesGo, "should include rules_go package")
	assert.True(t, foundRulesPython, "should include rules_python package")
}

func TestSBOMCmd_CycloneDXFormat(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
bazel_dep(name = "rules_python", version = "0.35.0")
`)

	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"rules_go": {
			versions: []string{"0.50.1"},
			deps:     map[string][]sbomDepInfo{},
		},
		"rules_python": {
			versions: []string{"0.35.0"},
			deps:     map[string][]sbomDepInfo{},
		},
	})

	resetSBOMFlags()
	sbomFormat = "cyclonedx"

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })

	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)
	t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.NoError(t, err)

	var cdx sbom.CycloneDXBOM
	require.NoError(t, json.Unmarshal(buf.Bytes(), &cdx))

	assert.Equal(t, "CycloneDX", cdx.BOMFormat)
	assert.Equal(t, "1.4", cdx.SpecVersion)
	assert.Equal(t, 1, cdx.Version)

	// Should have components for both dependencies
	assert.GreaterOrEqual(t, len(cdx.Components), 2)

	// Find rules_go component
	var foundRulesGo, foundRulesPython bool
	for _, comp := range cdx.Components {
		if comp.Name == "rules_go" {
			foundRulesGo = true
			assert.Equal(t, "0.50.1", comp.Version)
			assert.Equal(t, "library", comp.Type)
		}
		if comp.Name == "rules_python" {
			foundRulesPython = true
			assert.Equal(t, "0.35.0", comp.Version)
		}
	}
	assert.True(t, foundRulesGo, "should include rules_go component")
	assert.True(t, foundRulesPython, "should include rules_python component")
}

func TestSBOMCmd_IncludeTransitiveDeps(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)

	// rules_go depends on platforms
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"rules_go": {
			versions: []string{"0.50.1"},
			deps: map[string][]sbomDepInfo{
				"0.50.1": {{name: "platforms", version: "0.0.10"}},
			},
		},
		"platforms": {
			versions: []string{"0.0.10"},
			deps:     map[string][]sbomDepInfo{},
		},
	})

	resetSBOMFlags()
	sbomFormat = "spdx"
	sbomIncludeTransitive = true

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })

	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)
	t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.NoError(t, err)

	var spdx sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(buf.Bytes(), &spdx))

	// Should include both direct and transitive deps
	var foundPlatforms bool
	for _, pkg := range spdx.Packages {
		if pkg.Name == "platforms" {
			foundPlatforms = true
			assert.Equal(t, "0.0.10", pkg.VersionInfo)
		}
	}
	assert.True(t, foundPlatforms, "should include transitive dependency 'platforms'")
}

func TestSBOMCmd_ExcludeTransitiveDeps(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)

	// rules_go depends on platforms
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"rules_go": {
			versions: []string{"0.50.1"},
			deps: map[string][]sbomDepInfo{
				"0.50.1": {{name: "platforms", version: "0.0.10"}},
			},
		},
		"platforms": {
			versions: []string{"0.0.10"},
			deps:     map[string][]sbomDepInfo{},
		},
	})

	resetSBOMFlags()
	sbomFormat = "spdx"
	sbomIncludeTransitive = false

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })

	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)
	t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.NoError(t, err)

	var spdx sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(buf.Bytes(), &spdx))

	// Should only include direct deps, not transitive
	var foundRulesGo, foundPlatforms bool
	for _, pkg := range spdx.Packages {
		if pkg.Name == "rules_go" {
			foundRulesGo = true
		}
		if pkg.Name == "platforms" {
			foundPlatforms = true
		}
	}
	assert.True(t, foundRulesGo, "should include direct dependency 'rules_go'")
	assert.False(t, foundPlatforms, "should NOT include transitive dependency 'platforms' when --include-transitive=false")
}

func TestSBOMCmd_OutputToFile(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)

	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"rules_go": {
			versions: []string{"0.50.1"},
			deps:     map[string][]sbomDepInfo{},
		},
	})

	resetSBOMFlags()
	sbomFormat = "spdx"
	outputFile := filepath.Join(tmpDir, "sbom.json")
	sbomOutput = outputFile

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })

	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)
	t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.NoError(t, err)

	// Verify file was created
	content, err := os.ReadFile(outputFile)
	require.NoError(t, err)

	var spdx sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(content, &spdx))
	assert.Equal(t, "SPDX-2.3", spdx.SPDXVersion)
}

func TestSBOMCmd_InvalidFormat(t *testing.T) {
	setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)

	resetSBOMFlags()
	sbomFormat = "invalid"

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "format")
}

func TestSBOMCmd_NoModuleFile(t *testing.T) {
	tmpDir := t.TempDir()

	t.Chdir(tmpDir)

	resetSBOMFlags()

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "MODULE.bazel")
}

func TestSBOMCmd_NoDeps(t *testing.T) {
	setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")
`)

	resetSBOMFlags()
	sbomFormat = "spdx"

	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)
	t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.NoError(t, err)

	var spdx sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(buf.Bytes(), &spdx))

	// Should still have valid SPDX document with just the root module
	assert.Equal(t, "SPDX-2.3", spdx.SPDXVersion)
	assert.Equal(t, "my_module", spdx.Name)
	// Packages array may be empty or have just the root
}

func TestSBOMCmd_CycloneDXHasPURL(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)

	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"rules_go": {
			versions: []string{"0.50.1"},
			deps:     map[string][]sbomDepInfo{},
		},
	})

	server := httptest.NewServer(http.FileServer(http.Dir(registryDir)))
	t.Cleanup(server.Close)

	resetSBOMFlags()
	sbomFormat = "cyclonedx"
	cli.Global.Registry = server.URL
	t.Cleanup(func() { cli.Global.Registry = ""; sbomCmd.SetOut(os.Stdout) })
	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)

	require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}))

	var cdx sbom.CycloneDXBOM
	require.NoError(t, json.Unmarshal(buf.Bytes(), &cdx))
	require.Len(t, cdx.Components, 1)
	assert.Equal(t, "pkg:bazel/rules_go@0.50.1?repository_url=http:%2F%2F"+strings.TrimPrefix(server.URL, "http://"), cdx.Components[0].PURL)
}

func TestSBOMCmd_DeepTransitiveDeps(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "mod_a", version = "1.0.0")
`)

	// mod_a -> mod_b -> mod_c (deep transitive)
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"mod_a": {
			versions: []string{"1.0.0"},
			deps: map[string][]sbomDepInfo{
				"1.0.0": {{name: "mod_b", version: "1.0.0"}},
			},
		},
		"mod_b": {
			versions: []string{"1.0.0"},
			deps: map[string][]sbomDepInfo{
				"1.0.0": {{name: "mod_c", version: "1.0.0"}},
			},
		},
		"mod_c": {
			versions: []string{"1.0.0"},
			deps:     map[string][]sbomDepInfo{},
		},
	})

	resetSBOMFlags()
	sbomFormat = "spdx"
	sbomIncludeTransitive = true

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })

	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)
	t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.NoError(t, err)

	var spdx sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(buf.Bytes(), &spdx))

	// Should include all levels of transitive deps
	var foundA, foundB, foundC bool
	for _, pkg := range spdx.Packages {
		switch pkg.Name {
		case "mod_a":
			foundA = true
		case "mod_b":
			foundB = true
		case "mod_c":
			foundC = true
		}
	}
	assert.True(t, foundA, "should include mod_a")
	assert.True(t, foundB, "should include mod_b (transitive)")
	assert.True(t, foundC, "should include mod_c (deep transitive)")
}

func TestSBOMCmd_CycloneDXHasMetadata(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)

	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"rules_go": {
			versions: []string{"0.50.1"},
			deps:     map[string][]sbomDepInfo{},
		},
	})

	resetSBOMFlags()
	sbomFormat = "cyclonedx"

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })

	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)
	t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.NoError(t, err)

	var cdx sbom.CycloneDXBOM
	require.NoError(t, json.Unmarshal(buf.Bytes(), &cdx))

	// Should have metadata with tool info
	require.NotNil(t, cdx.Metadata)
	require.NotEmpty(t, cdx.Metadata.Tools)
	assert.Equal(t, "bz", cdx.Metadata.Tools[0].Name)

	// Should have root component in metadata
	require.NotNil(t, cdx.Metadata.Component)
	assert.Equal(t, "my_module", cdx.Metadata.Component.Name)
	assert.Equal(t, "1.0.0", cdx.Metadata.Component.Version)
}

func TestSBOMCmd_SPDXHasCreationInfo(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "")
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "rules_go", version = "0.50.1")
`)

	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"rules_go": {
			versions: []string{"0.50.1"},
			deps:     map[string][]sbomDepInfo{},
		},
	})

	resetSBOMFlags()
	sbomFormat = "spdx"

	oldRegistry := cli.Global.Registry
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global.Registry = oldRegistry })

	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)
	t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })

	err := sbomCmd.RunE(sbomCmd, []string{})
	require.NoError(t, err)

	var spdx sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(buf.Bytes(), &spdx))

	created, err := time.Parse(time.RFC3339, spdx.CreationInfo.Created)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), created, time.Minute, "created defaults to the current time")
	assert.NotEmpty(t, spdx.CreationInfo.Creators)

	// Should have tool creator
	var foundToolCreator bool
	for _, creator := range spdx.CreationInfo.Creators {
		if creator == "Tool: bz" {
			foundToolCreator = true
		}
	}
	assert.True(t, foundToolCreator, "should have 'Tool: bz' in creators")
}

func TestSBOMCmd_Reproducible(t *testing.T) {
	tests := []struct {
		name, format, epoch string
		timeField           string // JSON path of the creation time
		wantTime            any
	}{
		{"spdx with SOURCE_DATE_EPOCH", "spdx", "1767225600", "creationInfo.created", "2026-01-01T00:00:00Z"},
		{"cyclonedx with SOURCE_DATE_EPOCH", "cyclonedx", "1767225600", "metadata.timestamp", "2026-01-01T00:00:00Z"},
		{"cyclonedx without SOURCE_DATE_EPOCH", "cyclonedx", "", "metadata.timestamp", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "mod_a", version = "1.0.0")
bazel_dep(name = "mod_b", version = "1.0.0")
bazel_dep(name = "mod_c", version = "1.0.0")
bazel_dep(name = "mod_d", version = "1.0.0")
`)
			modules := map[string]sbomModuleInfo{}
			for _, name := range []string{"mod_a", "mod_b", "mod_c", "mod_d"} {
				modules[name] = sbomModuleInfo{versions: []string{"1.0.0"}}
			}
			registryDir := setupSBOMTestRegistry(t, tmpDir, modules)
			t.Setenv("SOURCE_DATE_EPOCH", tt.epoch)
			t.Cleanup(func() { cli.Global.Registry = ""; sbomCmd.SetOut(os.Stdout) })

			run := func(output string) []byte {
				resetSBOMFlags()
				sbomFormat = tt.format
				sbomOutput = output
				cli.Global.Registry = registryDir
				var buf bytes.Buffer
				sbomCmd.SetOut(&buf)
				require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}))
				return buf.Bytes()
			}

			first := run("")
			for range 4 {
				require.Equal(t, string(first), string(run("")))
			}
			outFile := filepath.Join(tmpDir, "sbom.json")
			run(outFile)
			written, err := os.ReadFile(outFile)
			require.NoError(t, err)
			assert.Equal(t, string(first), string(written), "--output must write the same bytes as stdout")

			var doc map[string]any
			require.NoError(t, json.Unmarshal(first, &doc))
			parent, field, _ := strings.Cut(tt.timeField, ".")
			assert.Equal(t, tt.wantTime, doc[parent].(map[string]any)[field])
			assert.NotContains(t, doc, "serialNumber")
		})
	}
}

func TestSBOMCmd_InvalidSourceDateEpoch(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")
`)
	outFile := filepath.Join(tmpDir, "sbom.json")
	require.NoError(t, os.WriteFile(outFile, []byte("previous"), 0o644))
	t.Setenv("SOURCE_DATE_EPOCH", "2026-01-01")

	resetSBOMFlags()
	sbomOutput = outFile
	err := sbomCmd.RunE(sbomCmd, []string{})

	require.EqualError(t, err, `invalid SOURCE_DATE_EPOCH "2026-01-01": want an integer number of seconds since 1970-01-01T00:00:00Z `+
		`from -62167219200 to 253402300799 (years 0000 to 9999)`+
		"\nhelp: set it to a commit time, for example SOURCE_DATE_EPOCH=$(git log -1 --format=%ct), or unset it")
	content, err := os.ReadFile(outFile)
	require.NoError(t, err)
	assert.Equal(t, "previous", string(content))
}

func TestSBOMCmd_SPDXValid(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "a_b", version = "1.0")
bazel_dep(name = "a-b", version = "1.0")
bazel_dep(name = "c", version = "1.0+b.1")
bazel_dep(name = "over")
local_path_override(module_name = "over", path = "third_party/over")
`)
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"a_b": {versions: []string{"1.0"}},
		"a-b": {versions: []string{"1.0"}},
		"c":   {versions: []string{"1.0+b.1"}},
	})
	t.Setenv("SOURCE_DATE_EPOCH", "1767225600")
	resetSBOMFlags()
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global.Registry = ""; sbomCmd.SetOut(os.Stdout) })
	var buf bytes.Buffer
	sbomCmd.SetOut(&buf)

	require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}))

	assert.NotContains(t, buf.String(), registryDir, "a local registry path must not leak into the SBOM")
	var doc sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
	ids := map[string]string{} // SPDXID -> name@version
	var purls []string
	locations := make([]string, 0, len(doc.Packages))
	for _, pkg := range doc.Packages {
		key := pkg.Name + "@" + pkg.VersionInfo
		require.NotContains(t, ids, pkg.SPDXID, "duplicate SPDXID for %s and %s", key, ids[pkg.SPDXID])
		ids[pkg.SPDXID] = key
		for _, ref := range pkg.ExternalRefs {
			purls = append(purls, ref.ReferenceLocator)
		}
		locations = append(locations, pkg.DownloadLocation)
	}
	assert.Empty(t, purls, "a file registry gives no purl")
	assert.Equal(t, []string{"NOASSERTION", "NOASSERTION", "NOASSERTION", "NOASSERTION", "NOASSERTION"}, locations)

	ids["SPDXRef-DOCUMENT"] = "DOCUMENT"
	ids["NOASSERTION"] = "NOASSERTION"
	rels := make([]string, 0, len(doc.Relationships))
	for _, r := range doc.Relationships {
		rels = append(rels, ids[r.SPDXElementID]+" "+r.RelationshipType+" "+ids[r.RelatedSPDXElement])
	}
	assert.Equal(t, []string{
		"DOCUMENT DESCRIBES my_module@1.0.0",
		"my_module@1.0.0 DEPENDS_ON a-b@1.0",
		"my_module@1.0.0 DEPENDS_ON a_b@1.0",
		"my_module@1.0.0 DEPENDS_ON c@1.0+b.1",
		"my_module@1.0.0 DEPENDS_ON over@",
		"over@ DEPENDS_ON NOASSERTION",
	}, rels)
}

func TestSBOMCmd_OverridesAndUnknownEdges(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "lib", version = "1.0")
bazel_dep(name = "gitmod", version = "2.0")
git_override(module_name = "gitmod", remote = "https://example.com/gitmod.git", commit = "0123abcd")
`)
	// The registry also serves the overridden gitmod and an old my_module,
	// each with a dependency, to show that neither is fetched.
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"lib": {versions: []string{"1.0"}, deps: map[string][]sbomDepInfo{
			"1.0": {{name: "nothere", version: "9.9"}, {name: "my_module", version: "0.9"}},
		}},
		"gitmod":    {versions: []string{"2.0"}, deps: map[string][]sbomDepInfo{"2.0": {{name: "fromgit", version: "1.0"}}}},
		"my_module": {versions: []string{"0.9"}, deps: map[string][]sbomDepInfo{"0.9": {{name: "fromold", version: "1.0"}}}},
		"fromgit":   {versions: []string{"1.0"}},
		"fromold":   {versions: []string{"1.0"}},
	})
	t.Setenv("SOURCE_DATE_EPOCH", "1767225600")
	t.Cleanup(func() { resetSBOMFlags(); sbomCmd.SetOut(os.Stdout) })

	run := func(format string) []byte {
		resetSBOMFlags()
		sbomFormat = format
		cli.Global.Registry = registryDir
		var buf bytes.Buffer
		sbomCmd.SetOut(&buf)
		require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}))
		return buf.Bytes()
	}

	var doc sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(run("spdx"), &doc))
	names := map[string]string{"SPDXRef-DOCUMENT": "DOCUMENT", "NOASSERTION": "NOASSERTION"}
	packages := make([]string, 0, len(doc.Packages))
	rels := make([]string, 0, len(doc.Relationships))
	for _, pkg := range doc.Packages {
		names[pkg.SPDXID] = pkg.Name + "@" + pkg.VersionInfo
		packages = append(packages, names[pkg.SPDXID])
	}
	for _, r := range doc.Relationships {
		rels = append(rels, names[r.SPDXElementID]+" "+r.RelationshipType+" "+names[r.RelatedSPDXElement])
	}
	assert.Equal(t, []string{"my_module@1.0.0", "gitmod@", "lib@1.0", "nothere@9.9"}, packages)
	assert.Equal(t, []string{
		"DOCUMENT DESCRIBES my_module@1.0.0",
		"my_module@1.0.0 DEPENDS_ON gitmod@",
		"my_module@1.0.0 DEPENDS_ON lib@1.0",
		"gitmod@ DEPENDS_ON NOASSERTION",
		"lib@1.0 DEPENDS_ON my_module@1.0.0",
		"lib@1.0 DEPENDS_ON nothere@9.9",
		"nothere@9.9 DEPENDS_ON NOASSERTION",
	}, rels)

	var cdx sbom.CycloneDXBOM
	require.NoError(t, json.Unmarshal(run("cyclonedx"), &cdx))
	refs := make([]string, 0, len(cdx.Dependencies))
	for _, d := range cdx.Dependencies {
		refs = append(refs, d.Ref)
	}
	assert.Equal(t, []string{"my_module@1.0.0", "lib@1.0"}, refs, "no entry for modules whose edges are unknown")
}
