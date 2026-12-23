package resolve

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gobzlmod "github.com/albertocavalcante/go-bzlmod"
	"github.com/albertocavalcante/go-bzlmod/bazeltools"
	"github.com/albertocavalcante/go-bzlmod/graph"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/display"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

func TestBazelVersion(t *testing.T) {
	tests := []struct {
		name, file, rc, env, flag string
		want, wantNote            string
	}{
		{name: "nothing set"},
		{name: "empty .bazelversion", file: "\n"},
		{name: "exact release", file: "8.4.0\n", want: "8.4.0"},
		{
			name: "release without exact data", file: "9.9.9\n", want: "9.9.9",
			wantNote: `note: .bazelversion names Bazel "9.9.9"; bz has no MODULE.tools data for it and uses the data for 9.1.0, ` +
				"so bazel_tools' dependencies may differ from what Bazel selects\n",
		},
		{
			name: "approximated flag", flag: "8.x", want: "8.x",
			wantNote: `note: --bazel-version names Bazel "8.x"; bz has no MODULE.tools data for it and uses the data for 8.6.0, ` +
				"so bazel_tools' dependencies may differ from what Bazel selects\n",
		},
		{name: "environment", env: "8.4.0", file: "7.4.1\n", want: "8.4.0"},
		{
			name: ".bazeliskrc beats .bazelversion", rc: "USE_BAZEL_VERSION=9.9.9\n", file: "7.4.1\n", want: "9.9.9",
			wantNote: `note: .bazeliskrc names Bazel "9.9.9"; bz has no MODULE.tools data for it and uses the data for 9.1.0, ` +
				"so bazel_tools' dependencies may differ from what Bazel selects\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.file != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".bazelversion"), []byte(tt.file), 0o644))
			}
			if tt.rc != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".bazeliskrc"), []byte(tt.rc), 0o644))
			}
			t.Setenv("USE_BAZEL_VERSION", tt.env)

			got, note, err := bazelVersion(tt.flag, "--bazel-version", dir)

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantNote, note)
		})
	}
}

// The home .bazeliskrc counts as for Bazelisk, which runs the release it
// selects; and an unreadable file is an error naming it.
func TestBazelVersionBazeliskrcLayers(t *testing.T) {
	t.Setenv("USE_BAZEL_VERSION", "")
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	require.NoError(t, os.WriteFile(filepath.Join(home, ".bazeliskrc"), []byte("USE_BAZEL_VERSION=8.4.0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".bazelversion"), []byte("7.4.1\n"), 0o644))

	got, _, err := bazelVersion("", "--bazel-version", dir)
	require.NoError(t, err)
	assert.Equal(t, "8.4.0", got)

	rc := filepath.Join(dir, ".bazeliskrc")
	require.NoError(t, os.Mkdir(rc, 0o755))
	_, _, err = bazelVersion("", "--bazel-version", dir)
	require.ErrorContains(t, err, "read the Bazel version: ")
	assert.ErrorContains(t, err, rc)
}

// A release with no MODULE.tools data: the help names the caller's flag, or
// the files when the command has none; through the flag itself it is an error.
func TestBazelVersionUnknownRelease(t *testing.T) {
	known := bazeltools.SupportedVersions()
	latest := known[len(known)-1]
	problem := `.bazelversion names Bazel "1.0.0", for which bz has no MODULE.tools data (it has ` + known[0] + " to " + latest + ")"
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".bazelversion"), []byte("1.0.0\n"), 0o644))
	t.Setenv("USE_BAZEL_VERSION", "")

	for flagName, help := range map[string]string{
		"--bazel-version": "pass --bazel-version with a release such as " + latest,
		"--release":       "pass --release with a release such as " + latest,
		"":                "set USE_BAZEL_VERSION, the one in .bazeliskrc, or .bazelversion to a release such as " + latest,
	} {
		got, note, err := bazelVersion("", flagName, dir)
		require.NoError(t, err)
		assert.Empty(t, got)
		assert.Equal(t, "note: "+problem+"\n"+
			"  bazel_tools' dependencies are left out, so some modules may be listed at lower versions than Bazel selects\n"+
			"  help: "+help+"\n", note, "flag name %q", flagName)
	}

	for _, flagName := range []string{"--bazel-version", "--release"} {
		_, _, err := bazelVersion("1.0.0", flagName, dir)
		require.EqualError(t, err, flagName+` names Bazel "1.0.0", for which bz has no MODULE.tools data (it has `+
			known[0]+" to "+latest+")\nhelp: pass a release such as "+latest)
	}
}

// Offline, the implicit default registry is served from bz's cache, but a
// registry the user named is refused: cache entries do not record their
// registry.
func TestResolverRegistryOffline(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home)
	for k, v := range map[string]string{
		"HOME": home, "USERPROFILE": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"BZ_OFFLINE": "", "BZ_REGISTRY": "",
	} {
		t.Setenv(k, v)
	}
	yes := true
	cli.Global = cli.Options{Offline: &yes}
	cli.ResetCachedConfig()
	t.Cleanup(func() { cli.Global = cli.Options{}; cli.ResetCachedConfig() })
	cacheDir := filepath.Join(home, ".cache", "bz")
	require.NoError(t, os.MkdirAll(cacheDir, 0o755))
	const registryURL = "https://registry.example"
	reg, err := registry.New(registryURL)
	require.NoError(t, err)

	_, _, err = resolverRegistry(Options{
		Command: "sbom", RegistryURL: registryURL, ExplicitRegistry: true,
		RegistrySource: bzconfig.Source{Layer: bzconfig.LayerProject, Origin: "/repo/.bz.toml"},
	}, reg)
	require.EqualError(t, err, "'bz sbom' requires network access and cannot run in offline mode\n"+
		"note: offline mode is set by flag --offline\n"+
		"note: the registry https://registry.example is set by project config /repo/.bz.toml, "+
		"and the bz cache does not record which registry its entries came from\n"+
		"help: run it without --offline")

	resolverURL, dir, err := resolverRegistry(Options{Command: "sbom", RegistryURL: registryURL}, reg)
	require.NoError(t, err)
	assert.Equal(t, cacheDir, dir)
	assert.Equal(t, fileURL(cacheDir), resolverURL)
}

func TestVersionlessDep(t *testing.T) {
	const help = "help: add a version, or override the module with git_override, archive_override, local_path_override " +
		"or a single_version_override that sets version"
	missing := func(at string) string {
		return at + ": bad bazel_dep on module 'a' with no version. Did you forget to specify a version, or a non-registry override?\n" + help
	}
	tests := []struct {
		name, module string
		includeDev   bool
		want         string
	}{
		{name: "versioned", module: `bazel_dep(name = "a", version = "1.0")`},
		{name: "computed version", module: "V = \"1.0\"\n" + `bazel_dep(name = "a", version = V)`},
		{name: "git override", module: `bazel_dep(name = "a")` + "\n" + `git_override(module_name = "a", remote = "https://example.com/a.git", commit = "abc")`},
		{name: "local_path override", module: `bazel_dep(name = "a")` + "\n" + `local_path_override(module_name = "a", path = "a")`},
		{name: "pinned", module: `bazel_dep(name = "a")` + "\n" + `single_version_override(module_name = "a", version = "1.0")`},
		{name: "computed pin", module: "V = \"1.0\"\n" + `bazel_dep(name = "a")` + "\n" + `single_version_override(module_name = "a", version = V)`},
		{name: "the root module itself", module: `bazel_dep(name = "m")`},
		{name: "dev dependency left out", module: `bazel_dep(name = "a", dev_dependency = True)`},
		{name: "absent", module: `bazel_dep(name = "a")`, want: missing("MODULE.bazel:2:1")},
		{name: "empty literal", module: `bazel_dep(name = "a", version = "")`, want: missing("MODULE.bazel:2:1")},
		{name: "dev dependency resolved", module: `bazel_dep(name = "a", dev_dependency = True)`, includeDev: true, want: missing("MODULE.bazel:2:1")},
		{
			name: "registry-only override", module: `bazel_dep(name = "a")` + "\n" + `single_version_override(module_name = "a", registry = "https://example.com")`,
			want: missing("MODULE.bazel:2:1"),
		},
		{
			name: "multiple_version_override", module: `bazel_dep(name = "a")` + "\n" + `multiple_version_override(module_name = "a", versions = ["1.0", "2.0"])`,
			want: missing("MODULE.bazel:2:1"),
		},
		{name: "included file", module: `include("//d:x.MODULE.bazel")`, want: missing("d/x.MODULE.bazel:1:1")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "d"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "d", "x.MODULE.bazel"), []byte(`bazel_dep(name = "a")`+"\n"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "MODULE.bazel"), []byte("module(name = \"m\")\n"+tt.module+"\n"), 0o644))
			f, err := module.Load(filepath.Join(dir, "MODULE.bazel"))
			require.NoError(t, err)

			err = versionlessDep(f, tt.includeDev)

			if tt.want == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tt.want)
			}
		})
	}
}

// A file registry reaches the resolver at the path registry.New parsed, not
// the URL text minus "file://": localhost names this machine and a
// percent-escape is decoded.
func TestResolverRegistryFilePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my registry")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	slashed := filepath.ToSlash(dir)
	escaped := (&url.URL{Path: slashed}).EscapedPath()
	for _, raw := range []string{
		"file://" + escaped,
		"file://localhost" + escaped,
		dir,
	} {
		reg, err := registry.New(raw)
		require.NoError(t, err, raw)

		resolverURL, cacheDir, err := resolverRegistry(Options{Command: "sbom", RegistryURL: raw}, reg)

		require.NoError(t, err, raw)
		assert.Empty(t, cacheDir, raw)
		assert.Equal(t, fileURL(dir), resolverURL, raw)
	}
}

func TestFileURL(t *testing.T) {
	for in, want := range map[string]string{
		"/opt/my registry":        "file:///opt/my%20registry",
		`\\server\share\registry`: "file://server/share/registry",
		`\\server\share\a b`:      "file://server/share/a%20b",
	} {
		assert.Equal(t, want, fileURL(in), in)
	}
}

// Allowed yanked versions are read as Bazel's parseAllowedYankedVersions
// reads them: the environment first, then each flag value, comma-separated,
// with "all" allowing every version.
func TestParseAllowedYankedVersions(t *testing.T) {
	const nameRule = "valid names must 1) only contain lowercase letters (a-z), digits (0-9), dots (.), hyphens (-), " +
		"and underscores (_); 2) begin with a lowercase letter; 3) end with a lowercase letter or digit"
	tests := []struct {
		name, env string
		flags     []string
		want      []string
		wantErr   string
	}{
		{name: "none"},
		{name: "env and flags", env: "a@1.0", flags: []string{"b@2.0,c@3.0", ""}, want: []string{"a@1.0", "b@2.0", "c@3.0"}},
		{name: "empty entries", flags: []string{",a@1.0,,"}, want: []string{"a@1.0"}},
		{name: "all in a flag", env: "a@1.0", flags: []string{"b@2.0,all"}, want: []string{"all"}},
		{name: "all in the environment", env: "all", flags: []string{"not a key"}, want: []string{"all"}},
		{name: "empty version", flags: []string{"a@"}, want: []string{"a@"}},
		{
			name: "no @", flags: []string{"a"},
			wantErr: "parsing command line flag --allow-yanked-versions=a failed, module versions must be of the form '<module name>@<version>'",
		},
		{
			name: "bad name in the environment", env: "A@1.0",
			wantErr: "parsing environment variable BZLMOD_ALLOW_YANKED_VERSIONS=A@1.0 failed, invalid module name 'A': " + nameRule,
		},
		{
			name: "bad version", flags: []string{"a@1..0"},
			wantErr: "parsing command line flag --allow-yanked-versions=a@1..0 failed, invalid version specified for module: 1..0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseAllowedYankedVersions(tt.env, tt.flags, "--allow-yanked-versions")
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestYankedError(t *testing.T) {
	err := yankedError(&gobzlmod.YankedVersionsError{Modules: []gobzlmod.ModuleToResolve{
		{Name: "a", Version: "1.0", YankReason: "bad\x1b[2Jrelease"},
		{Name: "b", Version: "2.0", YankReason: "x"},
	}}, "--allow-yanked-versions")
	assert.Equal(t, "Yanked version detected in your resolved dependency graph: a@1.0, for the reason: "+display.Escape("bad\x1b[2Jrelease")+".\n"+
		"Yanked versions may contain serious vulnerabilities and should not be used. To fix this, use a bazel_dep on a newer "+
		"version of this module. To continue using this version, allow it using the --allow-yanked-versions flag or the "+
		"BZLMOD_ALLOW_YANKED_VERSIONS env variable.\nnote: 1 more selected version is yanked: b@2.0", err.Error())
	assert.NotContains(t, err.Error(), "\x1b")

	err = yankedError(&gobzlmod.YankedVersionsError{Modules: []gobzlmod.ModuleToResolve{
		{Name: "a", Version: "1.0"}, {Name: "b", Version: "2.0"}, {Name: "c", Version: "3.0"},
	}}, "--allow-yanked-versions")
	assert.True(t, strings.HasSuffix(err.Error(), "\nnote: 2 more selected versions are yanked: b@2.0, c@3.0"), err.Error())
}

// YankedNote names selected yanked versions that were not allowed, with the
// registry's reason escaped, and versions whose metadata could not be read.
func TestYankedNote(t *testing.T) {
	result := &Result{ResolutionList: &gobzlmod.ResolutionList{Modules: []gobzlmod.ModuleToResolve{
		{Name: "a", Version: "1.0", Yanked: true, YankReason: "bad\x1b[2Jrelease"},
		{Name: "b", Version: "2.0", Yanked: true},
		{Name: "c", Version: "3.0", Yanked: true, YankAllowed: true, YankReason: "allowed"},
		{Name: "d", Version: "4.0", MetadataError: "parse metadata for d: unexpected end of JSON input"},
		{Name: "e", Version: "5.0"},
	}}}
	assert.Equal(t, "note: 2 selected versions are yanked, so a Bazel build fails:\n"+
		"  a@1.0: "+display.Escape("bad\x1b[2Jrelease")+"\n"+
		"  b@2.0: no reason given\n"+
		"  help: depend on a newer version, or allow yanked versions with BZLMOD_ALLOW_YANKED_VERSIONS or Bazel's --allow_yanked_versions\n"+
		"note: yanked status unknown for 1 selected version, whose metadata.json could not be read:\n"+
		"  d@4.0: parse metadata for d: unexpected end of JSON input\n", result.YankedNote())

	result.Modules = result.Modules[1:2]
	assert.Equal(t, "note: 1 selected version is yanked, so a Bazel build fails:\n"+
		"  b@2.0: no reason given\n"+
		"  help: depend on a newer version, or allow yanked versions with BZLMOD_ALLOW_YANKED_VERSIONS or Bazel's --allow_yanked_versions\n", result.YankedNote())

	result.Modules = nil
	assert.Empty(t, result.YankedNote())
}

// RegistryModules lists the MODULE.bazel files read from the resolver's own
// registry, and nothing probed and missing, from another registry, or other
// than a module file.
func TestRegistryModules(t *testing.T) {
	hash := "0123"
	result := &Result{resolverURL: "file:///reg/", ResolutionList: &gobzlmod.ResolutionList{RegistryFileHashes: map[string]*string{
		"file:///reg/modules/b/2.0/MODULE.bazel":           &hash,
		"file:///reg/modules/a/1.0/MODULE.bazel":           &hash,
		"file:///reg/modules/a/1.0/source.json":            &hash,
		"file:///reg/modules/c/1.0/MODULE.bazel":           nil,
		"file:///reg/bazel_registry.json":                  &hash,
		"https://other.example/modules/d/1.0/MODULE.bazel": &hash,
		"file:///registry/modules/e/1.0/MODULE.bazel":      &hash,
	}}}

	assert.Equal(t, []graph.ModuleKey{{Name: "a", Version: "1.0"}, {Name: "b", Version: "2.0"}}, result.RegistryModules())
}

// Bazel reads a module at 1.1.0+previous from the registry's modules/a/1.1.0
// directory, so a project that depends on it resolves against a registry that
// stores it there (go-bzlmod builds the path from the normalized version).
func TestRunReadsBuildMetadataVersionsFromTheNormalizedDirectory(t *testing.T) {
	registryDir := t.TempDir()
	versionDir := filepath.Join(registryDir, "modules", "a", "1.1.0")
	require.NoError(t, os.MkdirAll(versionDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(versionDir, "MODULE.bazel"), []byte(`module(name = "a", version = "1.1.0")`+"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(versionDir, "source.json"), []byte(`{"url": "https://example.com/a.tar.gz", "integrity": "sha256-AAAA"}`), 0o644))
	workspace := t.TempDir()
	path := filepath.Join(workspace, "MODULE.bazel")
	require.NoError(t, os.WriteFile(path, []byte(`module(name = "m")`+"\n"+`bazel_dep(name = "a", version = "1.1.0+previous")`+"\n"), 0o644))
	f, err := module.Load(path)
	require.NoError(t, err)
	t.Setenv("USE_BAZEL_VERSION", "")

	result, err := Run(t.Context(), f, Options{Command: "sbom", RegistryURL: registryDir, ExplicitRegistry: true})

	require.NoError(t, err)
	versions := make([]string, 0, len(result.Modules))
	for _, m := range result.Modules {
		if m.Name == "a" {
			versions = append(versions, m.Version)
		}
	}
	assert.Equal(t, []string{"1.1.0+previous"}, versions)
}

// Options.Cache reads bz's cache online as well as offline, takes a cache
// directory that does not exist as empty, and does not refuse a registry the
// user named, since the cache is what is checked.
func TestResolverRegistryCache(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "absent")
	for k, v := range map[string]string{"BZ_OFFLINE": "", "BZ_REGISTRY": "", bzconfig.EnvCacheDir: cacheDir} {
		t.Setenv(k, v)
	}
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)
	const registryURL = "https://registry.example"
	reg, err := registry.New(registryURL)
	require.NoError(t, err)
	opts := Options{
		Command: "cache verify", RegistryURL: registryURL, ExplicitRegistry: true, Cache: true,
		RegistrySource: bzconfig.Source{Layer: bzconfig.LayerProject, Origin: "/repo/.bz.toml"},
	}

	resolverURL, dir, err := resolverRegistry(opts, reg)
	require.NoError(t, err, "a missing cache directory is an empty cache")
	assert.Equal(t, cacheDir, dir)
	assert.Equal(t, fileURL(cacheDir), resolverURL)

	fileReg, err := registry.New(t.TempDir())
	require.NoError(t, err)
	_, dir, err = resolverRegistry(opts, fileReg)
	require.NoError(t, err)
	assert.Equal(t, cacheDir, dir, "a file registry does not stand in for the cache")
}

// In the cache, a missing file is a CacheMissError that names its module, and
// a file the resolver cannot parse gets help that points at the cache.
func TestResolveErrorInTheCache(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache")
	for _, opts := range []Options{
		{Command: "mod graph", RegistryURL: registry.DefaultBCR},
		{Command: "cache verify", RegistryURL: registry.DefaultBCR, Cache: true},
	} {
		err := resolveError(&gobzlmod.RegistryError{StatusCode: 404, ModuleName: "a", Version: "1.0+b",
			URL: fileURL(filepath.Join(cacheDir, "modules", "a", "1.0", "MODULE.bazel"))},
			nil, "MODULE.bazel", opts, fileURL(cacheDir), cacheDir)
		var miss *CacheMissError
		require.ErrorAs(t, err, &miss, opts.Command)
		assert.Equal(t, []graph.ModuleKey{{Name: "a", Version: "1.0"}}, miss.Modules)
		assert.Equal(t, registry.ModuleBazelFile, miss.File)
		where := "which offline mode reads instead of https://bcr.bazel.build"
		if opts.Cache {
			where = "which bz cache verify checks"
		}
		assert.Equal(t, `MODULE.bazel of module "a@1.0+b" is not in the bz cache at `+cacheDir+", "+where+"\n"+
			"help: run `bz cache download a@1.0+b` while online, then retry", err.Error())

		damaged := filepath.Join(cacheDir, "modules", "a", "1.0", "MODULE.bazel")
		err = resolveError(errors.New("fetch a@1.0: parse local module file "+damaged+": syntax error"),
			nil, "MODULE.bazel", opts, fileURL(cacheDir), cacheDir)
		assert.Equal(t, "cannot resolve the dependencies in MODULE.bazel: fetch a@1.0: parse local module file "+damaged+": syntax error\n"+
			"help: a file in the bz cache at "+cacheDir+" may be damaged; run `bz cache download` while online to replace it", err.Error())
	}

	// A file registry an override names, even one beside the cache, answers
	// for itself: download would not fetch its modules.
	other := filepath.Join(filepath.Dir(cacheDir), "cache-other")
	err := resolveError(&gobzlmod.RegistryError{StatusCode: 404, ModuleName: "a", Version: "1.0",
		URL: fileURL(filepath.Join(other, "modules", "a", "1.0", "MODULE.bazel"))},
		nil, "MODULE.bazel", Options{Command: "cache verify", RegistryURL: registry.DefaultBCR, Cache: true}, fileURL(cacheDir), cacheDir)
	var miss *CacheMissError
	require.False(t, errors.As(err, &miss), err)
	assert.Equal(t, `module "a@1.0" is not in registry `+fileURL(other)+"\n"+
		"help: check its version in MODULE.bazel, or in the module that requires it", err.Error())

	err = resolveError(errors.New("resolve override for loc: stat /p/loc: no such file or directory"),
		nil, "MODULE.bazel", Options{Command: "cache verify", Cache: true}, fileURL(cacheDir), cacheDir)
	assert.Equal(t, "cannot resolve the dependencies in MODULE.bazel: resolve override for loc: stat /p/loc: no such file or directory", err.Error(),
		"reading the cache needs no network, so no reachability help")
}

// specialCacheNames are cache directory names that a URL would encode:
// go-bzlmod writes the URL of a missing local file without encoding them.
func specialCacheNames() []string {
	names := []string{"hash#x", "pct%41x", "pct%zz", "a space"}
	if runtime.GOOS != "windows" {
		names = append(names, "q?x")
	}
	return names
}

// goBzlmodFileURL is the URL go-bzlmod's pathToFileURL gives a local file:
// "file://" and the slashed path, unencoded.
func goBzlmodFileURL(path string) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return "file://" + slashed
}

func TestInCache(t *testing.T) {
	for _, name := range specialCacheNames() {
		cacheDir := filepath.Join(t.TempDir(), name)
		file := filepath.Join(cacheDir, "modules", "b", "1.0.0", "MODULE.bazel")
		assert.True(t, inCache(goBzlmodFileURL(file), cacheDir), "raw URL in %q", name)
		assert.True(t, inCache(fileURL(file), cacheDir), "encoded URL in %q", name)
		assert.False(t, inCache(goBzlmodFileURL(filepath.Join(cacheDir+"-other", "modules", "b")), cacheDir), name)
		assert.False(t, inCache("https://example.com/modules/b/1.0.0/MODULE.bazel", cacheDir), name)
	}
	assert.False(t, inCache(goBzlmodFileURL("/x/modules/b"), ""))
}

// A module missing from a cache whose directory name a URL would encode is
// still reported as a cache miss, offline and with Options.Cache.
func TestRunReportsCacheMissesInSpecialCacheDirs(t *testing.T) {
	t.Setenv("USE_BAZEL_VERSION", "")
	t.Setenv("BZ_REGISTRY", "")
	workspace := t.TempDir()
	path := filepath.Join(workspace, "MODULE.bazel")
	require.NoError(t, os.WriteFile(path, []byte(`module(name = "m")`+"\n"+`bazel_dep(name = "a", version = "1.0.0")`+"\n"), 0o644))
	f, err := module.Load(path)
	require.NoError(t, err)
	for _, name := range specialCacheNames() {
		for _, cache := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cache=%v", name, cache), func(t *testing.T) {
				cacheDir := filepath.Join(t.TempDir(), name)
				versionDir := filepath.Join(cacheDir, "modules", "a", "1.0.0")
				require.NoError(t, os.MkdirAll(versionDir, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(versionDir, "MODULE.bazel"),
					[]byte(`module(name = "a", version = "1.0.0")`+"\n"+`bazel_dep(name = "b", version = "1.0.0")`+"\n"), 0o644))
				t.Setenv(bzconfig.EnvCacheDir, cacheDir)
				t.Setenv("BZ_OFFLINE", map[bool]string{false: "1", true: ""}[cache])
				cli.ResetCachedConfig()
				t.Cleanup(cli.ResetCachedConfig)

				_, err := Run(t.Context(), f, Options{Command: "mod graph", RegistryURL: registry.DefaultBCR, Cache: cache})

				var miss *CacheMissError
				require.ErrorAs(t, err, &miss)
				assert.Equal(t, []graph.ModuleKey{{Name: "b", Version: "1.0.0"}}, miss.Modules)
				assert.Contains(t, err.Error(), "help: run `bz cache download b@1.0.0` while online, then retry")
			})
		}
	}
}
