package bzconfig

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setting describes how one setting is written in each layer, for the
// precedence matrix.
type setting struct {
	key Key
	// low, high and def are values in rendered string form; def is the
	// built-in default.
	low, high, def string
	toml           func(v string) string
	// userOrSystem marks a key a project file may not set.
	userOrSystem bool
	// env returns the variables that set v, or nil when the environment
	// cannot express v.
	env func(v string) map[string]string
	// flag returns the flag layer setting v, or false when flags cannot.
	flag func(v string) (Layer, bool)
	get  func(e *Effective) string
}

func quotedList(v string) string {
	if v == "" {
		return "[]"
	}
	parts := strings.Split(v, ",")
	for i, p := range parts {
		parts[i] = fmt.Sprintf("%q", p)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func modeEnv(v string) map[string]string {
	switch NetworkMode(v) {
	case NetworkModeOffline:
		return map[string]string{EnvOffline: "1"}
	default:
		return map[string]string{EnvOffline: "0"}
	}
}

func modeFlag(v string) (Layer, bool) {
	switch NetworkMode(v) {
	case NetworkModeOffline:
		return FlagLayer(ptr(true), ""), true
	default:
		return FlagLayer(ptr(false), ""), true
	}
}

const defaultTestCacheDir = "/home/u/.cache/bz"

func settings() []setting {
	return []setting{
		{
			key: KeyMode, low: "offline", high: "online", def: "online",
			toml: func(v string) string { return fmt.Sprintf("[network]\nmode = %q\n", v) },
			env:  modeEnv,
			flag: modeFlag,
			get:  func(e *Effective) string { return string(e.Network.Mode) },
		},
		{
			key: KeyRegistry, low: "https://low.example", high: "/srv/registry", def: DefaultRegistry,
			toml: func(v string) string { return fmt.Sprintf("[network]\nregistry = %q\n", v) },
			env:  func(v string) map[string]string { return map[string]string{EnvRegistry: v} },
			flag: func(v string) (Layer, bool) { return FlagLayer(nil, v), true },
			get:  func(e *Effective) string { return e.Network.Registry },
		},
		{
			key: KeyCacheDir, low: "/low/cache", high: "/high/cache", def: defaultTestCacheDir, userOrSystem: true,
			toml: func(v string) string { return fmt.Sprintf("[cache]\ndir = %q\n", v) },
			env:  func(v string) map[string]string { return map[string]string{EnvCacheDir: v} },
			get:  func(e *Effective) string { return e.Cache.Dir },
		},
		{
			key: KeyDisabled, low: "audit", high: "sbom,registry ping", def: "",
			toml: func(v string) string { return fmt.Sprintf("[commands]\ndisabled = %s\n", quotedList(v)) },
			env: func(v string) map[string]string {
				if v == "" {
					return map[string]string{EnvDisableCommands: ","} // separators only clear the list
				}
				return map[string]string{EnvDisableCommands: v}
			},
			get: func(e *Effective) string { return strings.Join(e.Commands.Disabled, ",") },
		},
	}
}

var fileLayers = map[LayerKind]string{LayerSystem: systemFile, LayerUser: userFile, LayerProject: projectFile}

// put writes value v of s into layer kind, returning the flag layer when
// kind is LayerFlag. ok is false when the layer cannot express v.
func put(f *fakeEnv, s setting, kind LayerKind, v string) (flags Layer, ok bool) {
	switch kind {
	case LayerSystem, LayerUser, LayerProject:
		if kind == LayerProject && s.userOrSystem {
			return Layer{}, false
		}
		f.files[fileLayers[kind]] += s.toml(v)
		return Layer{Kind: LayerFlag}, true
	case LayerEnv:
		if s.env == nil {
			return Layer{}, false
		}
		vars := s.env(v)
		if vars == nil {
			return Layer{}, false
		}
		for k, val := range vars {
			f.vars[k] = val
		}
		return Layer{Kind: LayerFlag}, true
	case LayerFlag:
		if s.flag == nil {
			return Layer{}, false
		}
		return s.flag(v)
	default:
		return Layer{}, false
	}
}

// TestLoad_PrecedenceMatrix checks every setting against every layer: a
// layer overrides all lower layers, and can set the value back to the
// built-in default.
func TestLoad_PrecedenceMatrix(t *testing.T) {
	targets := []LayerKind{LayerSystem, LayerUser, LayerProject, LayerEnv, LayerFlag}
	for _, s := range settings() {
		for _, target := range targets {
			for _, back := range []bool{false, true} {
				want := s.high
				name := fmt.Sprintf("%s/%s/overrides", s.key, target)
				if back {
					want = s.def
					name = fmt.Sprintf("%s/%s/sets-default", s.key, target)
				}
				t.Run(name, func(t *testing.T) {
					f := newFakeEnv()
					// Every layer below target sets the low value.
					for _, lower := range targets {
						if lower >= target {
							break
						}
						if lower == LayerFlag {
							continue
						}
						put(f, s, lower, s.low)
					}
					flags, ok := put(f, s, target, want)
					if !ok {
						t.Skipf("%s cannot express %q", target, want)
					}
					eff := mustLoad(t, f, flags)
					assert.Equal(t, want, s.get(eff))
					assert.Equal(t, target, eff.Source(s.key).Layer, "source of %s", s.key)
				})
			}
		}
	}
}

func TestLoad_DefaultsWhenNothingSet(t *testing.T) {
	f := newFakeEnv()
	eff := mustLoad(t, f, Layer{Kind: LayerFlag})
	for _, s := range settings() {
		assert.Equal(t, s.def, s.get(eff), "%s", s.key)
		assert.Equal(t, LayerDefault, eff.Source(s.key).Layer, "%s", s.key)
	}
	assert.Equal(t, "default", eff.Source(KeyMode).String())
}

// Regression: every file used to carry mode=online after per-file
// defaults, so a project file that set only an unrelated key switched a
// user's offline mode back to online.
func TestLoad_LowerLayerSurvivesUnrelatedHigherFile(t *testing.T) {
	f := newFakeEnv()
	f.files[userFile] = "[network]\nmode = \"offline\"\n"
	f.files[projectFile] = "[commands]\ndisabled = [\"audit\"]\n"

	eff := mustLoad(t, f, Layer{Kind: LayerFlag})
	assert.Equal(t, NetworkModeOffline, eff.Network.Mode)
	assert.Equal(t, Source{Layer: LayerUser, Origin: userFile}, eff.Source(KeyMode))
	assert.Equal(t, []string{"audit"}, eff.Commands.Disabled)
	assert.Equal(t, Source{Layer: LayerProject, Origin: projectFile}, eff.Source(KeyDisabled))
}

// Regression: merge skipped values equal to the default, so a project file
// could not set the registry back to the default.
func TestLoad_HigherLayerSetsValueBackToDefault(t *testing.T) {
	f := newFakeEnv()
	f.files[userFile] = "[network]\nregistry = \"https://mirror.example\"\nmode = \"offline\"\n"
	f.files[projectFile] = fmt.Sprintf("[network]\nregistry = %q\nmode = \"online\"\n", DefaultRegistry)

	eff := mustLoad(t, f, Layer{Kind: LayerFlag})
	assert.Equal(t, DefaultRegistry, eff.Network.Registry)
	assert.Equal(t, NetworkModeOnline, eff.Network.Mode)
	for _, k := range []Key{KeyRegistry, KeyMode} {
		assert.Equal(t, LayerProject, eff.Source(k).Layer, "%s", k)
	}
}

func TestLoad_FlagModeBeatsConfigAndEnvMode(t *testing.T) {
	tests := []struct {
		name       string
		file       string
		vars       map[string]string
		flags      Layer
		want       NetworkMode
		wantOrigin string
	}{
		{
			name:  "config offline, --offline=false",
			file:  "[network]\nmode = \"offline\"\n",
			flags: FlagLayer(ptr(false), ""), want: NetworkModeOnline, wantOrigin: "--offline=false",
		},
		{
			name:  "config online, --offline",
			file:  "[network]\nmode = \"online\"\n",
			flags: FlagLayer(ptr(true), ""), want: NetworkModeOffline, wantOrigin: "--offline",
		},
		{
			name: "BZ_OFFLINE=1, --offline=false",
			vars: map[string]string{EnvOffline: "1"}, flags: FlagLayer(ptr(false), ""),
			want: NetworkModeOnline, wantOrigin: "--offline=false",
		},
		{
			name: "BZ_OFFLINE=0 beats a project offline mode",
			file: "[network]\nmode = \"offline\"\n",
			vars: map[string]string{EnvOffline: "0"}, flags: Layer{Kind: LayerFlag},
			want: NetworkModeOnline, wantOrigin: EnvOffline,
		},
		{
			name: "BZ_OFFLINE empty or blank leaves the config in force",
			file: "[network]\nmode = \"offline\"\n",
			vars: map[string]string{EnvOffline: "  "}, flags: Layer{Kind: LayerFlag},
			want: NetworkModeOffline, wantOrigin: projectFile,
		},
		{
			name: "no flag leaves BZ_OFFLINE in force",
			vars: map[string]string{EnvOffline: "1"}, flags: FlagLayer(nil, ""),
			want: NetworkModeOffline, wantOrigin: EnvOffline,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeEnv()
			if tt.file != "" {
				f.files[projectFile] = tt.file
			}
			for k, v := range tt.vars {
				f.vars[k] = v
			}
			eff := mustLoad(t, f, tt.flags)
			assert.Equal(t, tt.want, eff.Network.Mode)
			assert.Equal(t, tt.wantOrigin, eff.Source(KeyMode).Origin)
		})
	}
}

func TestLoad_InvalidValuesNameTheirSource(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		vars    map[string]string
		wantSub []string
	}{
		{name: "mode", file: "[network]\nmode = \"ofline\"\n", wantSub: []string{"ofline", "user config " + userFile}},
		{name: "empty registry", file: "[network]\nregistry = \"\"\n", wantSub: []string{"empty registry", userFile}},
		{name: "wrong type", file: "[network]\nmode = 1\n", wantSub: []string{userFile}},
		{name: "malformed", file: "[network\n", wantSub: []string{userFile}},
		{name: "bad bool env", vars: map[string]string{EnvOffline: "ture"}, wantSub: []string{EnvOffline, "ture"}},
		{name: "relative registry", file: "[network]\nregistry = \"foo\"\n", wantSub: []string{`"foo"`, userFile}},
		{name: "registry without host", file: "[network]\nregistry = \"https://\"\n", wantSub: []string{"missing host"}},
		{name: "bad registry env", vars: map[string]string{EnvRegistry: "bcr.example"}, wantSub: []string{"environment BZ_REGISTRY"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeEnv()
			if tt.file != "" {
				f.files[userFile] = tt.file
			}
			for k, v := range tt.vars {
				f.vars[k] = v
			}
			_, _, err := Load(f.env(), Layer{Kind: LayerFlag})
			require.Error(t, err)
			for _, sub := range tt.wantSub {
				assert.Contains(t, err.Error(), sub)
			}
		})
	}
}

func TestLoad_AcceptedRegistryForms(t *testing.T) {
	for _, reg := range []string{"https://bcr.bazel.build", "http://internal:8080/bcr", "file:///opt/registry", "/opt/registry", `C:\registry`, "D:/registry"} {
		f := newFakeEnv()
		f.files[projectFile] = fmt.Sprintf("[network]\nregistry = %q\n", reg)
		eff := mustLoad(t, f, Layer{Kind: LayerFlag})
		assert.Equal(t, reg, eff.Network.Registry)
	}
}

func TestLoad_DisabledEntriesFromFilesAreTrimmed(t *testing.T) {
	f := newFakeEnv()
	f.files[projectFile] = "[commands]\ndisabled = [\" audit \", \"\", \"registry ping\"]\n"
	eff := mustLoad(t, f, Layer{Kind: LayerFlag})
	assert.Equal(t, []string{"audit", "registry ping"}, eff.Commands.Disabled)
}

func TestParseFile_UnknownKeysAreWarnings(t *testing.T) {
	const where = "project config /work/proj/.bz.toml: "
	many := ""
	for i := range 12 {
		many += fmt.Sprintf("k%02d = 1\n", i)
	}
	tests := []struct {
		name string
		data string
		want []string
	}{
		{
			name: "misspelt key", data: "[network]\nregistery = \"https://typo.example\"\n",
			want: []string{where + `unknown key "network.registery" ignored` + "\n" + `help: did you mean "network.registry"?`},
		},
		{
			name: "misspelt table, keys below it not repeated", data: "[comands]\ndisabled = [\"audit\"]\n",
			want: []string{where + `unknown key "comands" ignored` + "\n" + `help: did you mean "commands"?`},
		},
		{name: "no near miss", data: "colour = \"red\"\n", want: []string{where + `unknown key "colour" ignored`}},
		{name: "edit distance 3 gets no suggestion", data: "[network]\nmodexyz = 1\n", want: []string{where + `unknown key "network.modexyz" ignored`}},
		{
			name: "top-level key named like a table key", data: "registry = \"https://r.example\"\n",
			want: []string{where + `unknown key "registry" ignored` + "\n" + `help: did you mean "network.registry"?`},
		},
		{
			name: "repeated array of tables warns once", data: "[[comands]]\nx = 1\n[[comands]]\nx = 2\n",
			want: []string{where + `unknown key "comands" ignored` + "\n" + `help: did you mean "commands"?`},
		},
		{
			name: "removed keys", data: "[network]\ntimeout = \"30s\"\nfallback_registries = []\n[cache]\nttl = \"24h\"\n",
			want: []string{
				where + `unknown key "network.timeout" ignored` + "\nhelp: network.timeout was removed and never had an effect; delete it",
				where + `unknown key "network.fallback_registries" ignored` + "\nhelp: network.fallback_registries was removed and never had an effect; delete it",
				where + `unknown key "cache.ttl" ignored` + "\nhelp: cache.ttl was removed and never had an effect; delete it",
			},
		},
		{name: "control characters are escaped", data: "\"a\\u001bb\" = 1\n", want: []string{where + `unknown key "a\x1bb" ignored`}},
		{
			name: "long keys are truncated", data: strings.Repeat("k", 100) + " = 1\n",
			want: []string{where + `unknown key "` + strings.Repeat("k", 63) + `…" ignored`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, warnings, err := ParseFile(LayerProject, projectFile, []byte(tt.data), "/home/u")
			require.NoError(t, err)
			assert.Equal(t, tt.want, warnings)
		})
	}
	t.Run("at most ten per file", func(t *testing.T) {
		_, warnings, err := ParseFile(LayerProject, projectFile, []byte(many), "/home/u")
		require.NoError(t, err)
		require.Len(t, warnings, 11)
		assert.Equal(t, where+`unknown key "k09" ignored`, warnings[9])
		assert.Equal(t, where+"2 more unknown keys ignored", warnings[10])

		_, warnings, err = ParseFile(LayerProject, projectFile, []byte(many[:strings.LastIndex(many, "k11")]), "/home/u")
		require.NoError(t, err)
		require.Len(t, warnings, 11)
		assert.Equal(t, where+"1 more unknown key ignored", warnings[10])
	})
}

func TestParseFile_NoWarningsForKnownKeys(t *testing.T) {
	data := "[network]\nmode = \"online\"\nregistry = \"https://r.example\"\n[cache]\ndir = \"/c\"\n[commands]\ndisabled = []\n"
	_, warnings, err := ParseFile(LayerUser, userFile, []byte(data), "/home/u")
	require.NoError(t, err)
	assert.Empty(t, warnings)
}

func TestLoad_TrustedConfigDirsWarningsAreReported(t *testing.T) {
	f := newFakeEnv()
	f.files[projectFile] = "[network]\nmode = \"online\"\n"
	f.vars[EnvTrustedConfigDirs] = "/missing"
	_, warnings, err := Load(f.env(), Layer{Kind: LayerFlag})
	require.NoError(t, err)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], `"/missing" does not exist`)
}

func TestParseFile_EnvAllowIsReadOnlyFromTheUserConfig(t *testing.T) {
	t.Parallel()
	const data = "[starlark]\nenv_allow = [\"REGISTRY_TOKEN\", \"GITHUB_TOKEN\"]\n"

	layer, warnings, err := ParseFile(LayerUser, "/home/u/.config/bz/config.toml", []byte(data), "/home/u")
	require.NoError(t, err)
	assert.Empty(t, warnings)
	assert.Equal(t, []string{"REGISTRY_TOKEN", "GITHUB_TOKEN"}, *layer.Settings.EnvAllow)

	for _, kind := range []LayerKind{LayerProject, LayerSystem} {
		_, _, err = ParseFile(kind, "/work/proj/.bz.toml", []byte(data), "/home/u")
		require.EqualError(t, err, kind.String()+" /work/proj/.bz.toml: [starlark] env_allow is only read from the user config\n"+
			"help: remove it here and list the variables in your user config, which is outside any repository", kind.String())
	}
}

func TestParseFile_EnvAllowRejectsOddNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"", "1ABC", "A-B", "A B", "A=B", "A\x1b"} {
		_, _, err := ParseFile(LayerUser, "/c.toml", []byte("[starlark]\nenv_allow = ["+strconv.Quote(name)+"]\n"), "/home/u")
		require.EqualError(t, err, "user config /c.toml: [starlark] env_allow entry "+strconv.Quote(name)+" is not an environment variable name\n"+
			"help: use names such as \"REGISTRY_TOKEN\" (letters, digits and underscores, not starting with a digit)")
	}
}

func TestMerge_EnvAllowComesFromTheUserLayer(t *testing.T) {
	t.Parallel()
	names := []string{"REGISTRY_TOKEN"}
	eff, err := Merge(Defaults("/cache"), Layer{Kind: LayerUser, Origin: "/u.toml", Settings: Settings{EnvAllow: &names}})
	require.NoError(t, err)
	assert.Equal(t, names, eff.Starlark.EnvAllow)
	assert.Equal(t, LayerUser, eff.Source(KeyEnvAllow).Layer)

	eff, err = Merge(Defaults("/cache"))
	require.NoError(t, err)
	assert.Empty(t, eff.Starlark.EnvAllow)
}

func ptr[T any](v T) *T { return &v }

func TestFlagLayer_OfflineIsTriState(t *testing.T) {
	assert.Nil(t, FlagLayer(nil, "").Settings.Mode, "an absent flag sets nothing")

	on := FlagLayer(ptr(true), "")
	require.NotNil(t, on.Settings.Mode)
	assert.Equal(t, NetworkModeOffline, *on.Settings.Mode)
	assert.Equal(t, "flag --offline", on.source(KeyMode).String())

	off := FlagLayer(ptr(false), "")
	require.NotNil(t, off.Settings.Mode)
	assert.Equal(t, NetworkModeOnline, *off.Settings.Mode)
	assert.Equal(t, "flag --offline=false", off.source(KeyMode).String())
}

func TestConfigMode_InvalidValueMessages(t *testing.T) {
	load := func(mode string) error {
		f := newFakeEnv()
		f.files[projectFile] = "[network]\nmode = \"" + mode + "\"\n"
		f.files["/work/proj/MODULE.bazel"] = ""
		f.wd = "/work/proj"
		_, _, err := Load(f.env(), Layer{})
		return err
	}
	const tail = ` in project config ` + projectFile + ` (want "online" or "offline")`

	assert.EqualError(t, load("prefer-offline"),
		`invalid network mode "prefer-offline"`+tail+"\n"+
			`help: prefer-offline was removed because it used the network exactly like "online"; write mode = "online"`)
	assert.EqualError(t, load("Offline"), `invalid network mode "Offline"`+tail+"\n"+`help: did you mean "offline"?`)
	assert.EqualError(t, load("onlin"), `invalid network mode "onlin"`+tail+"\n"+`help: did you mean "online"?`)
	assert.EqualError(t, load("wifi"), `invalid network mode "wifi"`+tail)
}

func TestLoadLayers_WarnsOnceAboutRemovedPreferOffline(t *testing.T) {
	f := newFakeEnv()
	f.vars[EnvPreferOffline] = "1"
	loaded, err := LoadLayers(f.env())
	require.NoError(t, err)
	const want = "BZ_PREFER_OFFLINE is no longer read (it behaved like online mode); unset it, or set BZ_OFFLINE=0 to force online"
	assert.Equal(t, 1, strings.Count(strings.Join(loaded.Warnings, "\n"), want), loaded.Warnings)
	eff, err := loaded.Resolve(Layer{})
	require.NoError(t, err)
	assert.Equal(t, NetworkModeOnline, eff.Network.Mode, "the variable must not change the mode")

	quiet, err := LoadLayers(newFakeEnv().env())
	require.NoError(t, err)
	assert.Empty(t, quiet.Warnings)
}

// BZ_OFFLINE=0 is a real vote for online: it beats an offline system file.
func TestLoad_EnvOfflineFalseBeatsSystemOffline(t *testing.T) {
	f := newFakeEnv()
	f.files[systemFile] = "[network]\nmode = \"offline\"\n"
	f.vars[EnvOffline] = "0"
	eff := mustLoad(t, f, Layer{})
	assert.Equal(t, NetworkModeOnline, eff.Network.Mode)
	assert.Equal(t, "environment BZ_OFFLINE", eff.Source(KeyMode).String())

	delete(f.vars, EnvOffline)
	assert.Equal(t, NetworkModeOffline, mustLoad(t, f, Layer{}).Network.Mode)

	f.vars[EnvOffline] = "1"
	assert.Equal(t, NetworkModeOnline, mustLoad(t, f, FlagLayer(ptr(false), "")).Network.Mode, "the flag beats the environment")
}
