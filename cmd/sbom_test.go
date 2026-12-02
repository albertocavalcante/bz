package cmd

import (
	"bytes"
	"cmp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cachepath"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/resolve"
	"github.com/albertocavalcante/bz/internal/sbom"
	"github.com/albertocavalcante/bz/internal/testutil"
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
	sbomAllowYanked = nil
	sbomFormat = "spdx"
	sbomOutput = ""
	sbomIncludeTransitive = true
	sbomIncludeDev = false
	sbomBazelVersion = ""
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
	over := filepath.Join(tmpDir, "third_party", "over")
	require.NoError(t, os.MkdirAll(over, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(over, "MODULE.bazel"), []byte(`module(name = "over")`+"\n"), 0o644))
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
	assert.Equal(t, []string{
		"NOASSERTION",
		"https://bcr.bazel.build/modules/a-b/1.0/source.tar.gz",
		"https://bcr.bazel.build/modules/a_b/1.0/source.tar.gz",
		"https://bcr.bazel.build/modules/c/1.0+b.1/source.tar.gz",
		"NOASSERTION",
	}, locations, "the root and the local_path_override have no download location")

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
	}, rels)
}

// spdxSummary lists each package as "name@version downloadLocation" and each
// relationship as "from TYPE to", with packages named by name@version.
func spdxSummary(t *testing.T, out []byte) (packages, relationships []string) {
	t.Helper()
	var doc sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(out, &doc))
	names := map[string]string{"SPDXRef-DOCUMENT": "DOCUMENT", "NOASSERTION": "NOASSERTION"}
	for _, pkg := range doc.Packages {
		names[pkg.SPDXID] = pkg.Name + "@" + pkg.VersionInfo
		packages = append(packages, names[pkg.SPDXID]+" "+pkg.DownloadLocation)
	}
	for _, r := range doc.Relationships {
		relationships = append(relationships, names[r.SPDXElementID]+" "+r.RelationshipType+" "+names[r.RelatedSPDXElement])
	}
	return packages, relationships
}

func resolvedSetRegistry(t *testing.T, tmpDir string) string {
	t.Helper()
	return setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"rules_x": {versions: []string{"1.0.0"}, deps: map[string][]sbomDepInfo{
			"1.0.0": {{name: "base", version: "1.0"}, {name: "lib_y", version: "1.5.0"}},
		}},
		"lib_y": {versions: []string{"1.5.0", "2.0.0"}, deps: map[string][]sbomDepInfo{
			"1.5.0": {{name: "base", version: "1.0"}},
			"2.0.0": {{name: "base", version: "1.1"}},
		}},
		"base":    {versions: []string{"1.0", "1.1"}},
		"devtool": {versions: []string{"0.1"}},
	})
}

const resolvedSetModule = `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "rules_x", version = "1.0.0")
bazel_dep(name = "lib_y", version = "2.0.0")
bazel_dep(name = "devtool", version = "0.1", dev_dependency = True)
`

func TestSBOMCmd_ResolvedPackageSet(t *testing.T) {
	loc := func(name, version string) string {
		return name + "@" + version + " https://bcr.bazel.build/modules/" + name + "/" + version + "/source.tar.gz"
	}
	tests := []struct {
		name          string
		flags         func()
		packages      []string
		relationships []string
	}{
		{
			name:     "transitive",
			flags:    func() {},
			packages: []string{"my_module@1.0.0 NOASSERTION", loc("base", "1.1"), loc("lib_y", "2.0.0"), loc("rules_x", "1.0.0")},
			relationships: []string{
				"DOCUMENT DESCRIBES my_module@1.0.0",
				"my_module@1.0.0 DEPENDS_ON lib_y@2.0.0",
				"my_module@1.0.0 DEPENDS_ON rules_x@1.0.0",
				"lib_y@2.0.0 DEPENDS_ON base@1.1",
				"rules_x@1.0.0 DEPENDS_ON base@1.1",
				"rules_x@1.0.0 DEPENDS_ON lib_y@2.0.0",
			},
		},
		{
			name:     "direct only",
			flags:    func() { sbomIncludeTransitive = false },
			packages: []string{"my_module@1.0.0 NOASSERTION", loc("lib_y", "2.0.0"), loc("rules_x", "1.0.0")},
			relationships: []string{
				"DOCUMENT DESCRIBES my_module@1.0.0",
				"my_module@1.0.0 DEPENDS_ON lib_y@2.0.0",
				"my_module@1.0.0 DEPENDS_ON rules_x@1.0.0",
			},
		},
		{
			name:     "with dev dependencies",
			flags:    func() { sbomIncludeDev = true },
			packages: []string{"my_module@1.0.0 NOASSERTION", loc("base", "1.1"), loc("devtool", "0.1"), loc("lib_y", "2.0.0"), loc("rules_x", "1.0.0")},
			relationships: []string{
				"DOCUMENT DESCRIBES my_module@1.0.0",
				"my_module@1.0.0 DEPENDS_ON devtool@0.1",
				"my_module@1.0.0 DEPENDS_ON lib_y@2.0.0",
				"my_module@1.0.0 DEPENDS_ON rules_x@1.0.0",
				"lib_y@2.0.0 DEPENDS_ON base@1.1",
				"rules_x@1.0.0 DEPENDS_ON base@1.1",
				"rules_x@1.0.0 DEPENDS_ON lib_y@2.0.0",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := setupSBOMTest(t, resolvedSetModule)
			registryDir := resolvedSetRegistry(t, tmpDir)
			t.Setenv("SOURCE_DATE_EPOCH", "1767225600")
			resetSBOMFlags()
			tt.flags()
			cli.Global.Registry = registryDir
			t.Cleanup(func() { resetSBOMFlags(); sbomCmd.SetOut(os.Stdout) })
			var buf bytes.Buffer
			sbomCmd.SetOut(&buf)

			require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}))

			packages, relationships := spdxSummary(t, buf.Bytes())
			assert.Equal(t, tt.packages, packages)
			assert.Equal(t, tt.relationships, relationships)
		})
	}
}

func TestSBOMCmd_UnfetchedOverride(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "lib", version = "1.0")
bazel_dep(name = "gitmod", version = "2.0")
git_override(module_name = "gitmod", remote = "https://example.com/gitmod.git", commit = "0123abcd")
`)
	// The registry also serves the overridden gitmod and an old my_module,
	// each with a dependency, to show that neither is fetched.
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"lib":       {versions: []string{"1.0"}, deps: map[string][]sbomDepInfo{"1.0": {{name: "my_module", version: "0.9"}}}},
		"gitmod":    {versions: []string{"2.0"}, deps: map[string][]sbomDepInfo{"2.0": {{name: "fromgit", version: "1.0"}}}},
		"my_module": {versions: []string{"0.9"}, deps: map[string][]sbomDepInfo{"0.9": {{name: "fromold", version: "1.0"}}}},
		"fromgit":   {versions: []string{"1.0"}},
		"fromold":   {versions: []string{"1.0"}},
	})
	t.Setenv("SOURCE_DATE_EPOCH", "1767225600")
	t.Cleanup(func() { resetSBOMFlags(); sbomCmd.SetOut(os.Stdout); sbomCmd.SetErr(os.Stderr) })

	run := func(format string) (stdout []byte, stderr string) {
		resetSBOMFlags()
		sbomFormat = format
		cli.Global.Registry = registryDir
		var out, errOut bytes.Buffer
		sbomCmd.SetOut(&out)
		sbomCmd.SetErr(&errOut)
		require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}))
		return out.Bytes(), errOut.String()
	}

	out, stderr := run("spdx")
	packages, relationships := spdxSummary(t, out)
	assert.Equal(t, []string{
		"my_module@1.0.0 NOASSERTION",
		"gitmod@ git+https://example.com/gitmod.git@0123abcd",
		"lib@1.0 https://bcr.bazel.build/modules/lib/1.0/source.tar.gz",
	}, packages)
	assert.Equal(t, []string{
		"DOCUMENT DESCRIBES my_module@1.0.0",
		"my_module@1.0.0 DEPENDS_ON gitmod@",
		"my_module@1.0.0 DEPENDS_ON lib@1.0",
		"gitmod@ DEPENDS_ON NOASSERTION",
	}, relationships, "lib's dependency on my_module@0.9 is the root, not another package")
	assert.Equal(t, "note: 1 module uses git_override or archive_override, which bz does not fetch: gitmod\n"+
		"  their dependencies are missing from this SBOM, and other modules may be listed at lower versions than Bazel selects\n", stderr)

	out, _ = run("cyclonedx")
	var cdx sbom.CycloneDXBOM
	require.NoError(t, json.Unmarshal(out, &cdx))
	refs := make([]string, 0, len(cdx.Dependencies))
	for _, d := range cdx.Dependencies {
		refs = append(refs, d.Ref)
	}
	assert.Equal(t, []string{"my_module@1.0.0", "lib@1.0"}, refs, "no entry for gitmod, whose edges are unknown")
	assert.Equal(t, []sbom.CycloneDXExternalReference{{Type: "vcs", URL: "https://example.com/gitmod.git"}}, cdx.Components[0].ExternalReferences)
}

func TestSBOMCmd_MissingModuleFails(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "lib", version = "1.0")
`)
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"lib": {versions: []string{"1.0"}, deps: map[string][]sbomDepInfo{"1.0": {{name: "nothere", version: "9.9"}}}},
	})
	resetSBOMFlags()
	cli.Global.Registry = registryDir
	t.Cleanup(resetSBOMFlags)

	err := sbomCmd.RunE(sbomCmd, []string{})

	require.EqualError(t, err, `module "nothere@9.9" is not in registry `+registryDir+"\n"+
		"help: check its version in "+filepath.Join(tmpDir, "MODULE.bazel")+", or in the module that requires it")
}

func TestSBOMCmd_Include(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "lib_y", version = "2.0.0")
include("//deps:rules.MODULE.bazel")
include("//:dev.MODULE.bazel", dev_dependency = True)
`)
	require.NoError(t, os.MkdirAll(filepath.Join(tmpDir, "deps"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "deps", "rules.MODULE.bazel"),
		[]byte(`bazel_dep(name = "rules_x", version = "1.0.0")`+"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "dev.MODULE.bazel"),
		[]byte(`bazel_dep(name = "devtool", version = "0.1")`+"\n"), 0o644))
	registryDir := resolvedSetRegistry(t, tmpDir)
	t.Setenv("SOURCE_DATE_EPOCH", "1767225600")
	t.Cleanup(func() { resetSBOMFlags(); sbomCmd.SetOut(os.Stdout) })

	for _, tt := range []struct {
		includeDev bool
		packages   []string
	}{
		{false, []string{"my_module@1.0.0", "base@1.1", "lib_y@2.0.0", "rules_x@1.0.0"}},
		{true, []string{"my_module@1.0.0", "base@1.1", "devtool@0.1", "lib_y@2.0.0", "rules_x@1.0.0"}},
	} {
		resetSBOMFlags()
		sbomIncludeDev = tt.includeDev
		cli.Global.Registry = registryDir
		var buf bytes.Buffer
		sbomCmd.SetOut(&buf)

		require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}), "include-dev=%v", tt.includeDev)

		packages, _ := spdxSummary(t, buf.Bytes())
		for i, p := range packages {
			packages[i], _, _ = strings.Cut(p, " ")
		}
		assert.Equal(t, tt.packages, packages, "include-dev=%v", tt.includeDev)
	}
}

func TestSBOMCmd_UnsupportedInput(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

LIB_VERSION = "1.0"

bazel_dep(name = "lib", version = LIB_VERSION)
`)
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{"lib": {versions: []string{"1.0"}}})
	resetSBOMFlags()
	cli.Global.Registry = registryDir
	t.Cleanup(resetSBOMFlags)

	err := sbomCmd.RunE(sbomCmd, []string{})

	require.EqualError(t, err, "cannot resolve the dependencies in "+filepath.Join(tmpDir, "MODULE.bazel")+
		": parse module file: unsupported MODULE.bazel input: bazel_dep.version requires a literal value\n"+
		"help: bz reads module files without evaluating Starlark; write the arguments of module(), bazel_dep() "+
		"and override calls as literals, in calls at the top level of the file")
}

// A bazel_dep without a version that no override gives one fails as in
// Bazel, naming the declaration instead of blaming the registry.
func TestSBOMCmd_VersionlessDep(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "lib")
multiple_version_override(module_name = "lib", versions = ["1.0"])
`)
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{"lib": {versions: []string{"1.0"}}})
	resetSBOMFlags()
	cli.Global.Registry = registryDir
	t.Cleanup(resetSBOMFlags)

	err := sbomCmd.RunE(sbomCmd, []string{})

	require.EqualError(t, err, "MODULE.bazel:3:1: bad bazel_dep on module 'lib' with no version. "+
		"Did you forget to specify a version, or a non-registry override?\n"+
		"help: add a version, or override the module with git_override, archive_override, local_path_override "+
		"or a single_version_override that sets version")
}

// Bazel ignores include(..., dev_dependency = True) in a registry module and
// rejects any other include() there.
func TestSBOMCmd_RegistryModuleInclude(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "my_module", version = "1.0.0")

bazel_dep(name = "incmod", version = "1.0.0")
`)
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{"incmod": {versions: []string{"1.0.0"}}, "base": {versions: []string{"1.0"}}})
	moduleFile := filepath.Join(registryDir, "modules", "incmod", "1.0.0", "MODULE.bazel")
	t.Setenv("SOURCE_DATE_EPOCH", "1767225600")
	t.Cleanup(func() { resetSBOMFlags(); sbomCmd.SetOut(os.Stdout) })
	run := func(include string) ([]string, error) {
		require.NoError(t, os.WriteFile(moduleFile, []byte(`module(name = "incmod", version = "1.0.0")`+"\n"+
			include+"\n"+`bazel_dep(name = "base", version = "1.0")`+"\n"), 0o644))
		resetSBOMFlags()
		cli.Global.Registry = registryDir
		var buf bytes.Buffer
		sbomCmd.SetOut(&buf)
		if err := sbomCmd.RunE(sbomCmd, []string{}); err != nil {
			return nil, err
		}
		packages, _ := spdxSummary(t, buf.Bytes())
		for i, p := range packages {
			packages[i], _, _ = strings.Cut(p, " ")
		}
		return packages, nil
	}

	packages, err := run(`include("//:dev.MODULE.bazel", dev_dependency = True)`)
	require.NoError(t, err)
	assert.Equal(t, []string{"my_module@1.0.0", "base@1.0", "incmod@1.0.0"}, packages)

	_, err = run(`include("//:x.MODULE.bazel")`)
	require.EqualError(t, err, "cannot resolve the dependencies in "+filepath.Join(tmpDir, "MODULE.bazel")+
		": build dependency graph: fetch incmod@1.0.0: parse local module file "+moduleFile+
		": include() directive found at MODULE.bazel:2:1, but it can only be used in the root module or in modules with non-registry overrides\n"+
		"help: Bazel rejects this module file too; report it to the module's maintainers or to the registry")
}

// Offline, a registry the user names is refused rather than read from the
// cache, which does not record where its entries came from.
func TestSBOMCmd_OfflineRefusesExplicitRegistry(t *testing.T) {
	syncEnv(t)
	sbomCmd.SetOut(nil) // inherit runCLI's writers
	sbomCmd.SetErr(nil)
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte("module(name = \"app\")\n"), 0o644))

	stdout, stderr, code := runCLI(t, "--offline", "--registry", "https://registry.example", "sbom")

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: 'bz sbom' requires network access and cannot run in offline mode\n"+
		"note: offline mode is set by flag --offline\nhelp: run it without --offline\n", stderr)
}

func TestSBOMCmd_OfflineUsesCache(t *testing.T) {
	syncEnv(t)
	sbomCmd.SetOut(nil) // inherit runCLI's writers
	sbomCmd.SetErr(nil)
	origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"parent": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"child@1.0.0"}}},
		"child":  {Versions: []string{"1.0.0"}},
	})
	project := "module(name = \"app\")\nbazel_dep(name = \"parent\", version = \"1.0.0\")\n"
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(project), 0o644))
	cacheDir, err := cachepath.Resolve("")
	require.NoError(t, err)
	help := "\nhelp: run `bz cache download` while online, then retry\n"

	_, stderr, code := runCLI(t, "--offline", "sbom")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: offline mode reads the bz cache at "+cacheDir+" instead of https://bcr.bazel.build, "+
		"but it cannot be read: no such file or directory"+help, stderr)

	_, stderr, code = runCLI(t, "cache", "download", "--registry", origin)
	require.Equal(t, 0, code, stderr)
	stdout, stderr, code := runCLI(t, "--offline", "sbom")
	require.Equal(t, 0, code, stderr)
	packages, _ := spdxSummary(t, []byte(stdout))
	assert.Equal(t, []string{
		"app@ NOASSERTION",
		"child@1.0.0 https://example.com/child-1.0.0.tar.gz",
		"parent@1.0.0 https://example.com/parent-1.0.0.tar.gz",
	}, packages)
	assert.Contains(t, stdout, `"referenceLocator": "pkg:bazel/child@1.0.0"`, "cached modules stand for the default registry")

	require.NoError(t, os.WriteFile(".bazelversion", []byte("8.4.0\n"), 0o644))
	_, stderr, code = runCLI(t, "--offline", "sbom")
	assert.Equal(t, 1, code)
	tools := "rules_license@1.0.0 buildozer@7.1.2 platforms@0.0.11 zlib@1.3.1.bcr.5 rules_proto@7.0.2 bazel_features@1.30.0 " +
		"protobuf@29.0 rules_java@8.14.0 rules_cc@0.1.1 rules_python@0.40.0 rules_shell@0.2.0"
	assert.Equal(t, "Error: offline mode reads the bz cache at "+cacheDir+", which lacks 11 of the modules Bazel 8.4.0's bazel_tools requires: "+
		strings.ReplaceAll(tools, " ", ", ")+"\nhelp: run `bz cache download "+tools+"` while online, then retry\n", stderr)
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(project+"single_version_override(module_name = \"rules_java\", version = \"7.0.0\")\n"), 0o644))
	_, stderr, code = runCLI(t, "--offline", "sbom")
	assert.Equal(t, 1, code)
	tools = strings.Replace(tools, " rules_java@8.14.0", "", 1)
	assert.Equal(t, "Error: offline mode reads the bz cache at "+cacheDir+", which lacks 10 of the modules Bazel 8.4.0's bazel_tools requires: "+
		strings.ReplaceAll(tools, " ", ", ")+"\nhelp: run `bz cache download "+tools+"` while online, then retry\n", stderr,
		"an overridden module is left to the resolver")
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(project), 0o644))
	require.NoError(t, os.Remove(".bazelversion"))

	for _, tt := range []struct{ name, extra, missing string }{
		{"dependency never cached", "bazel_dep(name = \"other\", version = \"1.0\")\n", "other@1.0"},
		{"version pinned by an override", "single_version_override(module_name = \"child\", version = \"2.0.0\")\n", "child@2.0.0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile("MODULE.bazel", []byte(project+tt.extra), 0o644))
			_, stderr, code := runCLI(t, "--offline", "sbom")
			assert.Equal(t, 1, code)
			assert.Equal(t, `Error: MODULE.bazel of module "`+tt.missing+`" is not in the bz cache at `+cacheDir+
				", which offline mode reads instead of https://bcr.bazel.build\n"+
				"help: run `bz cache download "+tt.missing+"` while online, then retry\n", stderr)
		})
	}
}

func TestSBOMCmd_RegistryErrors(t *testing.T) {
	const module = `module(name = "app", version = "1.0")

bazel_dep(name = "lib", version = "1.0")
`
	dropConnection := func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}
	dropped := func(registry, modulePath string) string {
		// go-bzlmod, not bz, writes this request URL, and it drops the userinfo.
		unmasked := strings.Replace(registry, "xxxxx@", "", 1)
		return "cannot resolve the dependencies in " + modulePath + `: build dependency graph: fetch lib@1.0: Get "` +
			unmasked + `/modules/lib/1.0/MODULE.bazel": EOF` +
			"\nhelp: check that the registry is reachable; offline, bz reads its cache instead (--offline)"
	}
	// Requests append their paths to the registry URL, so a query or fragment
	// is refused before any request, without showing it.
	refused := func(registry, _ string) string {
		return `invalid registry in flag --registry: "` + registry +
			`": a registry URL cannot carry a query or fragment: requests append their paths to it, as in Bazel` +
			"\nhelp: want https://host[:port]/path, file:///abs/path or an absolute path"
	}
	tests := []struct {
		name, userinfo, suffix string
		handler                http.HandlerFunc
		want                   func(registry, modulePath string) string
	}{
		{
			name: "missing source.json",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/modules/lib/1.0/MODULE.bazel" {
					_, _ = w.Write([]byte(`module(name = "lib", version = "1.0")`))
					return
				}
				http.NotFound(w, r)
			},
			want: func(registry, _ string) string {
				return "registry " + registry + ` has no source.json for module "lib@1.0", so its download location is unknown` +
					"\nhelp: use a registry with complete entries, or report the missing file to the registry's maintainers"
			},
		},
		{
			name:    "server error",
			handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) },
			want: func(registry, _ string) string {
				return "registry " + registry + ` answered HTTP 502 for MODULE.bazel of module "lib@1.0"` +
					"\nhelp: check the registry URL and your access to it"
			},
		},
		{name: "token in query", userinfo: "ci:SECRET@", suffix: "?token=SECRET", handler: dropConnection, want: refused},
		{name: "connection dropped, @ in password", userinfo: "ci:p@SECRET@", handler: dropConnection, want: dropped},
		{name: "token in fragment", suffix: "#tok=SECRET", handler: dropConnection, want: refused},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := setupSBOMTest(t, module)
			server := httptest.NewServer(tt.handler)
			t.Cleanup(server.Close)
			host := strings.TrimPrefix(server.URL, "http://")
			resetSBOMFlags()
			userinfo := cmp.Or(tt.userinfo, "ci:SECRET@")
			cli.Global.Registry = "http://" + userinfo + host + tt.suffix
			t.Cleanup(resetSBOMFlags)

			err := sbomCmd.RunE(sbomCmd, []string{})

			require.Error(t, err)
			assert.Equal(t, tt.want("http://xxxxx@"+host, filepath.Join(tmpDir, "MODULE.bazel")), err.Error())
			assert.NotContains(t, err.Error(), "SECRET")
		})
	}
}

// A registry URL bz accepts but the resolver refuses, such as one with a
// bracket in its path, points at bz's registry setting.
func TestSBOMCmd_ResolverRefusesRegistryURL(t *testing.T) {
	setupSBOMTest(t, "module(name = \"app\", version = \"1.0\")\n\nbazel_dep(name = \"lib\", version = \"1.0\")\n")
	resetSBOMFlags()
	cli.Global.Registry = "https://registry.example/a[b]"
	t.Cleanup(resetSBOMFlags)

	err := sbomCmd.RunE(sbomCmd, []string{})

	require.ErrorContains(t, err, ": invalid options: registry URL https://registry.example/a[b] is not a valid URL\n"+
		"help: fix the registry URL in --registry, BZ_REGISTRY or your bz configuration")
}

func TestUnfetchedOverridesNote(t *testing.T) {
	const consequence = "  their dependencies are missing from this SBOM, and other modules may be listed at lower versions than Bazel selects\n"
	tests := []struct {
		names []string
		want  string
	}{
		{nil, ""},
		{[]string{"a"}, "note: 1 module uses git_override or archive_override, which bz does not fetch: a\n" + consequence},
		{[]string{"a", "b"}, "note: 2 modules use git_override or archive_override, which bz does not fetch: a, b\n" + consequence},
	}
	for _, tt := range tests {
		if got := unfetchedOverridesNote(tt.names); got != tt.want {
			t.Errorf("unfetchedOverridesNote(%q) = %q, want %q", tt.names, got, tt.want)
		}
	}
}

func TestSBOMCmd_BazelVersion(t *testing.T) {
	tests := []struct {
		name, bazelversion, env, flag string
		want, wantNote, wantErr       string
	}{
		{name: "no version", want: "rules_java@7.0.0"},
		{name: ".bazelversion", bazelversion: "8.4.0\n", want: "rules_java@8.14.0"},
		{name: "USE_BAZEL_VERSION beats .bazelversion", bazelversion: "latest\n", env: "8.4.0", want: "rules_java@8.14.0"},
		{name: "flag beats both", bazelversion: "latest\n", env: "latest", flag: "8.4.0", want: "rules_java@8.14.0"},
		{
			name: "unknown version in .bazelversion", bazelversion: "latest\n", want: "rules_java@7.0.0",
			wantNote: `note: .bazelversion names Bazel "latest", for which bz has no MODULE.tools data (it has 6.6.0 to 9.1.0)` + "\n" +
				"  bazel_tools' dependencies are left out, so some modules may be listed at lower versions than Bazel selects\n" +
				"  help: pass --bazel-version with a release such as 9.1.0\n",
		},
		{
			name: "unknown version in the flag", flag: "latest",
			wantErr: `--bazel-version names Bazel "latest", for which bz has no MODULE.tools data (it has 6.6.0 to 9.1.0)` +
				"\nhelp: pass a release such as 9.1.0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := setupSBOMTest(t, `module(name = "app", version = "1.0")

bazel_dep(name = "rules_java", version = "7.0.0")
`)
			if tt.bazelversion != "" {
				require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bazelversion"), []byte(tt.bazelversion), 0o644))
			}
			t.Setenv("USE_BAZEL_VERSION", tt.env)
			// Bazel 8.4.0's MODULE.tools dependencies, resolved with the
			// built-in bazel_tools module.
			registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
				"rules_java":     {versions: []string{"7.0.0", "8.14.0"}},
				"rules_license":  {versions: []string{"1.0.0"}},
				"buildozer":      {versions: []string{"7.1.2"}},
				"platforms":      {versions: []string{"0.0.11"}},
				"zlib":           {versions: []string{"1.3.1.bcr.5"}},
				"rules_proto":    {versions: []string{"7.0.2"}},
				"bazel_features": {versions: []string{"1.30.0"}},
				"protobuf":       {versions: []string{"29.0"}},
				"rules_cc":       {versions: []string{"0.1.1"}},
				"rules_python":   {versions: []string{"0.40.0"}},
				"rules_shell":    {versions: []string{"0.2.0"}},
			})
			resetSBOMFlags()
			sbomBazelVersion = tt.flag
			cli.Global.Registry = registryDir
			t.Cleanup(func() { resetSBOMFlags(); sbomCmd.SetOut(os.Stdout); sbomCmd.SetErr(os.Stderr) })
			var out, errOut bytes.Buffer
			sbomCmd.SetOut(&out)
			sbomCmd.SetErr(&errOut)

			err := sbomCmd.RunE(sbomCmd, []string{})

			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			packages, _ := spdxSummary(t, out.Bytes())
			require.Len(t, packages, 2)
			assert.Equal(t, tt.want, strings.Fields(packages[1])[0])
			assert.Equal(t, tt.wantNote, errOut.String())
		})
	}
}

func TestSBOMCmd_RegistryRedirects(t *testing.T) {
	tmpDir := setupSBOMTest(t, `module(name = "app", version = "1.0")

bazel_dep(name = "lib", version = "1.0")
`)
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{"lib": {versions: []string{"1.0"}}})
	files := http.FileServer(http.Dir(registryDir))
	other := httptest.NewServer(files)
	t.Cleanup(other.Close)
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/moved/"):
			http.Redirect(w, r, strings.TrimPrefix(r.URL.Path, "/moved"), http.StatusTemporaryRedirect)
		case strings.HasPrefix(r.URL.Path, "/elsewhere/"):
			http.Redirect(w, r, other.URL+strings.TrimPrefix(r.URL.Path, "/elsewhere")+"?sig=SECRET", http.StatusTemporaryRedirect)
		default:
			files.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(registry.Close)
	t.Cleanup(resetSBOMFlags)

	t.Run("same origin", func(t *testing.T) {
		resetSBOMFlags()
		cli.Global.Registry = registry.URL + "/moved"
		var out bytes.Buffer
		sbomCmd.SetOut(&out)
		t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })
		require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}))
		packages, _ := spdxSummary(t, out.Bytes())
		assert.Equal(t, []string{"app@1.0 NOASSERTION", "lib@1.0 https://bcr.bazel.build/modules/lib/1.0/source.tar.gz"}, packages)
	})

	t.Run("another origin", func(t *testing.T) {
		resetSBOMFlags()
		cli.Global.Registry = registry.URL + "/elsewhere"
		from := registry.URL + "/elsewhere/modules/lib/1.0/MODULE.bazel"
		to := other.URL + "/modules/lib/1.0/MODULE.bazel"

		err := sbomCmd.RunE(sbomCmd, []string{})

		require.EqualError(t, err, "cannot resolve the dependencies in "+filepath.Join(tmpDir, "MODULE.bazel")+
			`: build dependency graph: fetch lib@1.0: Get "`+to+`": `+
			`redirect leaves the registry origin: "`+from+`" -> "`+to+`"`+"\n"+
			"note: only redirects within the same scheme, host and port, or from http to https on the same host, are followed\n"+
			"help: change the registry URL to the redirect target if you trust it: "+
			"--registry, BZ_REGISTRY, or the registry attribute of the override in MODULE.bazel")
		assert.NotContains(t, err.Error(), "SECRET", "the redirect target's query is not shown")
	})
}

func TestSBOMCmd_OverrideRegistryRedaction(t *testing.T) {
	dropConnection := func(w http.ResponseWriter, _ *http.Request) {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	}
	tests := []struct {
		name, suffix string
		handler      http.HandlerFunc
		want         func(registry, modulePath string) string
	}{
		{
			name:    "connection dropped",
			handler: dropConnection,
			want: func(registry, modulePath string) string {
				return "cannot resolve the dependencies in " + modulePath + `: build dependency graph: fetch lib@1.0: Get "` + registry +
					`/modules/lib/1.0/MODULE.bazel": EOF` + "\nhelp: check that the registries are reachable, including " + strings.Replace(registry, "http://", "http://xxxxx@", 1) +
					", which the single_version_override at MODULE.bazel:4:1 names"
			},
		},
		{
			name:    "module missing",
			handler: http.NotFound,
			want: func(registry, modulePath string) string {
				return `module "lib@1.0" is not in registry ` + strings.Replace(registry, "http://", "http://xxxxx@", 1) +
					"\nhelp: check its version in " + modulePath + ", or in the module that requires it"
			},
		},
		{
			// Requests append their paths to the registry URL, so the
			// resolver refuses a query or fragment; the help names the
			// override.
			name:    "token in query and fragment",
			suffix:  "?t=SECRET#f=SECRET",
			handler: dropConnection,
			want: func(registry, modulePath string) string {
				return "cannot resolve the dependencies in " + modulePath + ": single_version_override of lib: registry URL " + registry +
					" cannot carry a query or fragment: requests append their paths to the registry URL, as Bazel does, so the path " +
					"would end up in the query or fragment\nhelp: fix the registry attribute of the single_version_override at MODULE.bazel:4:1"
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpDir := setupSBOMTest(t, `module(name = "app", version = "1.0")

bazel_dep(name = "lib", version = "1.0")
`)
			server := httptest.NewServer(tt.handler)
			t.Cleanup(server.Close)
			host := strings.TrimPrefix(server.URL, "http://")
			module := filepath.Join(tmpDir, "MODULE.bazel")
			content, err := os.ReadFile(module)
			require.NoError(t, err)
			// A second registry whose password contains '@'.
			override := `single_version_override(module_name = "lib", version = "1.0", registry = "http://ci:p@SECRET@` + host + tt.suffix + `")` + "\n"
			require.NoError(t, os.WriteFile(module, append(content, override...), 0o644))
			resetSBOMFlags()
			cli.Global.Registry = setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{})
			t.Cleanup(resetSBOMFlags)

			err = sbomCmd.RunE(sbomCmd, []string{})

			require.Error(t, err)
			assert.NotContains(t, err.Error(), "SECRET")
			assert.Equal(t, tt.want("http://"+host, module), err.Error())
		})
	}
}

// A file registry URL reaches the resolver as the path bz parsed from it:
// a percent-escaped space and a localhost host both work.
func TestSBOMCmd_FileRegistryURLForms(t *testing.T) {
	tmpDir := setupSBOMTest(t, "module(name = \"app\", version = \"1.0\")\n\nbazel_dep(name = \"lib\", version = \"1.0\")\n")
	built := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{"lib": {versions: []string{"1.0"}}})
	spaced := filepath.Join(tmpDir, "my registry")
	require.NoError(t, os.Rename(built, spaced))
	escaped := (&url.URL{Path: filepath.ToSlash(spaced)}).EscapedPath()
	t.Setenv("SOURCE_DATE_EPOCH", "1767225600")
	t.Cleanup(func() { resetSBOMFlags(); sbomCmd.SetOut(os.Stdout) })

	for _, registry := range []string{"file://" + escaped, "file://localhost" + escaped} {
		resetSBOMFlags()
		cli.Global.Registry = registry
		var buf bytes.Buffer
		sbomCmd.SetOut(&buf)

		require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}), registry)

		packages, _ := spdxSummary(t, buf.Bytes())
		assert.Len(t, packages, 2, registry)
	}
}

// A metadata.json that cannot be read leaves the version unchecked, and the
// SBOM says so on stderr; a missing one yanks nothing, as in Bazel.
func TestSBOMCmd_UnreadableMetadataIsNoted(t *testing.T) {
	tmpDir := setupSBOMTest(t, "module(name = \"app\", version = \"1.0\")\n\nbazel_dep(name = \"lib\", version = \"1.0\")\n")
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{"lib": {versions: []string{"1.0"}}})
	metadata := filepath.Join(registryDir, "modules", "lib", "metadata.json")
	require.NoError(t, os.WriteFile(metadata, []byte("not json"), 0o644))
	t.Setenv("SOURCE_DATE_EPOCH", "1767225600")
	t.Setenv(resolve.AllowYankedEnv, "")
	t.Cleanup(func() { resetSBOMFlags(); sbomCmd.SetOut(os.Stdout); sbomCmd.SetErr(os.Stderr) })
	run := func() string {
		resetSBOMFlags()
		cli.Global.Registry = registryDir
		var errOut bytes.Buffer
		sbomCmd.SetOut(&bytes.Buffer{})
		sbomCmd.SetErr(&errOut)
		require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}))
		return errOut.String()
	}

	stderr := run()
	assert.True(t, strings.HasPrefix(stderr, "note: yanked status unknown for 1 selected version, whose metadata.json could not be read:\n  lib@1.0: parse local metadata "), stderr)
	assert.True(t, strings.HasSuffix(stderr, "metadata.json: invalid character 'o' in literal null (expecting 'u')\n"), stderr)

	require.NoError(t, os.Remove(metadata))
	assert.Empty(t, run())
}

// A selected version its registry yanked fails the SBOM, as it fails a
// Bazel build, unless it is allowed; an allowed one is marked, even when the
// registry gave no reason.
func TestSBOMCmd_YankedVersions(t *testing.T) {
	tmpDir := setupSBOMTest(t, "module(name = \"app\", version = \"1.0\")\n\n"+
		"bazel_dep(name = \"lib\", version = \"1.0\")\nbazel_dep(name = \"old\", version = \"1.0\")\n")
	registryDir := setupSBOMTestRegistry(t, tmpDir, map[string]sbomModuleInfo{
		"lib": {versions: []string{"1.0", "1.1"}},
		"old": {versions: []string{"1.0"}},
	})
	require.NoError(t, os.WriteFile(filepath.Join(registryDir, "modules", "lib", "metadata.json"),
		[]byte(`{"versions": ["1.0", "1.1"], "yanked_versions": {"1.0": "broken build"}}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(registryDir, "modules", "old", "metadata.json"),
		[]byte(`{"versions": ["1.0"], "yanked_versions": {"1.0": ""}}`), 0o644))
	t.Setenv("SOURCE_DATE_EPOCH", "1767225600")
	t.Setenv(resolve.AllowYankedEnv, "")
	t.Cleanup(func() { resetSBOMFlags(); sbomCmd.SetOut(os.Stdout); sbomCmd.SetErr(os.Stderr) })
	run := func(format string, allow ...string) (stdout []byte, stderr string, err error) {
		resetSBOMFlags()
		cli.Global.Registry = registryDir
		sbomFormat, sbomAllowYanked = format, allow
		var out, errOut bytes.Buffer
		sbomCmd.SetOut(&out)
		sbomCmd.SetErr(&errOut)
		err = sbomCmd.RunE(sbomCmd, []string{})
		return out.Bytes(), errOut.String(), err
	}

	_, _, err := run("spdx")
	require.EqualError(t, err, "Yanked version detected in your resolved dependency graph: lib@1.0, for the reason: broken build.\n"+
		"Yanked versions may contain serious vulnerabilities and should not be used. To fix this, use a bazel_dep on a newer "+
		"version of this module. To continue using this version, allow it using the --allow-yanked-versions flag or the "+
		"BZLMOD_ALLOW_YANKED_VERSIONS env variable.\nnote: 1 more selected version is yanked: old@1.0")

	// Bazel's message keeps an empty reason empty.
	_, _, err = run("spdx", "lib@1.0")
	require.ErrorContains(t, err, "Yanked version detected in your resolved dependency graph: old@1.0, for the reason: .\n")

	out, stderr, err := run("spdx", "lib@1.0", "old@1.0")
	require.NoError(t, err)
	assert.Equal(t, "note: yanked versions are allowed and marked in this SBOM:\n  lib@1.0: broken build\n  old@1.0: no reason given\n", stderr)
	var doc sbom.SPDXDocument
	require.NoError(t, json.Unmarshal(out, &doc))
	require.Len(t, doc.Packages, 3)
	comments := make(map[string]string)
	for _, pkg := range doc.Packages[1:] {
		require.Len(t, pkg.Annotations, 1, pkg.Name)
		comments[pkg.Name] = pkg.Annotations[0].Comment
	}
	assert.Contains(t, comments["lib"], "for the reason: broken build.")
	assert.Contains(t, comments["old"], "for the reason: no reason given.")

	t.Setenv(resolve.AllowYankedEnv, "all")
	out, _, err = run("cyclonedx")
	require.NoError(t, err)
	var bom sbom.CycloneDXBOM
	require.NoError(t, json.Unmarshal(out, &bom))
	properties := make(map[string][]sbom.CycloneDXProperty)
	for _, c := range bom.Components {
		properties[c.Name] = c.Properties
	}
	assert.Equal(t, map[string][]sbom.CycloneDXProperty{
		"lib": {{Name: "bz:yanked", Value: "broken build"}},
		"old": {{Name: "bz:yanked", Value: "no reason given"}},
	}, properties)

	t.Setenv(resolve.AllowYankedEnv, "")
	_, _, err = run("spdx", "lib")
	require.EqualError(t, err, "parsing command line flag --allow-yanked-versions=lib failed, module versions must be of the form '<module name>@<version>'")
}
