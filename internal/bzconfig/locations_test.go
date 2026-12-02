package bzconfig

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSystemConfigPath(t *testing.T) {
	assert.Equal(t, "/etc/bz/config.toml", SystemConfigPath("linux"))
	assert.Equal(t, "/etc/bz/config.toml", SystemConfigPath("darwin"))
	assert.Empty(t, SystemConfigPath("windows"), "Windows has no system file")
}

func TestIgnoredSystemConfig(t *testing.T) {
	const pd = "/pd"
	ignored := filepath.Join(pd, "bz", "config.toml")
	tests := []struct {
		name, goos string
		vars       map[string]string
		exists     bool
		want       string
	}{
		{name: "windows file present", goos: "windows", vars: map[string]string{"ProgramData": pd}, exists: true, want: ignored},
		{name: "windows file absent", goos: "windows", vars: map[string]string{"ProgramData": pd}},
		{name: "windows without ProgramData", goos: "windows", exists: true},
		{name: "linux", goos: "linux", vars: map[string]string{"ProgramData": pd}, exists: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeEnv()
			f.goos = tt.goos
			for k, v := range tt.vars {
				f.vars[k] = v
			}
			if tt.exists {
				f.files[ignored] = "[network]\nmode = \"offline\"\n"
			}
			assert.Equal(t, tt.want, IgnoredSystemConfig(f.env()))
		})
	}
}

func TestUserConfigPath(t *testing.T) {
	tests := []struct {
		name string
		goos string
		home string // "-" means no home directory
		vars map[string]string
		want string
	}{
		{name: "linux default", goos: "linux", want: "/home/u/.config/bz/config.toml"},
		{name: "macOS keeps ~/.config", goos: "darwin", want: "/home/u/.config/bz/config.toml"},
		{name: "XDG_CONFIG_HOME", goos: "darwin", vars: map[string]string{"XDG_CONFIG_HOME": "/xdg"}, want: "/xdg/bz/config.toml"},
		{name: "relative XDG ignored", goos: "linux", vars: map[string]string{"XDG_CONFIG_HOME": "rel"}, want: "/home/u/.config/bz/config.toml"},
		{name: "windows AppData", goos: "windows", vars: map[string]string{"AppData": "/appdata"}, want: filepath.Join("/appdata", "bz", "config.toml")},
		{name: "windows without AppData", goos: "windows", want: "/home/u/.config/bz/config.toml"},
		{name: "empty home", goos: "linux", home: "-", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeEnv()
			f.goos = tt.goos
			if tt.home == "-" {
				f.home = ""
			}
			for k, v := range tt.vars {
				f.vars[k] = v
			}
			assert.Equal(t, tt.want, UserConfigPath(f.env()))
		})
	}
}

func TestDefaultCacheDir(t *testing.T) {
	tests := []struct {
		name         string
		goos         string
		vars         map[string]string
		legacyExists bool
		legacyMode   fs.FileMode // when set, ~/.cache/bz exists with this mode
		legacyErr    error       // when set, checking ~/.cache/bz fails
		noHome       bool
		want         string
	}{
		{name: "linux default", goos: "linux", want: "/home/u/.cache/bz"},
		{name: "macOS default", goos: "darwin", want: "/home/u/.cache/bz"},
		{name: "XDG_CACHE_HOME", goos: "linux", vars: map[string]string{"XDG_CACHE_HOME": "/xdg-cache"}, want: "/xdg-cache/bz"},
		{
			name: "existing ~/.cache/bz is kept over XDG", goos: "linux", legacyExists: true,
			vars: map[string]string{"XDG_CACHE_HOME": "/xdg-cache"}, want: "/home/u/.cache/bz",
		},
		{name: "windows LocalAppData", goos: "windows", vars: map[string]string{"LocalAppData": "/local"}, want: filepath.Join("/local", "bz", "cache")},
		{
			name: "windows keeps existing ~/.cache/bz", goos: "windows", legacyExists: true,
			vars: map[string]string{"LocalAppData": "/local"}, want: "/home/u/.cache/bz",
		},
		{name: "relative XDG_CACHE_HOME ignored", goos: "linux", vars: map[string]string{"XDG_CACHE_HOME": "rel"}, want: "/home/u/.cache/bz"},
		{
			name: "~/.cache/bz that is a file is not the legacy cache", goos: "linux", legacyMode: 0o644,
			vars: map[string]string{"XDG_CACHE_HOME": "/xdg-cache"}, want: "/xdg-cache/bz",
		},
		{
			name: "~/.cache/bz that cannot be checked is kept", goos: "linux", legacyErr: fs.ErrPermission,
			vars: map[string]string{"XDG_CACHE_HOME": "/xdg-cache"}, want: "/home/u/.cache/bz",
		},
		{name: "empty home", goos: "linux", noHome: true, want: filepath.Join(".cache", "bz")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeEnv()
			f.goos = tt.goos
			for k, v := range tt.vars {
				f.vars[k] = v
			}
			if tt.legacyExists {
				f.dirs["/home/u/.cache/bz"] = true
			}
			if tt.legacyMode != 0 {
				f.files["/home/u/.cache/bz"] = ""
				f.modes["/home/u/.cache/bz"] = tt.legacyMode
			}
			if tt.legacyErr != nil {
				f.statErrs["/home/u/.cache/bz"] = tt.legacyErr
			}
			if tt.noHome {
				f.home = ""
			}
			assert.Equal(t, tt.want, DefaultCacheDir(f.env()))
		})
	}
}

// TestLoad_CacheDirResolution covers BZ_CACHE_DIR > user config > system
// config > default, with the source of each, and the two refusals: a project
// file that sets [cache] dir and a relative BZ_CACHE_DIR.
func TestLoad_CacheDirResolution(t *testing.T) {
	tests := []struct {
		name               string
		system, user, proj string // file contents
		vars               map[string]string
		want               string
		wantSource         Source
		wantErr            string
	}{
		{name: "default", want: defaultTestCacheDir, wantSource: Source{Layer: LayerDefault}},
		{
			name: "system file", system: "[cache]\ndir = \"/var/cache/bz\"\n",
			want: "/var/cache/bz", wantSource: Source{Layer: LayerSystem, Origin: systemFile},
		},
		{
			name: "user file beats system file", system: "[cache]\ndir = \"/var/cache/bz\"\n", user: "[cache]\ndir = \"~/bzcache\"\n",
			want: "/home/u/bzcache", wantSource: Source{Layer: LayerUser, Origin: userFile},
		},
		{
			name: "user file relative to the file", user: "[cache]\ndir = \"bzcache\"\n",
			want: "/home/u/.config/bz/bzcache", wantSource: Source{Layer: LayerUser, Origin: userFile},
		},
		{
			name: "environment beats user file", user: "[cache]\ndir = \"/u/cache\"\n", vars: map[string]string{EnvCacheDir: "/env/cache"},
			want: "/env/cache", wantSource: Source{Layer: LayerEnv, Origin: EnvCacheDir},
		},
		{name: "environment tilde", vars: map[string]string{EnvCacheDir: "~/envcache"}, want: "/home/u/envcache", wantSource: Source{Layer: LayerEnv, Origin: EnvCacheDir}},
		{name: "blank environment is unset", vars: map[string]string{EnvCacheDir: "  "}, want: defaultTestCacheDir, wantSource: Source{Layer: LayerDefault}},
		{
			name: "relative environment is refused", vars: map[string]string{EnvCacheDir: "cache"},
			wantErr: `BZ_CACHE_DIR: "cache" is not an absolute path` + "\n" +
				"help: use an absolute path or one starting with ~/, so every command finds the same cache",
		},
		{
			name: "project file is refused", proj: "[cache]\ndir = \"/var/cache/bz\"\n",
			wantErr: "project config /work/proj/.bz.toml: [cache] dir is only read from the user or system config\n" +
				"note: offline commands serve cached modules as the default registry's (an SBOM records them as https://bcr.bazel.build), " +
				"so a repository must not choose the cache\n" +
				"help: remove it here; set [cache] dir in your user config, or BZ_CACHE_DIR",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeEnv()
			for path, content := range map[string]string{systemFile: tt.system, userFile: tt.user, projectFile: tt.proj} {
				if content != "" {
					f.files[path] = content
				}
			}
			for k, v := range tt.vars {
				f.vars[k] = v
			}
			eff, _, err := Load(f.env(), Layer{Kind: LayerFlag})
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, eff.Cache.Dir)
			assert.Equal(t, tt.wantSource, eff.Source(KeyCacheDir))
		})
	}
}

func TestFindProjectConfig(t *testing.T) {
	tests := []struct {
		name     string
		wd       string
		files    []string
		modes    map[string]fs.FileMode
		statErrs map[string]error
		want     string
		wantErr  string
	}{
		{name: "none", wd: "/ws/a", files: []string{"/ws/MODULE.bazel"}, want: ""},
		{name: "documented name", wd: "/ws", files: []string{"/ws/MODULE.bazel", "/ws/.bz.toml"}, want: "/ws/.bz.toml"},
		{name: "legacy name", wd: "/ws", files: []string{"/ws/MODULE.bazel", "/ws/.bzconfig.toml"}, want: "/ws/.bzconfig.toml"},
		{
			name: "both names is an error", wd: "/ws",
			files:   []string{"/ws/MODULE.bazel", "/ws/.bz.toml", "/ws/.bzconfig.toml"},
			wantErr: "both /ws/.bz.toml and /ws/.bzconfig.toml exist; keep only one (.bz.toml is preferred)",
		},
		{
			name: "marker that is a directory is not a root", wd: "/outer/ws/pkg",
			files: []string{"/outer/ws/MODULE.bazel/x", "/outer/MODULE.bazel", "/outer/.bz.toml"}, want: "/outer/.bz.toml",
		},
		{
			name: "config path that is a directory is an error", wd: "/ws",
			files: []string{"/ws/MODULE.bazel", "/ws/.bz.toml/x"}, wantErr: "project config /ws/.bz.toml is a directory, not a regular file\nhelp: replace it with a regular file",
		},
		{
			name: "config path that is a FIFO is an error", wd: "/ws",
			files: []string{"/ws/MODULE.bazel", "/ws/.bzconfig.toml"}, modes: map[string]fs.FileMode{"/ws/.bzconfig.toml": fs.ModeNamedPipe | 0o644},
			wantErr: "project config /ws/.bzconfig.toml is a named pipe, not a regular file\nhelp: replace it with a regular file",
		},
		{
			name: "config that cannot be checked is an error", wd: "/ws",
			files: []string{"/ws/MODULE.bazel"}, statErrs: map[string]error{"/ws/.bz.toml": fs.ErrPermission},
			wantErr: "checking /ws/.bz.toml: permission denied",
		},
		{
			name: "marker that cannot be checked is an error", wd: "/ws/pkg",
			files: []string{"/ws/MODULE.bazel", "/ws/.bz.toml"}, statErrs: map[string]error{"/ws/pkg/WORKSPACE": fs.ErrPermission},
			wantErr: "checking /ws/pkg/WORKSPACE: permission denied",
		},
		{name: "working directory is /", wd: "/", files: []string{"/.bz.toml"}, want: "/.bz.toml"},
		{
			name: "nested workspace: the inner root wins", wd: "/repo/examples/app",
			files: []string{"/repo/MODULE.bazel", "/repo/.bz.toml", "/repo/examples/MODULE.bazel"}, want: "",
		},
		{
			name: "found at workspace root from a subdirectory", wd: "/ws/pkg/sub",
			files: []string{"/ws/MODULE.bazel", "/ws/.bz.toml"}, want: "/ws/.bz.toml",
		},
		{
			name: "nearest wins", wd: "/ws/pkg",
			files: []string{"/ws/MODULE.bazel", "/ws/.bz.toml", "/ws/pkg/.bzconfig.toml"}, want: "/ws/pkg/.bzconfig.toml",
		},
		{
			name: "search stops at the workspace root", wd: "/outer/ws/pkg",
			files: []string{"/outer/.bz.toml", "/outer/ws/WORKSPACE"}, want: "",
		},
		{
			name: "outside a workspace only the working directory counts", wd: "/plain/sub",
			files: []string{"/plain/.bz.toml"}, want: "",
		},
		{
			name: "outside a workspace, file in working directory", wd: "/plain",
			files: []string{"/plain/.bz.toml"}, want: "/plain/.bz.toml",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeEnv()
			f.wd = tt.wd
			f.files = map[string]string{}
			for _, p := range tt.files {
				f.files[p] = ""
			}
			for p, m := range tt.modes {
				f.modes[p] = m
			}
			for p, e := range tt.statErrs {
				f.statErrs[p] = e
			}
			got, _, err := FindProjectConfig(f.env())
			if tt.wantErr != "" {
				require.Error(t, err)
				if strings.HasPrefix(tt.wantErr, "checking ") {
					assert.Contains(t, err.Error(), tt.wantErr)
				} else {
					assert.EqualError(t, err, tt.wantErr)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestLoad_LegacyProjectFileIsRead(t *testing.T) {
	f := newFakeEnv()
	f.files["/work/proj/.bzconfig.toml"] = "[network]\nmode = \"offline\"\n"
	eff := mustLoad(t, f, Layer{Kind: LayerFlag})
	assert.Equal(t, NetworkModeOffline, eff.Network.Mode)
	assert.Equal(t, "project config /work/proj/.bzconfig.toml", eff.Source(KeyMode).String())
}
