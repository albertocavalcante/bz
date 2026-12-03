package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/go-bzlmod/bazeltools"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestOfflineRegistryCommandsDoNotSendRequests(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	for _, command := range []struct {
		name string
		args func(*testing.T) []string
	}{
		{"registry ping", func(_ *testing.T) []string { return []string{"registry", "ping", server.URL} }},
		{"cache download", func(t *testing.T) []string {
			t.Setenv("BZ_CACHE_DIR", filepath.Join(t.TempDir(), "cache"))
			return []string{"cache", "download", "--registry", server.URL, "fixture@1.0.0"}
		}},
		{"sbom", func(_ *testing.T) []string { return []string{"--registry", server.URL, "sbom"} }},
		{"mod info", func(_ *testing.T) []string { return []string{"mod", "info", "fixture", "--registry", server.URL} }},
		{"mod sync HTTP origin", func(t *testing.T) []string {
			config, _ := writeSyncConfig(t, server.URL, `"fixture"`, "")
			content, err := os.ReadFile(config)
			require.NoError(t, err)
			// The published guide uses an HTTP origin.
			updated := strings.Replace(string(content), "bcr = registry.file(", "bcr = registry.http(", 1)
			require.NoError(t, os.WriteFile(config, []byte(updated), 0o644))
			return []string{"mod", "sync", "-f", config, "mirror"}
		}},
		{"mod sync HTTP destination", func(t *testing.T) []string {
			origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
				"fixture": {Versions: []string{"1.0.0"}},
			})
			config, dest := writeSyncConfig(t, origin, `"fixture"`, "")
			content, err := os.ReadFile(config)
			require.NoError(t, err)
			updated := strings.Replace(string(content), "mirror = registry.file("+quote(dest)+")",
				"mirror = registry.http_put("+quote(server.URL)+")", 1)
			require.NotEqual(t, string(content), updated)
			require.NoError(t, os.WriteFile(config, []byte(updated), 0o644))
			return []string{"mod", "sync", "-f", config, "mirror"}
		}},
	} {
		for _, mode := range []string{"flag", "environment", "project config"} {
			t.Run(command.name+"/"+mode, func(t *testing.T) {
				syncEnv(t)
				writeOfflineTestModule(t)
				args := command.args(t)
				switch mode {
				case "flag":
					args = append([]string{"--offline"}, args...)
				case "environment":
					t.Setenv("BZ_OFFLINE", "1")
				case "project config":
					require.NoError(t, os.WriteFile(".bzconfig.toml", []byte("[network]\nmode = \"offline\"\n"), 0o644))
				}
				before := requests.Load()
				stdout, stderr, code := runCLI(t, args...)
				assert.Equal(t, before, requests.Load(), "offline CLI contacted the HTTP registry")
				assert.NotEqual(t, 0, code, "stdout=%q", stdout)
				assert.Contains(t, stderr, "offline")
			})
		}
	}
}

type offlineTestTransport struct {
	requests atomic.Int64
}

func (transport *offlineTestTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	transport.requests.Add(1)
	return nil, os.ErrPermission
}

func TestOfflineRegistryCommandsDefaultHost(t *testing.T) {
	syncEnv(t)
	writeOfflineTestModule(t)
	transport := &offlineTestTransport{}
	original := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original })

	for _, args := range [][]string{
		{"--offline", "registry", "ping"},
		{"--offline", "cache", "download", "fixture@1.0.0"},
		{"--offline", "sbom"},
		{"--offline", "mod", "graph"},
		{"--offline", "mod", "why", "fixture"},
		{"--offline", "mod", "info", "fixture"},
	} {
		stdout, stderr, code := runCLI(t, args...)
		assert.NotEqual(t, 0, code, "args=%v stdout=%q", args, stdout)
		assert.Contains(t, stderr, "offline", "args=%v", args)
	}
	assert.Zero(t, transport.requests.Load(), "offline CLI attempted HTTP to the default registry")
}

func TestOfflineLocalRegistryCommands(t *testing.T) {
	syncEnv(t)
	writeOfflineTestModule(t)
	origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"fixture": {Versions: []string{"1.0.0"}},
	})
	config, _ := writeSyncConfig(t, origin, `"fixture"`, "")
	for _, args := range [][]string{
		{"--offline", "--registry", origin, "sbom"},
		{"--offline", "mod", "graph", "--registry", origin},
		{"--offline", "mod", "why", "fixture", "--registry", origin},
		{"--offline", "mod", "info", "fixture", "--registry", origin},
		{"--offline", "cache", "download", "--registry", origin, "fixture@1.0.0"},
		{"--offline", "mod", "sync", "-f", config, "mirror"},
		{"--offline", "mod", "sync", "-f", config, "--list"},
	} {
		stdout, stderr, code := runCLI(t, args...)
		assert.Equal(t, 0, code, "args=%v stdout=%q stderr=%q", args, stdout, stderr)
	}
}

// Downloading a workspace's modules resolves it against the registry, which
// offline mode forbids, even when the module has no dependencies.
func TestOfflineCacheWithoutDependencies(t *testing.T) {
	syncEnv(t)
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte("module(name = \"empty\")\n"), 0o644))
	stdout, stderr, code := runCLI(t, "--offline", "cache", "download")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: 'bz cache download' requires network access and cannot run in offline mode\n"+
		"note: offline mode is set by flag --offline\nhelp: run it without --offline\n", stderr)
}

// bz cache download fills the cache with every module file an offline
// resolution of the workspace reads: an override's pin on a transitive
// module, a dev_dependency module, and the modules bazel_tools requires for
// the Bazel release.
func TestOfflineWorkspaceDownloadServesOfflineResolution(t *testing.T) {
	syncEnv(t)
	t.Setenv("USE_BAZEL_VERSION", "")
	mods := map[string]testutil.TestModule{
		"parent": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"child@1.0.0"}}},
		"child":  {Versions: []string{"1.0.0", "2.0.0"}},
		"tool":   {Versions: []string{"1.0.0"}},
	}
	for _, dep := range bazeltools.LookupDeps("8.4.0") {
		mods[dep.Name] = testutil.TestModule{Versions: []string{dep.Version}}
	}
	origin := testutil.SetupTestRegistry(t, mods)
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte("module(name = \"app\")\n"+
		"bazel_dep(name = \"parent\", version = \"1.0.0\")\n"+
		"bazel_dep(name = \"tool\", version = \"1.0.0\", dev_dependency = True)\n"+
		"single_version_override(module_name = \"child\", version = \"2.0.0\")\n"), 0o644))
	require.NoError(t, os.WriteFile(".bazelversion", []byte("8.4.0\n"), 0o644))
	_, stderr, code := runCLI(t, "cache", "download", "--registry", origin)
	require.Equal(t, 0, code, stderr)
	transport := &offlineTestTransport{}
	original := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original })

	stdout, stderr, code := runCLI(t, "--offline", "mod", "graph")

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "app\n├── parent@1.0.0\n│   └── child@2.0.0 (was 1.0.0) [overridden (single_version)]\n└── tool@1.0.0 (dev)\n", stdout)
	assert.Zero(t, transport.requests.Load(), "offline mod graph attempted HTTP")
}

func writeOfflineTestModule(t *testing.T) {
	t.Helper()
	const content = "module(name = \"example\")\nbazel_dep(name = \"fixture\", version = \"1.0.0\")\n"
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(content), 0o644))
}

// Offline, bz mod graph and bz mod why resolve the implicit default
// registry from bz's cache, as bz sbom does, and refuse a registry the user
// names.
func TestOfflineModGraphReadsCache(t *testing.T) {
	syncEnv(t)
	t.Setenv("USE_BAZEL_VERSION", "")
	origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"parent": {Versions: []string{"1.0.0"}, Deps: map[string][]string{"1.0.0": {"child@1.0.0"}}},
		"child":  {Versions: []string{"1.0.0"}},
	})
	project := "module(name = \"app\")\nbazel_dep(name = \"parent\", version = \"1.0.0\")\n"
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(project), 0o644))
	_, stderr, code := runCLI(t, "cache", "download", "--registry", origin)
	require.Equal(t, 0, code, stderr)
	transport := &offlineTestTransport{}
	original := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original })

	stdout, stderr, code := runCLI(t, "--offline", "mod", "graph")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "app\n└── parent@1.0.0\n    └── child@1.0.0\n", stdout)
	stdout, stderr, code = runCLI(t, "--offline", "mod", "why", "child")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "child is required by:\n  app -> parent@1.0.0 -> child@1.0.0\n", stdout)

	stdout, stderr, code = runCLI(t, "--offline", "mod", "graph", "--registry", "https://registry.example")
	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Equal(t, "Error: 'bz mod graph' requires network access and cannot run in offline mode\n"+
		"note: offline mode is set by flag --offline\nnote: the registry https://registry.example is set by flag --registry, and the bz cache does not record which registry its entries came from\nhelp: run it without --offline\n", stderr)
	assert.Zero(t, transport.requests.Load(), "offline mod graph attempted HTTP")
}

// Offline, an override that names a remote registry is refused before any
// request, naming the override and its registry, credentials hidden; one
// that names a file registry is read as usual.
func TestOfflineRefusesRemoteOverrideRegistry(t *testing.T) {
	syncEnv(t)
	t.Setenv("USE_BAZEL_VERSION", "")
	origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"parent": {Versions: []string{"1.0.0"}}})
	other := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"parent": {Versions: []string{"1.0.0"}}})
	project := "module(name = \"app\")\nbazel_dep(name = \"parent\", version = \"1.0.0\")\n"
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(project), 0o644))
	_, stderr, code := runCLI(t, "cache", "download", "--registry", origin)
	require.Equal(t, 0, code, stderr)
	transport := &offlineTestTransport{}
	original := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original })

	override := func(url string) string {
		return project + "single_version_override(module_name = \"parent\", registry = \"" + url + "\")\n"
	}
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(override("https://user:secret@registry.example/reg")), 0o644))
	for _, tt := range []struct {
		command string
		args    []string
	}{
		{"mod graph", []string{"mod", "graph"}},
		{"mod why", []string{"mod", "why", "parent"}},
		{"sbom", []string{"sbom"}},
	} {
		stdout, stderr, code := runCLI(t, append([]string{"--offline"}, tt.args...)...)
		assert.Equal(t, 1, code, tt.command)
		assert.Empty(t, stdout, tt.command)
		assert.Equal(t, "Error: 'bz "+tt.command+"' requires network access to read module \"parent\" from https://xxxxx@registry.example/reg, "+
			"which the single_version_override at MODULE.bazel:3:1 names, and cannot run in offline mode\n"+
			"note: offline mode is set by flag --offline\nhelp: run it without --offline\n", stderr, tt.command)
	}
	assert.Zero(t, transport.requests.Load(), "offline resolution reached the override's registry")

	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(override("https://bcr.bazel.build")), 0o644))
	_, stderr, code = runCLI(t, "--offline", "mod", "graph")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: 'bz mod graph' requires network access to read module \"parent\" from https://bcr.bazel.build, "+
		"which the single_version_override at MODULE.bazel:3:1 names, since bz's cache serves the default registry only when no override names it, "+
		"and cannot run in offline mode\nnote: offline mode is set by flag --offline\nhelp: run it without --offline\n", stderr)
	assert.Zero(t, transport.requests.Load())

	require.NoError(t, os.WriteFile("MODULE.bazel", []byte(override((&url.URL{Scheme: "file", Path: filepath.ToSlash(other)}).String())), 0o644))
	stdout, stderr, code := runCLI(t, "--offline", "mod", "graph")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, "app\n└── parent@1.0.0 [overridden (single_version_registry)]\n", stdout)
	assert.Zero(t, transport.requests.Load())
}

// Online, an unreachable override registry is not blamed on the default
// registry, and the help does not suggest offline mode, which refuses it.
func TestUnreachableOverrideRegistryHelp(t *testing.T) {
	syncEnv(t)
	t.Setenv("USE_BAZEL_VERSION", "")
	origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"parent": {Versions: []string{"1.0.0"}}})
	require.NoError(t, os.WriteFile("MODULE.bazel", []byte("module(name = \"app\")\nbazel_dep(name = \"parent\", version = \"1.0.0\")\n"+
		"single_version_override(module_name = \"parent\", registry = \"http://127.0.0.1:1/reg\")\n"), 0o644))

	stdout, stderr, code := runCLI(t, "mod", "graph", "--registry", origin)

	assert.Equal(t, 1, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "Error: cannot resolve the dependencies in ")
	assert.True(t, strings.HasSuffix(stderr, "\nhelp: check that the registries are reachable, including http://127.0.0.1:1/reg, "+
		"which the single_version_override at MODULE.bazel:3:1 names\n"), stderr)
}

func TestOfflineDefaultCacheReadback(t *testing.T) {
	syncEnv(t)
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	t.Setenv("home", os.Getenv("HOME"))
	cacheDir, _, err := cli.CacheDir()
	require.NoError(t, err)
	origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"parent": {Versions: []string{"1.0.0", "2.0.0"}, Deps: map[string][]string{"1.0.0": {"child@1.0.0"}}},
		"child":  {Versions: []string{"1.0.0"}},
	})
	stdout, stderr, code := runCLI(t, "cache", "download", "--registry", origin, "parent@1.0.0")
	require.Equalf(t, 0, code, "stdout=%s stderr=%s", stdout, stderr)
	transport := &offlineTestTransport{}
	original := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original })
	for _, name := range []string{"parent", "child"} {
		for _, coordinate := range []string{name, name + "@1.0.0"} {
			stdout, stderr, code = runCLI(t, "--offline", "mod", "info", coordinate, "--format=json")
			require.Equalf(t, 0, code, "coordinate=%s stdout=%s stderr=%s", coordinate, stdout, stderr)
			var result map[string]any
			require.NoError(t, json.Unmarshal([]byte(stdout), &result))
			require.Equal(t, name, result["name"])
			if strings.Contains(coordinate, "@") {
				require.Equal(t, "1.0.0", result["version"])
			}
		}
	}
	// Offline update must not select an uncached version from copied metadata.
	project := []byte("module(name = \"project\")\nbazel_dep(name = \"parent\", version = \"1.0.0\")\n")
	require.NoError(t, os.WriteFile("MODULE.bazel", project, 0o644))
	_, _, _ = runCLI(t, "--offline", "mod", "update", "parent")
	actual, err := os.ReadFile("MODULE.bazel")
	require.NoError(t, err)
	require.Equal(t, project, actual)
	// A configured remote cannot safely consume this unscoped cache.
	for _, args := range [][]string{
		{"--offline", "--registry", "http://example.invalid", "mod", "info", "parent"},
		{"--offline", "mod", "info", "missing"},
		{"--offline", "mod", "info", "parent@2.0.0"},
	} {
		_, stderr, code = runCLI(t, args...)
		require.NotEqual(t, 0, code)
		require.Contains(t, stderr, "not cached")
	}
	t.Setenv("BZ_REGISTRY", "http://example.invalid")
	_, stderr, code = runCLI(t, "--offline", "mod", "info", "parent")
	require.NotEqual(t, 0, code)
	require.Contains(t, stderr, "not cached")
	t.Setenv("BZ_REGISTRY", "")
	require.NoError(t, os.WriteFile(".bzconfig.toml", []byte("[network]\nregistry = \"http://example.invalid\"\n"), 0o644))
	_, stderr, code = runCLI(t, "--offline", "mod", "info", "parent")
	require.NotEqual(t, 0, code)
	require.Contains(t, stderr, "not cached")
	// Naming the default registry is not naming another one: its data is in the cache.
	require.NoError(t, os.WriteFile(".bzconfig.toml", []byte("[network]\nregistry = \"https://bcr.bazel.build\"\n"), 0o644))
	_, stderr, code = runCLI(t, "--offline", "mod", "info", "parent")
	require.Equal(t, 0, code, stderr)
	local := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"other": {Versions: []string{"3.0.0"}}})
	require.NoError(t, os.WriteFile(".bzconfig.toml", []byte("[network]\nregistry = "+strconv.Quote(local)+"\n"), 0o644))
	stdout, stderr, code = runCLI(t, "--offline", "mod", "info", "other@3.0.0", "--format=json")
	require.Equalf(t, 0, code, "stdout=%s stderr=%s", stdout, stderr)
	_, stderr, code = runCLI(t, "--offline", "mod", "info", "parent")
	require.NotEqual(t, 0, code)
	require.Contains(t, stderr, "not found")
	// The global flag takes precedence over project configuration.
	stdout, stderr, code = runCLI(t, "--offline", "--registry", origin, "mod", "info", "parent@1.0.0", "--format=json")
	require.Equalf(t, 0, code, "stdout=%s stderr=%s", stdout, stderr)
	require.NoError(t, os.Remove(".bzconfig.toml"))
	assert.Zero(t, transport.requests.Load())
	// Forcing online must contact the selected registry rather than mix origins.
	_, _, code = runCLI(t, "--offline=false", "mod", "info", "parent")
	require.NotEqual(t, 0, code)
	require.Positive(t, transport.requests.Load())
	before := transport.requests.Load()
	require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "modules", "parent", "metadata.json"), []byte("{"), 0o644))
	_, stderr, code = runCLI(t, "--offline", "mod", "info", "parent")
	require.NotEqual(t, 0, code)
	require.Contains(t, stderr, "parse metadata")
	assert.Equal(t, before, transport.requests.Load())
}

func TestOfflineInfoIsolatesConfiguredRegistryFromDefaultCache(t *testing.T) {
	syncEnv(t)
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	t.Setenv("home", os.Getenv("HOME"))
	origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"fixture": {Versions: []string{"1.0.0"}},
	})
	stdout, stderr, code := runCLI(t, "--registry", origin, "cache", "download", "fixture@1.0.0")
	require.Equalf(t, 0, code, "stdout=%s stderr=%s", stdout, stderr)
	_, stderr, code = runCLI(t, "--offline", "mod", "info", "fixture@1.0.0")
	require.Equal(t, 0, code, stderr)

	transport := &offlineTestTransport{}
	original := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original })
	local := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"fixture": {Versions: []string{"2.0.0"}},
	})
	const remote = "https://example.invalid"
	for _, tt := range []struct {
		name, system, user, project string
		wantLocal, wantCache        bool
	}{
		{name: "system remote", system: remote},
		{name: "system explicit default", system: registry.DefaultBCR, wantCache: true},
		{name: "user remote", user: remote},
		{name: "user explicit default", user: registry.DefaultBCR, wantCache: true},
		{name: "user local beats system", system: remote, user: local, wantLocal: true},
		{name: "project explicit default beats user local", user: local, project: registry.DefaultBCR, wantCache: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := func(url string) string {
				if url == "" {
					return ""
				}
				return "[network]\nregistry = " + strconv.Quote(url) + "\n"
			}
			_, userFile := configWorkspace(t, config(tt.project), config(tt.user))
			if tt.system != "" {
				env := bzconfig.OSEnvironment().Isolated(filepath.Dir(filepath.Dir(userFile)))
				env.SystemConfigPath = filepath.Join(t.TempDir(), "config.toml")
				require.NoError(t, os.WriteFile(env.SystemConfigPath, []byte(config(tt.system)), 0o600))
				// The test's system file is not root's, so its directory is trusted explicitly.
				env = env.WithEnv(map[string]string{"BZ_TRUSTED_CONFIG_DIRS": filepath.Dir(env.SystemConfigPath)})
				t.Cleanup(cli.SetEnvironment(env))
			}
			if tt.wantLocal {
				stdout, stderr, code := runCLI(t, "--offline", "mod", "info", "fixture@2.0.0", "--format=json")
				require.Equalf(t, 0, code, "stdout=%s stderr=%s", stdout, stderr)
				assert.Contains(t, stdout, `"2.0.0"`)
			}
			_, stderr, code := runCLI(t, "--offline", "mod", "info", "fixture@1.0.0")
			if tt.wantCache {
				require.Equal(t, 0, code, stderr)
				return
			}
			require.Equal(t, 1, code, stderr)
			if tt.wantLocal {
				assert.Contains(t, stderr, "not found")
			} else {
				assert.Contains(t, stderr, "not cached")
			}
		})
	}
	assert.Zero(t, transport.requests.Load())
}

// The removed flag and its hint are the same wherever it is written.
func TestRun_RemovedPreferOfflineFlagHasAHint(t *testing.T) {
	const want = "Error: unknown flag: --prefer-offline\n" +
		"help: --prefer-offline was removed; pass --offline=false to allow the network when offline mode is set elsewhere\n" +
		"Run 'bz mod list --help' for usage.\n"
	for _, args := range [][]string{{"--prefer-offline", "mod", "list"}, {"mod", "list", "--prefer-offline"}} {
		stdout, stderr, code := runCLI(t, args...)
		assert.Equal(t, 1, code, args)
		assert.Empty(t, stdout)
		assert.Equal(t, want, stderr, args)
	}
}

// Completion honours offline mode: neither the flag nor the variable lets it
// reach the registry.
func TestComplete_RespectsOfflineMode(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.NotFound(w, nil)
	}))
	defer server.Close()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte("module(name = \"m\")\n"), 0o644))
	t.Chdir(dir)
	t.Setenv("BZ_REGISTRY", server.URL)

	t.Run("control: online completion does reach the registry", func(t *testing.T) {
		requests.Store(0)
		runCLI(t, "__complete", "mod", "add", "rul")
		assert.Positive(t, requests.Load())
	})
	t.Run("flag", func(t *testing.T) {
		requests.Store(0)
		runCLI(t, "__complete", "--offline", "mod", "add", "rul")
		assert.Zero(t, requests.Load())
	})
	t.Run("environment", func(t *testing.T) {
		requests.Store(0)
		t.Setenv("BZ_OFFLINE", "1")
		runCLI(t, "__complete", "mod", "add", "rul")
		assert.Zero(t, requests.Load())
	})
	t.Run("project file", func(t *testing.T) {
		requests.Store(0)
		require.NoError(t, os.WriteFile(".bz.toml", []byte("[network]\nmode = \"offline\"\n"), 0o644))
		t.Cleanup(func() { _ = os.Remove(".bz.toml") })
		runCLI(t, "__complete", "mod", "add", "rul")
		assert.Zero(t, requests.Load())
	})
}
