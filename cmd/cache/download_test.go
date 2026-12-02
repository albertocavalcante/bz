package cache

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/testutil"
)

// resetDownloadCmd resets the download command state for testing.
func resetDownloadCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           downloadCmd.Use,
		Short:         downloadCmd.Short,
		Long:          downloadCmd.Long,
		RunE:          runDownload,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.Flags().BoolVar(&downloadAll, "all", false, "Download ALL modules from registry (warning: large)")
	cmd.Flags().BoolVar(&downloadJSON, "json", false, "Output as JSON")
	cmd.Flags().StringVar(&downloadRegistry, "registry", "", "Registry URL to download from")
	cmd.Flags().StringVar(&downloadCacheDir, "cache-dir", "", "Cache directory (default: ~/.cache/bz)")
	return cmd
}

func TestDownloadCmd_Help(t *testing.T) {
	// Reset flags
	downloadAll = false
	downloadJSON = false

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--help"})

	err := cmd.Execute()
	assert.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "download")
	assert.Contains(t, output, "Downloads modules")
	assert.Contains(t, output, "MODULE.bazel")
}

func TestDownloadCmd_SpecificModules(t *testing.T) {
	// Set up a test registry with some modules
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions: []string{"0.49.0", "0.50.1"},
		},
		"gazelle": {
			Versions: []string{"0.38.0"},
		},
	})

	// Set up a temporary cache directory
	cacheDir := t.TempDir()

	// Reset flags for test
	downloadAll = false
	downloadJSON = false

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{
		"--registry=" + registryDir,
		"--cache-dir=" + cacheDir,
		"rules_go@0.50.1",
	})

	err := cmd.Execute()
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "rules_go@0.50.1")
	assert.Contains(t, output, "Downloaded")

	// Verify cache structure was created
	cachedMetadata := filepath.Join(cacheDir, "modules", "rules_go", "metadata.json")
	assert.FileExists(t, cachedMetadata)

	cachedModuleBazel := filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "MODULE.bazel")
	assert.FileExists(t, cachedModuleBazel)
}

func TestDownloadCmd_NormalizesRegistryFlagBeforeUse(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	cacheDir := t.TempDir()

	downloadAll = false
	downloadJSON = false
	cmd := resetDownloadCmd()
	cmd.SetArgs([]string{
		"--registry= \t" + registryDir + "\n",
		"--cache-dir=" + cacheDir,
		"rules_go@0.50.1",
	})

	require.NoError(t, cmd.Execute())
	assert.FileExists(t, filepath.Join(cacheDir, "modules", "rules_go", "metadata.json"))
	assert.Equal(t, " \t"+registryDir+"\n", downloadRegistry)
}

func TestDownloadCmd_ExplicitEmptyRegistryFlagIsInvalid(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	oldOptions := cli.Global
	cli.Global.Registry = registryDir
	t.Cleanup(func() { cli.Global = oldOptions })
	for _, value := range []string{"", " \t\n"} {
		t.Run("value="+value, func(t *testing.T) {
			t.Setenv("BZ_REGISTRY", registryDir)
			cmd := resetDownloadCmd()
			cmd.SetArgs([]string{"--registry=" + value, "--cache-dir=" + t.TempDir(), "rules_go@0.50.1"})

			require.EqualError(t, cmd.Execute(), "invalid registry in flag --registry: empty registry URL")
		})
	}
}

func TestDownloadCmd_AbsentRegistryFlagFallsBackToEnvironment(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	oldOptions := cli.Global
	cli.Global.Registry = ""
	t.Cleanup(func() { cli.Global = oldOptions })
	t.Setenv("BZ_REGISTRY", registryDir)

	cmd := resetDownloadCmd()
	cmd.SetArgs([]string{"--cache-dir=" + t.TempDir(), "rules_go@0.50.1"})

	require.NoError(t, cmd.Execute())
}

func TestDownloadCmd_ModuleFromMODULEBazel(t *testing.T) {
	// Set up a test registry with modules
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions: []string{"0.50.1"},
		},
		"gazelle": {
			Versions: []string{"0.38.0"},
			Deps: map[string][]string{
				"0.38.0": {"rules_go@0.50.1"},
			},
		},
	})

	// Create a temporary project directory with MODULE.bazel
	projectDir := t.TempDir()
	moduleBazelPath := filepath.Join(projectDir, "MODULE.bazel")
	moduleBazelContent := `module(name = "test_project", version = "1.0.0")
bazel_dep(name = "gazelle", version = "0.38.0")
`
	err := os.WriteFile(moduleBazelPath, []byte(moduleBazelContent), 0o644)
	require.NoError(t, err)

	// Change to project directory for test
	t.Chdir(projectDir)

	// Set up a temporary cache directory
	cacheDir := t.TempDir()

	// Reset flags for test
	downloadAll = false
	downloadJSON = false

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{
		"--registry=" + registryDir,
		"--cache-dir=" + cacheDir,
	})

	err = cmd.Execute()
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "gazelle@0.38.0")
	// Should also download transitive dep
	assert.Contains(t, output, "rules_go@0.50.1")
}

func TestDownloadCmd_AllModules(t *testing.T) {
	// Set up a test registry
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions: []string{"0.50.1"},
		},
		"gazelle": {
			Versions: []string{"0.38.0"},
		},
	})

	// Set up a temporary cache directory
	cacheDir := t.TempDir()

	// Reset flags for test
	downloadAll = false
	downloadJSON = false

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{
		"--registry=" + registryDir,
		"--cache-dir=" + cacheDir,
		"--all",
	})

	err := cmd.Execute()
	require.NoError(t, err)

	output := stdout.String()
	assert.Contains(t, output, "rules_go")
	assert.Contains(t, output, "gazelle")

	// Verify both modules were cached
	assert.FileExists(t, filepath.Join(cacheDir, "modules", "rules_go", "metadata.json"))
	assert.FileExists(t, filepath.Join(cacheDir, "modules", "gazelle", "metadata.json"))
}

func TestDownloadCmd_JSONOutput(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions: []string{"0.50.1"},
		},
	})

	cacheDir := t.TempDir()

	// Reset flags for test
	downloadAll = false
	downloadJSON = false

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{
		"--registry=" + registryDir,
		"--cache-dir=" + cacheDir,
		"--json",
		"rules_go@0.50.1",
	})

	err := cmd.Execute()
	require.NoError(t, err)

	// Parse JSON output
	var result downloadResult
	err = json.Unmarshal(stdout.Bytes(), &result)
	require.NoError(t, err)

	assert.Equal(t, 1, result.Downloaded)
	assert.Contains(t, result.Modules, "rules_go@0.50.1")
}

func TestDownloadCmd_NoRegistry(t *testing.T) {
	cacheDir := t.TempDir()

	// Reset flags for test
	downloadAll = false
	downloadJSON = false

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{
		"--registry=/nonexistent/registry",
		"--cache-dir=" + cacheDir,
		"rules_go@0.50.1",
	})

	err := cmd.Execute()
	assert.Error(t, err)
}

func TestDownloadCmd_RegistryFlagNeverPrintsCredentials(t *testing.T) {
	const help = "\nhelp: want https://host[:port]/path, file:///abs/path or an absolute path"
	const prefix = "invalid registry in flag --registry: "
	const secret = "S3CR3T"

	tests := []struct {
		name    string
		value   string
		wantErr string
	}{
		{
			name:    "credentialed URL that is unreachable",
			value:   "https://user:" + secret + "@127.0.0.1:1/",
			wantErr: "1 of 1 module(s) failed to download",
		},
		{
			name:    "unparsable credentialed value",
			value:   "https://user:" + secret + "@",
			wantErr: prefix + `"https://<redacted>": missing host` + help,
		},
		{
			name:    "plain bad value",
			value:   "bad",
			wantErr: prefix + `"bad": want an https://, http:// or file:// URL or an absolute path`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			downloadAll = false
			downloadJSON = true
			t.Cleanup(func() { downloadJSON = false })
			cmd := resetDownloadCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"--registry=" + tt.value, "--cache-dir=" + t.TempDir(), "rules_go@0.50.1"})

			err := cmd.Execute()
			shown := out.String()
			if err != nil {
				shown += err.Error()
			}
			require.EqualError(t, err, tt.wantErr)
			assert.NotContains(t, shown, secret)
		})
	}
}

func TestDownloadCmd_JSONTransportFailureRedactsCredentials(t *testing.T) {
	const secret = "S3CR3T"
	registryURL, err := url.Parse(testutil.RefusingURL(t))
	require.NoError(t, err)
	registryURL.User = url.UserPassword("user", secret)

	cmd := resetDownloadCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{
		"--json",
		"--registry=" + registryURL.String(),
		"--cache-dir=" + t.TempDir(),
		"rules_go@0.50.1",
	})

	cmd.SetErr(&bytes.Buffer{})
	require.Error(t, cmd.Execute())
	var result downloadResult
	require.NoError(t, json.Unmarshal(out.Bytes(), &result))
	assert.Equal(t, 1, result.Failed)
	require.Len(t, result.Errors, 1)
	// A connection failure, not an HTTP status; the cause after the URL is OS text.
	metadata := "http://xxxxx@" + registryURL.Host + "/modules/rules_go/metadata.json"
	assert.True(t, strings.HasPrefix(result.Errors[0], "rules_go@0.50.1: get metadata: fetch "+metadata+`: Get "`+metadata+`": `), result.Errors[0])
	assert.NotContains(t, result.Errors[0], secret)
}

func TestDownloadCmd_EmptyWorkspace(t *testing.T) {
	for _, asJSON := range []bool{true, false} {
		name := "text"
		if asJSON {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"),
				[]byte("module(name = \"demo\", version = \"1.0.0\")\n"), 0o644))
			t.Chdir(dir)

			registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{})
			cacheDir := t.TempDir()

			downloadAll = false
			downloadJSON = false
			cmd := resetDownloadCmd()
			args := []string{"--registry=" + registryDir, "--cache-dir=" + cacheDir}
			if asJSON {
				args = append(args, "--json")
			}
			var stdout bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetArgs(args)

			require.NoError(t, cmd.Execute())
			if asJSON {
				assert.JSONEq(t, `{"downloaded":0,"failed":0,"modules":[],"cache_dir":`+quoteJSON(t, cacheDir)+`}`, stdout.String())
			} else {
				assert.Equal(t, "No dependencies found in MODULE.bazel\n", stdout.String())
			}
		})
	}
}

func quoteJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	require.NoError(t, err)
	return string(b)
}

func TestDownloadCmd_FailureExitsNonZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	for _, asJSON := range []bool{false, true} {
		name := "text"
		if asJSON {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			downloadAll = false
			downloadJSON = false
			cmd := resetDownloadCmd()
			args := []string{"--registry=" + srv.URL, "--cache-dir=" + t.TempDir(), "rules_go@0.50.1"}
			if asJSON {
				args = append(args, "--json")
			}
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs(args)

			err := cmd.Execute()
			require.Error(t, err)
			assert.True(t, cmdutil.IsAlreadyReported(err))
			assert.Equal(t, "1 of 1 module(s) failed to download\n", stderr.String())

			if asJSON {
				var got downloadResult
				require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
				assert.Equal(t, 0, got.Downloaded)
				assert.Equal(t, 1, got.Failed)
				assert.Equal(t, []string{}, got.Modules)
				assert.Contains(t, stdout.String(), `"modules": []`)
				require.Len(t, got.Errors, 1)
				assert.Contains(t, got.Errors[0], "rules_go@0.50.1")
			}
		})
	}
}

func TestDownloadCmd_AllReportsMetadataFailures(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	require.NoError(t, os.Remove(filepath.Join(registryDir, "modules", "rules_go", "metadata.json")))

	downloadAll = false
	downloadJSON = false
	cmd := resetDownloadCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--registry=" + registryDir, "--cache-dir=" + t.TempDir(), "--all", "--json"})

	err := cmd.Execute()
	require.Error(t, err)
	var got downloadResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
	assert.Equal(t, 1, got.Failed)
	require.Len(t, got.Errors, 1)
	assert.Contains(t, got.Errors[0], "rules_go: get metadata:")
}

func TestDownloadCmd_SourceJSONErrorFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/metadata.json"):
			_, _ = w.Write([]byte(`{"versions":["0.50.1"]}`))
		case strings.HasSuffix(r.URL.Path, "/MODULE.bazel"):
			_, _ = w.Write([]byte(`module(name = "rules_go", version = "0.50.1")`))
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)

	downloadAll = false
	downloadJSON = false
	cmd := resetDownloadCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--registry=" + srv.URL, "--cache-dir=" + t.TempDir(), "--json", "rules_go@0.50.1"})

	require.Error(t, cmd.Execute())
	var got downloadResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
	assert.Equal(t, 1, got.Failed)
	require.Len(t, got.Errors, 1)
	assert.Contains(t, got.Errors[0], "rules_go@0.50.1: get source.json:")
}

func TestDownloadCmd_BareNameResolvesLatestVersion(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.49.0", "0.50.1"}},
	})
	cacheDir := t.TempDir()
	downloadAll, downloadJSON = false, false

	cmd := resetDownloadCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--registry=" + registryDir, "--cache-dir=" + cacheDir, "rules_go"})

	require.NoError(t, cmd.Execute())
	assert.Contains(t, stdout.String(), "rules_go@0.50.1")
	assert.FileExists(t, filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "MODULE.bazel"))
	assert.NoFileExists(t, filepath.Join(cacheDir, "modules", "rules_go", "0.49.0", "MODULE.bazel"))
}

func TestDownloadCmd_RejectsMalformedArgument(t *testing.T) {
	downloadAll, downloadJSON = false, false

	cmd := resetDownloadCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--cache-dir=" + t.TempDir(), "a@b@c"})

	err := cmd.Execute()
	require.EqualError(t, err, "invalid module argument \"a@b@c\": more than one '@'\n"+
		"help: write <module> or <module>@<version>, for example rules_go@0.50.1")
}

func TestDownloadCmd_WithoutVersionUsesLatestStable(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {
			Versions:       []string{"1.10.0", "1.9.0", "37.0-rc3", "1.11.0"},
			YankedVersions: map[string]string{"1.11.0": "bad"},
		},
	})
	downloadAll, downloadJSON = false, false

	cmd := resetDownloadCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--registry=" + registryDir, "--cache-dir=" + t.TempDir(), "rules_go"})

	require.NoError(t, cmd.Execute())
	assert.Contains(t, stdout.String(), "rules_go@1.10.0")
}

func TestDownloadCmd_SkipsOverriddenDependencies(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"plain": {Versions: []string{"1.0.0"}},
	})
	cacheDir := t.TempDir()
	write := func(content string) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte(content), 0o644))
		t.Chdir(dir)
	}
	run := func(extra ...string) (string, string, error) {
		downloadAll = false
		downloadJSON = false
		cmd := resetDownloadCmd()
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs(append([]string{"--registry=" + registryDir, "--cache-dir=" + cacheDir}, extra...))
		err := cmd.Execute()
		return stdout.String(), stderr.String(), err
	}

	write(`module(name = "m")
bazel_dep(name = "forked")
bazel_dep(name = "plain", version = "1.0.0")
git_override(module_name = "forked", remote = "https://example.com/f.git", commit = "0123456789abcdef")
`)

	stdout, stderr, err := run()
	require.NoError(t, err)
	assert.Empty(t, stderr)
	assert.Equal(t, "Skipping forked: overridden (git) at MODULE.bazel:4:1; it has no bazel_dep version and the override supplies the module\n"+
		"  ✓ Downloaded plain@1.0.0\n\nDownloaded 1 module(s) to "+cacheDir+"\n", stdout)

	stdout, _, err = run("--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"downloaded":1,"failed":0,"modules":["plain@1.0.0"],"cache_dir":`+quoteJSON(t, cacheDir)+`,"overridden":["forked (git)"]}`, stdout)

	write(`module(name = "m")
bazel_dep(name = "forked")
local_path_override(module_name = "forked", path = "../forked")
`)
	stdout, _, err = run()
	require.NoError(t, err)
	assert.Equal(t, "Skipping forked: overridden (local_path) at MODULE.bazel:3:1; it has no bazel_dep version and the override supplies the module\n"+
		"Nothing to download: the only dependency is overridden\n", stdout)

	stdout, _, err = run("--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"downloaded":0,"failed":0,"modules":[],"cache_dir":`+quoteJSON(t, cacheDir)+`,"overridden":["forked (local_path)"]}`, stdout)
}

func runDownloadIn(t *testing.T, files map[string]string, registryDir string, args ...string) (stdout string, err error) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	t.Chdir(dir)
	downloadAll, downloadJSON = false, false
	cmd := resetDownloadCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(append([]string{"--registry=" + registryDir, "--cache-dir=" + t.TempDir()}, args...))
	err = cmd.Execute()
	return out.String(), err
}

func TestDownloadCmd_VersionlessDependencyWithoutOverrideStillFails(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"plain": {Versions: []string{"1.0.0"}}})
	stdout, err := runDownloadIn(t, map[string]string{"MODULE.bazel": "module(name = \"m\")\nbazel_dep(name = \"loose\")\n"}, registryDir)
	require.Error(t, err)
	assert.Contains(t, stdout, "invalid module version")
	assert.Contains(t, stdout, "version is empty")
}

func TestDownloadCmd_OverrideInIncludedFileSkipsVersionlessDependency(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"plain": {Versions: []string{"1.0.0"}}})
	stdout, err := runDownloadIn(t, map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\nbazel_dep(name = \"forked\")\nbazel_dep(name = \"plain\", version = \"1.0.0\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "local_path_override(module_name = \"forked\", path = \"../forked\")\n",
	}, registryDir)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Skipping forked: overridden (local_path) at d/x.MODULE.bazel:1:1; it has no bazel_dep version and the override supplies the module\n")
	assert.Contains(t, stdout, "Downloaded plain@1.0.0")
}

func TestDownloadCmd_VersionedOverriddenDependenciesFollowTheVerifyRule(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"pinned": {Versions: []string{"1.0.0", "2.0.0"}},
		"multi":  {Versions: []string{"1.0.0"}},
		"viareg": {Versions: []string{"1.0.0"}},
		"top":    {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"inner@1.0.0"}}},
		"inner":  {Versions: []string{"1.0.0"}},
	})
	stdout, err := runDownloadIn(t, map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "pinned", version = "1.0.0")
bazel_dep(name = "multi", version = "1.0.0")
bazel_dep(name = "viareg", version = "1.0.0")
bazel_dep(name = "top", version = "1.0.0")
single_version_override(module_name = "pinned", version = "2.0.0")
multiple_version_override(module_name = "multi", versions = ["1.0.0"])
single_version_override(module_name = "viareg", registry = "https://example.com/reg")
local_path_override(module_name = "inner", path = "../inner")
`}, registryDir)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Downloaded pinned@2.0.0")
	assert.NotContains(t, stdout, "pinned@1.0.0")
	assert.Contains(t, stdout, "Downloaded multi@1.0.0")
	assert.Contains(t, stdout, "Skipping viareg: overridden (single_version_registry) at MODULE.bazel:8:1; the override names its own registry, which bz does not query\n")
	assert.Contains(t, stdout, "Downloaded inner@1.0.0", "an override at the root does not stop a transitive dependency from being fetched")
}

func TestDownloadCmd_VersionlessDependencyWithPinningOverrideIsDownloadedAtThePin(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"vp": {Versions: []string{"1.0.0", "2.0.0"}}, "vm": {Versions: []string{"1.0.0"}}})
	stdout, err := runDownloadIn(t, map[string]string{"MODULE.bazel": `module(name = "m")
bazel_dep(name = "vp")
bazel_dep(name = "vm")
single_version_override(module_name = "vp", version = "2.0.0")
multiple_version_override(module_name = "vm", versions = ["1.0.0"])
`}, registryDir)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Downloaded vp@2.0.0")
	assert.Contains(t, stdout, "Skipping vm: overridden (multiple_version) at MODULE.bazel:5:1; it has no bazel_dep version and the override supplies the module\n")
}

// Bazel fetches 1.1.0+previous from the registry's 1.1.0 directory, and the
// cache is laid out the same way.
func TestDownloadCmd_BuildMetadataVersionUsesTheNormalizedDirectory(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"a": {Versions: []string{"1.1.0"}}})
	cacheDir := t.TempDir()
	downloadAll, downloadJSON = false, false
	cmd := resetDownloadCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetArgs([]string{"--registry=" + registryDir, "--cache-dir=" + cacheDir, "a@1.1.0+previous"})

	require.NoError(t, cmd.Execute(), stdout.String())
	assert.FileExists(t, filepath.Join(cacheDir, "modules", "a", "1.1.0", "MODULE.bazel"))
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "a", "1.1.0+previous"))
}
