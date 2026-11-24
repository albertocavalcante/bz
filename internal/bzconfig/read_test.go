package bzconfig

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoad_ReadsTheCheckedHandle uses the Open seam: the handle's content
// and FileInfo differ from what a stat or read by path would see. The
// loader must decide on the handle's FileInfo and read the handle's bytes.
func TestLoad_ReadsTheCheckedHandle(t *testing.T) {
	newEnv := func(handleData string, handleOwner int) (*fakeEnv, *[]string) {
		f := newFakeEnv()
		f.files[projectFile] = "[network]\nmode = \"offline\"\n" // what a re-open by path would read
		var opened []string
		f.openHook = func(path string) (fs.File, error) {
			opened = append(opened, path)
			if path != projectFile {
				return f.openPlain(path)
			}
			info := fakeInfo{name: ".bz.toml", path: path, mode: 0o644, uid: handleOwner}
			return fakeFile{Reader: strings.NewReader(handleData), info: info}, nil
		}
		return f, &opened
	}

	f, opened := newEnv("[commands]\ndisabled = [\"audit\"]\n", 1000)
	eff := mustLoad(t, f, Layer{Kind: LayerFlag})
	assert.Equal(t, []string{"audit"}, eff.Commands.Disabled, "content comes from the handle")
	assert.Equal(t, NetworkModeOnline, eff.Network.Mode, "the by-path content is never read")
	assert.Equal(t, 1, strings.Count(strings.Join(*opened, "\n"), projectFile), "opened exactly once")

	// The path looks trusted, but the opened handle belongs to someone else.
	f, _ = newEnv("[commands]\ndisabled = []\n", 2000)
	_, _, err := Load(f.env(), Layer{Kind: LayerFlag})
	require.ErrorIs(t, err, ErrUntrustedConfig)
	assert.Contains(t, err.Error(), "owned by uid 2000")
}

func TestLoad_SymlinkedConfigOpensTheResolvedTarget(t *testing.T) {
	f := newFakeEnv()
	f.files[projectFile] = ""
	f.files["/real/conf.toml"] = "[commands]\ndisabled = [\"sbom\"]\n"
	f.links[projectFile] = "/real/conf.toml"
	var opened []string
	f.openHook = func(path string) (fs.File, error) {
		opened = append(opened, path)
		return f.openPlain(path)
	}
	eff := mustLoad(t, f, Layer{Kind: LayerFlag})
	assert.Equal(t, []string{"sbom"}, eff.Commands.Disabled)
	assert.Contains(t, opened, "/real/conf.toml")
	assert.NotContains(t, opened, projectFile, "the link itself is never opened")
}

func TestLoad_SystemAndUserFileOwnership(t *testing.T) {
	const (
		userTail   = ", or list /home/u/.config/bz in BZ_TRUSTED_CONFIG_DIRS if the shared setup is intended"
		systemTail = ", or list /etc/bz in BZ_TRUSTED_CONFIG_DIRS if the shared setup is intended"
	)
	const controlTarget = "/home/u/dot\nfiles/config.toml"
	tests := []struct {
		name    string
		path    string
		link    string // the file is a symbolic link to this target
		owner   int
		noOwner bool
		mode    fs.FileMode
		vars    map[string]string
		wantErr string
	}{
		{name: "own user file", path: userFile, owner: 1000, mode: 0o644},
		{
			name: "user file whose owner is unknown", path: userFile, noOwner: true, mode: 0o644,
			wantErr: "untrusted user config /home/u/.config/bz/config.toml: its owner cannot be determined on this platform\n" +
				"help: check who can change it" + userTail,
		},
		{
			name: "group-writable user file at a path with a control character", path: userFile, link: controlTarget, owner: 1000, mode: 0o664,
			wantErr: `untrusted user config /home/u/.config/bz/config.toml (resolved to "/home/u/dot\nfiles/config.toml"): ` +
				"writable by group or others (mode -rw-rw-r--)\nhelp: rename the file or directory to remove control or " +
				`non-printable characters from its path, then fix its permissions, or list "/home/u/dot\nfiles" in BZ_TRUSTED_CONFIG_DIRS if the shared setup is intended`,
		},
		{name: "root's user file", path: userFile, owner: 0, mode: 0o644},
		{
			name: "user file of another user", path: userFile, owner: 2000, mode: 0o644,
			wantErr: "untrusted user config /home/u/.config/bz/config.toml: owned by uid 2000, not you (uid 1000) or root\n" +
				"help: recreate it as yourself, or have an administrator change its owner (it belongs to uid 2000)" + userTail,
		},
		{
			name: "group-writable user file", path: userFile, owner: 1000, mode: 0o664,
			wantErr: "untrusted user config /home/u/.config/bz/config.toml: writable by group or others (mode -rw-rw-r--)\n" +
				"help: chmod go-w -- '/home/u/.config/bz/config.toml'" + userTail,
		},
		{name: "root's system file", path: systemFile, owner: 0, mode: 0o644},
		{
			name: "system file not owned by root", path: systemFile, owner: 1000, mode: 0o644,
			wantErr: "untrusted system config /etc/bz/config.toml: owned by uid 1000, not root\n" +
				"help: have an administrator make root its owner" + systemTail,
		},
		{
			name: "world-writable system file", path: systemFile, owner: 0, mode: 0o666,
			wantErr: "untrusted system config /etc/bz/config.toml: writable by group or others (mode -rw-rw-rw-)\n" +
				"help: have an administrator run chmod go-w on it" + systemTail,
		},
		{
			name: "trusted directory skips the rules", path: userFile, owner: 2000, mode: 0o666,
			vars: map[string]string{EnvTrustedConfigDirs: "/home/u/.config/bz"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeEnv()
			file := tt.path
			if tt.link != "" {
				f.links[tt.path] = tt.link
				file = tt.link
			}
			f.files[file] = "[network]\nmode = \"offline\"\n"
			f.owners[file] = tt.owner
			f.modes[file] = tt.mode
			for k, v := range tt.vars {
				f.vars[k] = v
			}
			env := f.env()
			if tt.noOwner {
				known := env.FileOwner
				env.FileOwner = func(fi fs.FileInfo) (int, bool) {
					if fi.(fakeInfo).path == file {
						return 0, false
					}
					return known(fi)
				}
			}
			eff, _, err := Load(env, Layer{Kind: LayerFlag})
			if tt.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, NetworkModeOffline, eff.Network.Mode)
				return
			}
			require.EqualError(t, err, tt.wantErr)
			assert.ErrorIs(t, err, ErrUntrustedConfig)
		})
	}
}

// TestLoad_RunningAsRoot: as root under sudo, the invoking user's files
// are accepted, as Git does; as root without sudo, another user's file is
// refused with a fix that does not make the file root's.
func TestLoad_RunningAsRoot(t *testing.T) {
	const tail = " in BZ_TRUSTED_CONFIG_DIRS if the shared setup is intended"
	tests := []struct {
		name    string
		uid     int
		vars    map[string]string
		project bool // put the config in the project file instead of the user file
		mode    fs.FileMode
		wantErr string
	}{
		{name: "sudo: the invoking user's user file", uid: 0, vars: map[string]string{"SUDO_UID": "1000"}},
		{name: "sudo: the invoking user's project file", uid: 0, vars: map[string]string{"SUDO_UID": "1000"}, project: true},
		{
			name: "root without sudo: another user's user file", uid: 0,
			wantErr: "untrusted user config /home/u/.config/bz/config.toml: owned by uid 1000, not you (uid 0) or root\n" +
				"help: bz is running as root with another user's home directory: run sudo with -H so HOME is root's, " +
				"or in a container run as the files' owner (--user), or list /home/u/.config/bz" + tail,
		},
		{
			name: "root without sudo: another user's project file", uid: 0, project: true,
			wantErr: "untrusted project config /work/proj/.bz.toml: owned by uid 1000, not you (uid 0) or root\n" +
				"help: bz is running as root: run it as the file's owner (sudo -u '#1000', or --user in a container), or list /work/proj" + tail,
		},
		{
			name: "sudo: the invoking user's group-writable user file", uid: 0, vars: map[string]string{"SUDO_UID": "1000"}, mode: 0o664,
			wantErr: "untrusted user config /home/u/.config/bz/config.toml: writable by group or others (mode -rw-rw-r--)\n" +
				"help: chmod go-w -- '/home/u/.config/bz/config.toml', or list /home/u/.config/bz" + tail,
		},
		{
			name: "SUDO_UID counts only for root", uid: 2000, vars: map[string]string{"SUDO_UID": "1000"},
			wantErr: "untrusted user config /home/u/.config/bz/config.toml: owned by uid 1000, not you (uid 2000) or root\n" +
				"help: recreate it as yourself, or have an administrator change its owner (it belongs to uid 1000), or list /home/u/.config/bz" + tail,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeEnv()
			f.uid = tt.uid
			file := userFile
			if tt.project {
				file = projectFile
			}
			f.files[file] = "[network]\nmode = \"offline\"\n"
			for _, p := range []string{file, "/work/proj/MODULE.bazel"} {
				f.owners[p] = 1000
			}
			if tt.mode != 0 {
				f.modes[file] = tt.mode
			}
			for k, v := range tt.vars {
				f.vars[k] = v
			}
			eff, _, err := Load(f.env(), Layer{Kind: LayerFlag})
			if tt.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, NetworkModeOffline, eff.Network.Mode)
				return
			}
			require.EqualError(t, err, tt.wantErr)
		})
	}
}

// TestLoad_SudoUserOwnsTheProject: under sudo, every owner check on the
// project side accepts the sudo user, and help text names what the user
// can fix instead of calling the sudo user's file root's.
func TestLoad_SudoUserOwnsTheProject(t *testing.T) {
	const tail = ", or list /work/proj in BZ_TRUSTED_CONFIG_DIRS if the shared setup is intended"
	tests := []struct {
		name    string
		wd      string
		link    string // the project file is a symbolic link to this target
		owners  map[string]int
		modes   map[string]fs.FileMode
		wantErr string
	}{
		{name: "workspace marker above the working directory", wd: "/work/proj/pkg"},
		{name: "project directory", owners: map[string]int{"/work/proj": 1000}},
		{name: "directory holding the link", link: "/srv/conf/bz.toml", owners: map[string]int{"/work/proj": 1000}},
		{
			name: "link in a group-writable directory", link: "/srv/conf/bz.toml",
			owners: map[string]int{"/work/proj": 1000}, modes: map[string]fs.FileMode{"/work/proj": fs.ModeDir | 0o775},
			wantErr: "untrusted project config /work/proj/.bz.toml (resolved to /srv/conf/bz.toml): it is a symbolic link in /work/proj, " +
				"which is writable by group or others (mode -rwxrwxr-x), so another user can replace the link\nhelp: chmod go-w -- '/work/proj'" + tail,
		},
		{
			name: "link in a root-owned sticky directory", link: "/srv/conf/bz.toml",
			owners: map[string]int{"/work/proj": 0}, modes: map[string]fs.FileMode{"/work/proj": fs.ModeDir | fs.ModeSticky | 0o777},
		},
		{
			name: "group-writable project file", modes: map[string]fs.FileMode{projectFile: 0o664},
			wantErr: "untrusted project config /work/proj/.bz.toml: writable by group or others (mode -rw-rw-r--)\n" +
				"help: chmod go-w -- '/work/proj/.bz.toml'" + tail,
		},
		{
			name: "group-writable directory", owners: map[string]int{"/work/proj": 1000}, modes: map[string]fs.FileMode{"/work/proj": fs.ModeDir | 0o775},
			wantErr: "untrusted project config /work/proj/.bz.toml: its directory /work/proj is writable by group or others " +
				"(mode -rwxrwxr-x) and is not a sticky directory holding a file you own\nhelp: chmod go-w -- '/work/proj'" + tail,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeEnv()
			f.uid = 0
			f.vars["SUDO_UID"] = "1000"
			if tt.wd != "" {
				f.wd = tt.wd
				f.dirs[tt.wd] = true
			}
			f.files[projectFile] = "[network]\nmode = \"offline\"\n"
			f.owners[projectFile] = 1000
			f.owners["/work/proj/MODULE.bazel"] = 1000
			if tt.link != "" {
				f.links[projectFile] = tt.link
				f.files[tt.link] = "[network]\nmode = \"offline\"\n"
				f.owners[tt.link] = 1000
			}
			for k, v := range tt.owners {
				f.owners[k] = v
			}
			for k, v := range tt.modes {
				f.modes[k] = v
			}
			eff, warnings, err := Load(f.env(), Layer{Kind: LayerFlag})
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Empty(t, warnings, "no workspace marker is skipped")
			assert.Equal(t, NetworkModeOffline, eff.Network.Mode)
		})
	}
}

func TestLoad_WindowsSkipsSystemAndUserOwnership(t *testing.T) {
	f := newFakeEnv()
	f.goos = "windows"
	f.files[systemFile] = "[network]\nmode = \"offline\"\n"
	f.owners[systemFile] = 1000
	f.modes[systemFile] = 0o666
	eff := mustLoad(t, f, Layer{Kind: LayerFlag})
	assert.Equal(t, NetworkModeOffline, eff.Network.Mode)
}

func TestLoad_OversizedFileIsAnError(t *testing.T) {
	f := newFakeEnv()
	f.files[projectFile] = strings.Repeat("#", maxConfigSize+1)
	_, _, err := Load(f.env(), Layer{Kind: LayerFlag})
	require.EqualError(t, err, "project config /work/proj/.bz.toml is larger than 1048576 bytes\nhelp: check that it is the intended file; bz reads config files up to 1 MiB")
}

func TestLoad_NonRegularUserFileIsAnError(t *testing.T) {
	f := newFakeEnv()
	f.files[userFile] = ""
	f.modes[userFile] = fs.ModeNamedPipe | 0o644
	_, _, err := Load(f.env(), Layer{Kind: LayerFlag})
	require.EqualError(t, err, "user config /home/u/.config/bz/config.toml is a named pipe, not a regular file\nhelp: replace it with a regular file")
}

func TestLoad_WarningsAreReturned(t *testing.T) {
	f := newFakeEnv()
	f.wd = "/srv/repo/pkg"
	f.files["/srv/repo/MODULE.bazel"] = ""
	f.owners["/srv/repo/MODULE.bazel"] = 2000
	f.vars[EnvTrustedConfigDirs] = "/missing"
	_, warnings, err := Load(f.env(), Layer{Kind: LayerFlag})
	require.NoError(t, err)
	require.Len(t, warnings, 2)
	assert.Contains(t, warnings[0], `"/missing" does not exist`)
	assert.Contains(t, warnings[1], "workspace marker /srv/repo/MODULE.bazel is owned by uid 2000")
}

func TestLoad_ErrorBeforePathAndWarningsStillReturned(t *testing.T) {
	f := newFakeEnv()
	f.files[projectFile] = ""
	f.owners[projectFile] = 2000
	f.vars[EnvTrustedConfigDirs] = "/missing"
	eff, warnings, err := Load(f.env(), Layer{Kind: LayerFlag})
	require.ErrorIs(t, err, ErrUntrustedConfig)
	assert.Nil(t, eff)
	assert.Len(t, warnings, 1)
}

func TestMessagesRenderHostilePaths(t *testing.T) {
	const bad = "/w\nz\x1b[31m\xff/.bz.toml"
	const shown = `"/w\nz\x1b[31m\xff/.bz.toml"`

	assert.Equal(t, "project config "+shown, Source{Layer: LayerProject, Origin: bad}.String())

	_, _, err := ParseFile(LayerProject, bad, []byte("[network\n"), "")
	require.EqualError(t, err, "parsing project config "+shown+": invalid TOML at line 1, column 9: invalid table name")

	m := NetworkMode("bogus")
	_, err = Merge(Defaults("/c"), Layer{Kind: LayerProject, Origin: bad, Settings: Settings{Mode: &m}})
	require.EqualError(t, err, `invalid network mode "bogus" in project config `+shown+` (want "online", "prefer-offline" or "offline")`)
}

// TestLoad_RealFilesPrecedence runs the loader on real temporary files
// through the OS environment (isolated from the real home and /etc). The
// system layer is covered by the fake-environment matrix, because a real
// system file must be owned by root.
func TestLoad_RealFilesPrecedence(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ownership rules differ on Windows")
	}
	configHome := t.TempDir()
	ws := t.TempDir()
	userPath := filepath.Join(configHome, "bz", "config.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(userPath), 0o700))
	require.NoError(t, os.WriteFile(userPath, []byte("[network]\nmode = \"offline\"\nregistry = \"https://user.example\"\ntimeout = \"5s\"\n[cache]\nttl = \"1h\"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "MODULE.bazel"), nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".bz.toml"), []byte("[network]\nregistry = \"https://project.example\"\ntimeout = \"30s\"\n"), 0o600))
	t.Chdir(ws)

	env := OSEnvironment().Isolated(configHome).WithEnv(map[string]string{
		EnvCacheDir: "/from/env", EnvOffline: "", EnvPreferOffline: "", EnvRegistry: "", EnvDisableCommands: "", EnvTrustedConfigDirs: "",
	})
	eff, warnings, err := Load(env, FlagLayer(false, true, ""))
	require.NoError(t, err)
	assert.Empty(t, warnings)
	assert.Equal(t, NetworkModePreferOffline, eff.Network.Mode)
	assert.Equal(t, LayerFlag, eff.Source(KeyMode).Layer)
	assert.Equal(t, "https://project.example", eff.Network.Registry)
	assert.Equal(t, LayerProject, eff.Source(KeyRegistry).Layer)
	assert.Equal(t, DefaultTimeout, eff.Network.Timeout, "project sets the default back")
	assert.Equal(t, LayerProject, eff.Source(KeyTimeout).Layer)
	assert.Equal(t, "/from/env", eff.Cache.Dir)
	assert.Equal(t, LayerEnv, eff.Source(KeyCacheDir).Layer)
	assert.Equal(t, "1h", eff.Cache.TTL)
	assert.Equal(t, Source{Layer: LayerUser, Origin: userPath}, eff.Source(KeyCacheTTL))
}
