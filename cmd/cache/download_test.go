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
	cmdutil.AddFormatFlag(cmd, &downloadFormat)
	// The root command's persistent --registry, bound to the same variable.
	cmd.Flags().StringVar(&cli.Global.Registry, "registry", "", "")
	return cmd
}

func TestDownloadCmd_Help(t *testing.T) {
	// Reset flags
	downloadAll = false
	downloadFormat = "text"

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
	downloadFormat = "text"

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{
		"--registry=" + registryDir,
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

func TestDownloadCmd_AbsentRegistryFlagFallsBackToEnvironment(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	oldOptions := cli.Global
	cli.Global.Registry = ""
	t.Cleanup(func() { cli.Global = oldOptions })
	t.Setenv("BZ_REGISTRY", registryDir)

	cmd := resetDownloadCmd()
	setCacheDir(t, t.TempDir())
	cmd.SetArgs([]string{"rules_go@0.50.1"})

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
	downloadFormat = "text"

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{
		"--registry=" + registryDir,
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
	downloadFormat = "text"

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{
		"--registry=" + registryDir,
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
	downloadFormat = "text"

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{
		"--registry=" + registryDir,
		"--format=json",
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
	downloadFormat = "text"

	cmd := resetDownloadCmd()

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{
		"--registry=/nonexistent/registry",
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
			// The cause after the URL is OS text.
			name:  "credentialed URL that is unreachable",
			value: "https://user:" + secret + "@127.0.0.1:1/",
			wantErr: "cannot resolve the dependencies in the requested module rules_go@0.50.1: build dependency graph: " +
				`fetch rules_go@0.50.1: Get "https://127.0.0.1:1/modules/rules_go/0.50.1/MODULE.bazel": `,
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
			downloadFormat = "json"
			t.Cleanup(func() { downloadFormat = "text" })
			cmd := resetDownloadCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			setCacheDir(t, t.TempDir())
			cmd.SetArgs([]string{"--registry=" + tt.value, "rules_go@0.50.1"})

			err := cmd.Execute()
			shown := out.String()
			if err != nil {
				shown += err.Error()
			}
			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), tt.wantErr), err.Error())
			assert.NotContains(t, shown, secret)
		})
	}
}

func TestDownloadCmd_TransportFailureRedactsCredentials(t *testing.T) {
	const secret = "S3CR3T"
	registryURL, err := url.Parse(testutil.RefusingURL(t))
	require.NoError(t, err)
	registryURL.User = url.UserPassword("user", secret)

	cmd := resetDownloadCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	setCacheDir(t, t.TempDir())
	cmd.SetArgs([]string{
		"--format=json",
		"--registry=" + registryURL.String(),
		"rules_go@0.50.1",
	})

	cmd.SetErr(&bytes.Buffer{})
	err = cmd.Execute()
	require.Error(t, err)
	assert.Empty(t, out.String(), "resolution fails before any JSON is written")
	// A connection failure, not an HTTP status; the cause after the URL is OS text.
	assert.True(t, strings.HasPrefix(err.Error(), "cannot resolve the dependencies in the requested module rules_go@0.50.1: "+
		`build dependency graph: fetch rules_go@0.50.1: Get "http://`+registryURL.Host+"/modules/rules_go/0.50.1/MODULE.bazel\": "), err.Error())
	assert.NotContains(t, err.Error(), secret)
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
			downloadFormat = "text"
			cmd := resetDownloadCmd()
			setCacheDir(t, cacheDir)
			args := []string{"--registry=" + registryDir}
			if asJSON {
				args = append(args, "--format=json")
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

// A file download reads after resolution, here metadata.json, fails per
// module: the command lists it and reports the count once.
func TestDownloadCmd_FailureExitsNonZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/MODULE.bazel"):
			_, _ = w.Write([]byte(`module(name = "rules_go", version = "0.50.1")`))
		case strings.HasSuffix(r.URL.Path, "/source.json"):
			_, _ = w.Write([]byte(`{"url": "https://example.com/rules_go.tar.gz"}`))
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)

	for _, asJSON := range []bool{false, true} {
		name := "text"
		if asJSON {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			downloadAll = false
			downloadFormat = "text"
			cmd := resetDownloadCmd()
			setCacheDir(t, t.TempDir())
			args := []string{"--registry=" + srv.URL, "rules_go@0.50.1"}
			if asJSON {
				args = append(args, "--format=json")
			}
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs(args)

			err := cmd.Execute()
			require.Error(t, err)
			assert.True(t, cmdutil.IsAlreadyReported(err))
			assert.Equal(t, "note: downloading from "+srv.URL+", set by flag --registry\n1 of 1 module(s) failed to download\n", stderr.String())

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
	downloadFormat = "text"
	cmd := resetDownloadCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	setCacheDir(t, t.TempDir())
	cmd.SetArgs([]string{"--registry=" + registryDir, "--all", "--format=json"})

	err := cmd.Execute()
	require.Error(t, err)
	var got downloadResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
	assert.Equal(t, 1, got.Failed)
	require.Len(t, got.Errors, 1)
	assert.Contains(t, got.Errors[0], "rules_go: get metadata:")
}

// A source.json the registry fails to serve fails resolution, which reads
// it for each selected module, before anything is written.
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
	downloadFormat = "text"
	cmd := resetDownloadCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&bytes.Buffer{})
	setCacheDir(t, t.TempDir())
	cmd.SetArgs([]string{"--registry=" + srv.URL, "--format=json", "rules_go@0.50.1"})

	err := cmd.Execute()

	require.EqualError(t, err, "registry "+srv.URL+` answered HTTP 500 for source.json of module "rules_go@0.50.1"`+
		"\nhelp: check the registry URL and your access to it")
	assert.Empty(t, stdout.String())
}

func TestDownloadCmd_BareNameResolvesLatestVersion(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.49.0", "0.50.1"}},
	})
	cacheDir := t.TempDir()
	downloadAll, downloadFormat = false, "text"

	cmd := resetDownloadCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{"--registry=" + registryDir, "rules_go"})

	require.NoError(t, cmd.Execute())
	assert.Contains(t, stdout.String(), "rules_go@0.50.1")
	assert.FileExists(t, filepath.Join(cacheDir, "modules", "rules_go", "0.50.1", "MODULE.bazel"))
	assert.NoFileExists(t, filepath.Join(cacheDir, "modules", "rules_go", "0.49.0", "MODULE.bazel"))
}

func TestDownloadCmd_RejectsMalformedArgument(t *testing.T) {
	downloadAll, downloadFormat = false, "text"

	cmd := resetDownloadCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	setCacheDir(t, t.TempDir())
	cmd.SetArgs([]string{"a@b@c"})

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
	downloadAll, downloadFormat = false, "text"

	cmd := resetDownloadCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, t.TempDir())
	cmd.SetArgs([]string{"--registry=" + registryDir, "rules_go"})

	require.NoError(t, cmd.Execute())
	assert.Contains(t, stdout.String(), "rules_go@1.10.0")
}

// A module that an override takes from outside the registry is not cached:
// offline resolution never reads it from there.
func TestDownloadCmd_SkipsOverriddenDependencies(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"plain": {Versions: []string{"1.0.0"}},
	})
	cacheDir := t.TempDir()
	write := func(content string) {
		base := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(base, "forked"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(base, "forked", "MODULE.bazel"), []byte(`module(name = "forked")`+"\n"), 0o644))
		require.NoError(t, os.MkdirAll(filepath.Join(base, "ws"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(base, "ws", "MODULE.bazel"), []byte(content), 0o644))
		t.Chdir(filepath.Join(base, "ws"))
	}
	run := func(extra ...string) (string, string, error) {
		downloadAll = false
		downloadFormat = "text"
		cmd := resetDownloadCmd()
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		setCacheDir(t, cacheDir)
		cmd.SetArgs(append([]string{"--registry=" + registryDir}, extra...))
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
	assert.Equal(t, "note: downloading from "+registryDir+", set by flag --registry\n", stderr)
	assert.Equal(t, "Skipping forked: overridden (git) at MODULE.bazel:4:1; its source does not come from a registry\n"+
		"  ✓ Downloaded plain@1.0.0\n\nDownloaded 1 module(s) to "+cacheDir+"\n", stdout)

	stdout, _, err = run("--format=json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"downloaded":1,"failed":0,"modules":["plain@1.0.0"],"cache_dir":`+quoteJSON(t, cacheDir)+`,"overridden":["forked (git)"]}`, stdout)

	write(`module(name = "m")
bazel_dep(name = "forked")
local_path_override(module_name = "forked", path = "../forked")
`)
	stdout, _, err = run()
	require.NoError(t, err)
	assert.Equal(t, "Skipping forked: overridden (local_path) at MODULE.bazel:3:1; its source does not come from a registry\n"+
		"Nothing to download: the only module is overridden\n", stdout)

	stdout, _, err = run("--format=json")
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
	t.Chdir(filepath.Join(dir, "ws"))
	downloadAll, downloadFormat = false, "text"
	cmd := resetDownloadCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	setCacheDir(t, t.TempDir())
	cmd.SetArgs(append([]string{"--registry=" + registryDir}, args...))
	err = cmd.Execute()
	return out.String(), err
}

// A bazel_dep without a version that no override supplies fails with
// Bazel's message, as resolution does; a multiple_version_override supplies
// none.
func TestDownloadCmd_VersionlessDependencyFails(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"vm": {Versions: []string{"1.0.0"}}})
	for name, root := range map[string]string{
		"no override":               "module(name = \"m\")\nbazel_dep(name = \"vm\")\n",
		"multiple_version_override": "module(name = \"m\")\nbazel_dep(name = \"vm\")\nmultiple_version_override(module_name = \"vm\", versions = [\"1.0.0\", \"2.0.0\"])\n",
	} {
		t.Run(name, func(t *testing.T) {
			stdout, err := runDownloadIn(t, map[string]string{"ws/MODULE.bazel": root}, registryDir)
			require.ErrorContains(t, err, "bad bazel_dep on module 'vm' with no version")
			assert.Empty(t, stdout)
		})
	}
}

func TestDownloadCmd_OverrideInIncludedFileSkipsVersionlessDependency(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"plain": {Versions: []string{"1.0.0"}}})
	stdout, err := runDownloadIn(t, map[string]string{
		"ws/MODULE.bazel":     "module(name = \"m\")\nbazel_dep(name = \"forked\")\nbazel_dep(name = \"plain\", version = \"1.0.0\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"ws/d/x.MODULE.bazel": "local_path_override(module_name = \"forked\", path = \"../forked\")\n",
		"forked/MODULE.bazel": "module(name = \"forked\")\n",
	}, registryDir)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Skipping forked: overridden (local_path) at d/x.MODULE.bazel:1:1; its source does not come from a registry\n")
	assert.Contains(t, stdout, "Downloaded plain@1.0.0")
}

// Overrides apply as in resolution: a pin replaces the version asked for, a
// multiple_version_override keeps its versions, a module from another
// registry or a local path is not cached, though the registry modules it
// depends on are.
func TestDownloadCmd_OverridesApplyAsInResolution(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"pinned": {Versions: []string{"1.0.0", "2.0.0"}, Deps: map[string][]string{"2.0.0": {"multi@2.0.0"}}},
		"multi":  {Versions: []string{"1.0.0", "2.0.0"}},
		"top":    {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"inner@1.0.0"}}},
		"inner":  {Versions: []string{"1.0.0"}},
		"leaf":   {Versions: []string{"1.0.0"}},
	})
	other := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"viareg": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"leaf@1.0.0"}}},
	})
	files := map[string]string{"ws/MODULE.bazel": `module(name = "m")
bazel_dep(name = "pinned", version = "1.0.0")
bazel_dep(name = "multi", version = "1.0.0")
bazel_dep(name = "viareg", version = "1.0.0")
bazel_dep(name = "top", version = "1.0.0")
single_version_override(module_name = "pinned", version = "2.0.0")
multiple_version_override(module_name = "multi", versions = ["1.0.0", "2.0.0"])
single_version_override(module_name = "viareg", registry = "` + (&url.URL{Scheme: "file", Path: filepath.ToSlash(other)}).String() + `")
local_path_override(module_name = "inner", path = "../inner")
`, "inner/MODULE.bazel": "module(name = \"inner\")\n"}
	stdout, err := runDownloadIn(t, files, registryDir)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Downloaded pinned@2.0.0")
	assert.NotContains(t, stdout, "pinned@1.0.0", "the pin replaces the version before discovery")
	assert.Contains(t, stdout, "Downloaded multi@1.0.0")
	assert.Contains(t, stdout, "Downloaded multi@2.0.0")
	assert.Contains(t, stdout, "Downloaded top@1.0.0")
	assert.Contains(t, stdout, "Downloaded leaf@1.0.0", "a dependency of a module from another registry comes from this one")
	assert.Contains(t, stdout, "Skipping viareg: overridden (single_version_registry) at MODULE.bazel:8:1; "+
		"the override names another registry, and the cache holds only the modules of the one it downloads from\n")
	assert.Contains(t, stdout, "Skipping inner: overridden (local_path) at MODULE.bazel:9:1; its source does not come from a registry\n")
	assert.NotContains(t, stdout, "Downloaded inner@")
	assert.NotContains(t, stdout, "Downloaded viareg@")
	assert.Equal(t, 2, strings.Count(stdout, "Skipping "), "a pin or multiple_version_override keeps its module in the registry")

	stdout, err = runDownloadIn(t, files, registryDir, "--format=json")
	require.NoError(t, err)
	var got downloadResult
	require.NoError(t, json.Unmarshal([]byte(stdout), &got))
	assert.Equal(t, []string{"leaf@1.0.0", "multi@1.0.0", "multi@2.0.0", "pinned@2.0.0", "top@1.0.0"}, got.Modules)
	assert.Equal(t, []string{"inner (local_path)", "viareg (single_version_registry)"}, got.Overridden)
}

// A module the registry cannot serve fails the download before anything is
// written, as it fails resolution.
func TestDownloadCmd_MissingModuleFailsBeforeDownloading(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"missing@1.0"}}},
	})
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte("module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0\")\n"), 0o644))
	t.Chdir(dir)
	cacheDir := filepath.Join(t.TempDir(), "cache")
	downloadAll, downloadFormat = false, "text"
	cmd := resetDownloadCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&bytes.Buffer{})
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{"--registry=" + registryDir})

	err := cmd.Execute()

	require.ErrorContains(t, err, `module "missing@1.0" is not in registry `)
	assert.Empty(t, stdout.String())
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules"))
}

// Bazel fetches 1.1.0+previous from the registry's 1.1.0 directory, and the
// cache is laid out the same way.
func TestDownloadCmd_BuildMetadataVersionUsesTheNormalizedDirectory(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"a": {Versions: []string{"1.1.0"}}})
	cacheDir := t.TempDir()
	downloadAll, downloadFormat = false, "text"
	cmd := resetDownloadCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{"--registry=" + registryDir, "a@1.1.0+previous"})

	require.NoError(t, cmd.Execute(), stdout.String())
	assert.FileExists(t, filepath.Join(cacheDir, "modules", "a", "1.1.0", "MODULE.bazel"))
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "a", "1.1.0+previous"))
}

// Named modules resolve as a project's dependencies do: their own overrides
// and dev dependencies do not apply, and every version discovery reads is
// downloaded, including two versions of one module asked for together.
func TestDownloadCmd_RequestedModulesResolveAsDependencies(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"m":       {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"dep@1.0"}}, DevDeps: map[string][]string{"1.0": {"devonly@1.0"}}},
		"dep":     {Versions: []string{"1.0", "2.0"}},
		"devonly": {Versions: []string{"1.0"}},
		"pair":    {Versions: []string{"1.0", "2.0"}},
	})
	moduleFile := filepath.Join(registryDir, "modules", "m", "1.0", "MODULE.bazel")
	content, err := os.ReadFile(moduleFile)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(moduleFile, append(content, []byte("single_version_override(module_name = \"dep\", version = \"2.0\")\n")...), 0o644))
	downloadAll, downloadFormat = false, "text"
	cmd := resetDownloadCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, t.TempDir())
	cmd.SetArgs([]string{"--registry=" + registryDir, "--format=json", "m@1.0", "pair@1.0", "pair@2.0"})

	require.NoError(t, cmd.Execute())

	var got downloadResult
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
	assert.Equal(t, []string{"dep@1.0", "m@1.0", "pair@1.0", "pair@2.0"}, got.Modules)
}

// A named module the registry cannot serve fails the command before
// anything is written, naming the requested modules.
func TestDownloadCmd_MissingRequestedModuleFails(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"a": {Versions: []string{"1.0"}}})
	cacheDir := filepath.Join(t.TempDir(), "cache")
	downloadAll, downloadFormat = false, "text"
	cmd := resetDownloadCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	setCacheDir(t, cacheDir)
	cmd.SetArgs([]string{"--registry=" + registryDir, "a@1.0", "x@9.9"})

	err := cmd.Execute()

	require.EqualError(t, err, `module "x@9.9" is not in registry `+registryDir+"\n"+
		"help: check its version in the requested module x@9.9, or in the module that requires it")
	assert.Empty(t, stdout.String())
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules"))
}

// Each named module resolves on its own, as in a project that depends on it
// alone: two versions at different compatibility levels, or two modules
// whose dependencies need different levels, are all cached, where one
// resolution would fail selection; a module both read is downloaded once.
func TestDownloadCmd_RequestedModulesResolveOnTheirOwn(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"cl":     {Versions: []string{"1.0", "2.0"}},
		"a":      {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"c@1.0"}}},
		"b":      {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"c@2.0"}}},
		"c":      {Versions: []string{"1.0", "2.0"}},
		"s1":     {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"shared@1.0"}}},
		"s2":     {Versions: []string{"1.0"}, Deps: map[string][]string{"1.0": {"shared@1.0"}}},
		"shared": {Versions: []string{"1.0"}},
	})
	for _, m := range []struct{ name, version, level string }{{"cl", "1.0", "1"}, {"cl", "2.0", "2"}, {"c", "1.0", "1"}, {"c", "2.0", "2"}} {
		require.NoError(t, os.WriteFile(filepath.Join(registryDir, "modules", m.name, m.version, "MODULE.bazel"),
			[]byte(`module(name = "`+m.name+`", version = "`+m.version+`", compatibility_level = `+m.level+`)`+"\n"), 0o644))
	}
	run := func(args ...string) downloadResult {
		downloadAll, downloadFormat = false, "text"
		cmd := resetDownloadCmd()
		var stdout bytes.Buffer
		cmd.SetOut(&stdout)
		setCacheDir(t, t.TempDir())
		cmd.SetArgs(append([]string{"--registry=" + registryDir, "--format=json"}, args...))
		require.NoError(t, cmd.Execute())
		var got downloadResult
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
		return got
	}

	assert.Equal(t, []string{"cl@1.0", "cl@2.0"}, run("cl@1.0", "cl@2.0").Modules)
	assert.Equal(t, []string{"a@1.0", "b@1.0", "c@1.0", "c@2.0"}, run("a@1.0", "b@1.0").Modules)
	// A module both resolutions read is downloaded once.
	shared := run("s1@1.0", "s2@1.0")
	assert.Equal(t, []string{"s1@1.0", "s2@1.0", "shared@1.0"}, shared.Modules)
	assert.Equal(t, 3, shared.Downloaded)
}

// A repository's .bz.toml must not choose where the shared cache is filled
// from: offline mode reads that cache as the default registry.
func TestDownloadCmd_RefusesAProjectRegistry(t *testing.T) {
	registryDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"rules_go": {Versions: []string{"0.50.1"}},
	})
	project := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(project, "MODULE.bazel"), []byte(`module(name = "app")`+"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(project, ".bz.toml"), []byte("[network]\nregistry = \""+registryDir+"\"\n"), 0o600))
	t.Chdir(project)
	resolved, err := filepath.EvalSymlinks(project)
	require.NoError(t, err)
	t.Setenv("BZ_REGISTRY", "")
	cacheDir := t.TempDir()
	setCacheDir(t, cacheDir)
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)

	cmd := resetDownloadCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"rules_go@0.50.1"})
	err = cmd.Execute()

	require.EqualError(t, err, "the registry "+registryDir+" is set by project config "+filepath.Join(resolved, ".bz.toml")+
		"; bz cache download fills the shared cache that offline mode reads as the default registry, so a project file cannot choose its source\n"+
		"help: pass --registry (or set BZ_REGISTRY) to download from it on purpose")
	assert.NoDirExists(t, filepath.Join(cacheDir, "modules", "rules_go"))

	cmd = resetDownloadCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"--registry=" + registryDir, "rules_go@0.50.1"})
	require.NoError(t, cmd.Execute())
	assert.FileExists(t, filepath.Join(cacheDir, "modules", "rules_go", "metadata.json"))
}
