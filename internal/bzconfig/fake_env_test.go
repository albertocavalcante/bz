package bzconfig

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeEnv is an in-memory Environment: no test touches the real home
// directory, /etc or process environment.
type fakeEnv struct {
	goos  string
	home  string
	wd    string
	vars  map[string]string
	files map[string]string
	dirs  map[string]bool
	// modes overrides the mode of a file or directory (type and
	// permission bits); statErrs makes Stat fail for a path.
	modes    map[string]fs.FileMode
	statErrs map[string]error
	// uid is the current user; owners overrides a path's owner (default
	// uid). links maps a symlink path to its target for EvalSymlinks.
	uid    int
	owners map[string]int
	links  map[string]string
	// openHook, when set, replaces Open (the seam for handle tests).
	openHook func(string) (fs.File, error)
	// opens and closes count handles, so tests can catch a leaked one.
	opens, closes int
}

func newFakeEnv() *fakeEnv {
	return &fakeEnv{
		goos:  "linux",
		home:  "/home/u",
		wd:    "/work/proj",
		vars:  map[string]string{},
		files: map[string]string{"/work/proj/MODULE.bazel": ""},
		dirs:  map[string]bool{},

		modes:    map[string]fs.FileMode{},
		statErrs: map[string]error{},

		uid:    1000,
		owners: map[string]int{"/etc/bz/config.toml": 0}, // the system file is root's
		links:  map[string]string{},
	}
}

type fakeInfo struct {
	name string
	path string
	dir  bool
	mode fs.FileMode
	uid  int
}

func (i fakeInfo) Name() string       { return i.name }
func (i fakeInfo) Size() int64        { return 0 }
func (i fakeInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.dir }
func (i fakeInfo) Sys() any           { return nil }

func (f *fakeEnv) env() Environment {
	return Environment{
		GOOS: f.goos,
		LookupEnv: func(name string) (string, bool) {
			v, ok := f.vars[name]
			return v, ok
		},
		Getwd:        func() (string, error) { return f.wd, nil },
		UserHomeDir:  func() (string, error) { return f.home, nil },
		Open:         f.open,
		Stat:         f.stat,
		Lstat:        f.lstat,
		EvalSymlinks: f.evalSymlinks,
		SameFile: func(a, b fs.FileInfo) bool {
			fa, okA := a.(fakeInfo)
			fb, okB := b.(fakeInfo)
			return okA && okB && fa.path == fb.path
		},
		Getuid: func() int { return f.uid },
		FileOwner: func(fi fs.FileInfo) (int, bool) {
			info, ok := fi.(fakeInfo)
			return info.uid, ok
		},
		SystemConfigPath: "/etc/bz/config.toml",
	}
}

func (f *fakeEnv) stat(path string) (fs.FileInfo, error) {
	if err, ok := f.statErrs[path]; ok {
		return nil, err
	}
	info := func(dir bool, def fs.FileMode) (fs.FileInfo, error) {
		mode, ok := f.modes[path]
		if !ok {
			mode = def
		}
		uid, ok := f.owners[path]
		if !ok {
			uid = f.uid
		}
		return fakeInfo{name: filepath.Base(path), path: path, dir: mode.IsDir(), mode: mode, uid: uid}, nil
	}
	if _, ok := f.files[path]; ok {
		return info(false, 0o644)
	}
	if f.dirs[path] || path == "/" || path == f.home {
		return info(true, fs.ModeDir|0o755)
	}
	for p := range f.files {
		if strings.HasPrefix(p, path+"/") {
			return info(true, fs.ModeDir|0o755)
		}
	}
	return nil, fs.ErrNotExist
}

// lstat reports a path in links as a symbolic link owned by owners[path]
// (default uid); any other path is as stat.
func (f *fakeEnv) lstat(path string) (fs.FileInfo, error) {
	if _, ok := f.links[path]; !ok {
		return f.stat(path)
	}
	uid, ok := f.owners[path]
	if !ok {
		uid = f.uid
	}
	return fakeInfo{name: filepath.Base(path), path: path, mode: fs.ModeSymlink | 0o777, uid: uid}, nil
}

// evalSymlinks rewrites the longest symlinked prefix of path, repeatedly.
func (f *fakeEnv) evalSymlinks(path string) (string, error) {
	for range 10 {
		changed := false
		for dir := path; ; dir = filepath.Dir(dir) {
			if target, ok := f.links[dir]; ok {
				rest := strings.TrimPrefix(path, dir)
				path = filepath.Clean(target + rest)
				changed = true
				break
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
		if !changed {
			return path, nil
		}
	}
	return "", fs.ErrInvalid
}

const (
	systemFile  = "/etc/bz/config.toml"
	userFile    = "/home/u/.config/bz/config.toml"
	projectFile = "/work/proj/.bz.toml"
)

// Load is what internal/cli does: LoadLayers, then Resolve with the flags.
// It lives in the tests so they take the binary's path.
func Load(e Environment, flags Layer) (*Effective, []string, error) {
	loaded, err := LoadLayers(e)
	if err != nil {
		return nil, loaded.Warnings, err
	}
	eff, err := loaded.Resolve(flags)
	return eff, loaded.Warnings, err
}

func mustLoad(t *testing.T, f *fakeEnv, flags Layer) *Effective {
	t.Helper()
	eff, _, err := Load(f.env(), flags)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return eff
}

// fakeFile is an open handle: its Stat is the FileInfo at open time and
// its content the data at open time.
type fakeFile struct {
	*strings.Reader
	info fs.FileInfo
}

func (h fakeFile) Stat() (fs.FileInfo, error) { return h.info, nil }
func (h fakeFile) Close() error               { return nil }

func (f *fakeEnv) open(path string) (fs.File, error) {
	var h fs.File
	var err error
	if f.openHook != nil {
		h, err = f.openHook(path)
	} else {
		h, err = f.openPlain(path)
	}
	if err != nil {
		return nil, err
	}
	f.opens++
	return countedFile{File: h, closed: &f.closes}, nil
}

// countedFile counts Close calls on the handle it wraps.
type countedFile struct {
	fs.File
	closed *int
}

func (c countedFile) Close() error {
	*c.closed++
	return c.File.Close()
}

// openPlain opens without the hook, for hooks that delegate.
func (f *fakeEnv) openPlain(path string) (fs.File, error) {
	fi, err := f.stat(path)
	if err != nil {
		return nil, err
	}
	return fakeFile{Reader: strings.NewReader(f.files[path]), info: fi}, nil
}
