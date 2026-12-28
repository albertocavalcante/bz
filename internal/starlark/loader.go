package starlark

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// Loader handles Starlark file loading with support for load() statements.
type Loader struct {
	// mu protects all mutable state
	mu sync.Mutex

	// cache stores already-loaded modules by absolute path
	cache map[string]*cacheEntry

	// loading tracks modules currently being loaded (for cycle detection)
	loading map[string]bool

	// trusted lifts the confinement below, for configuration the user owns.
	trusted bool

	// root and rootDir confine load() to the directory tree of the entry
	// config file while it executes. All reads go through root, so a symlink
	// that leaves the tree cannot be followed, even if it changes after a check.
	root    *os.Root
	rootDir string

	// predeclared are globals available to all loaded files
	predeclared starlark.StringDict

	// fileOptions controls Starlark parsing and execution options
	fileOptions *syntax.FileOptions
}

// cacheEntry holds a loaded module and any error from loading.
type cacheEntry struct {
	globals starlark.StringDict
	err     error
}

// LoaderOption configures a Loader.
type LoaderOption func(*Loader)

// WithTrustedLoads lets load() read files outside the directory of the entry
// config file. Use it only for configuration the user owns, such as the
// user-level config, which may be a symlink farm managed by a dotfiles tool.
func WithTrustedLoads() LoaderOption {
	return func(l *Loader) { l.trusted = true }
}

// enter confines load() to dir until the returned function is called. A
// trusted loader is not confined.
func (l *Loader) enter(dir string) (func(), error) {
	if l.trusted {
		return func() {}, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	l.root, l.rootDir = root, filepath.Clean(dir)
	return func() {
		_ = root.Close()
		l.root, l.rootDir = nil, ""
	}, nil
}

// WithLoaderPredeclared sets predeclared globals for loaded files.
func WithLoaderPredeclared(predeclared starlark.StringDict) LoaderOption {
	return func(l *Loader) {
		l.predeclared = predeclared
	}
}

// WithLoaderFileOptions sets the Starlark file options for loaded files.
func WithLoaderFileOptions(opts *syntax.FileOptions) LoaderOption {
	return func(l *Loader) {
		l.fileOptions = opts
	}
}

// NewLoader creates a new file loader.
func NewLoader(opts ...LoaderOption) *Loader {
	l := &Loader{
		cache:       make(map[string]*cacheEntry),
		loading:     make(map[string]bool),
		predeclared: make(starlark.StringDict),
		fileOptions: defaultFileOptions,
	}
	for _, opt := range opts {
		opt(l)
	}
	return l
}

// Load implements the starlark.Thread load function.
// It loads a module and returns the specified bindings.
//
// Supports:
//   - Relative imports: load("./common.star", "helper")
//   - Search path imports: load("lib/utils.star", "util")
func (l *Loader) Load(thread *starlark.Thread, module string) (starlark.StringDict, error) {
	// Resolve the module path
	absPath, err := l.resolvePath(thread, module)
	if err != nil {
		return nil, err
	}

	return l.loadFile(thread, module, absPath)
}

// resolvePath resolves a module name to an absolute path next to the loading
// file. The working directory is never searched.
func (l *Loader) resolvePath(thread *starlark.Thread, module string) (string, error) {
	currentFile := thread.CallFrame(0).Pos.Filename()
	if currentFile == "" {
		return "", fmt.Errorf("load(%q) with no current file", module)
	}
	if filepath.IsAbs(module) && !l.trusted {
		return "", WithHelp(
			fmt.Errorf("load path %q is absolute", module),
			"load() paths in a project config are relative to the loading file; only the user-level config may use absolute paths",
		)
	}
	if !isStarlarkName(module) {
		return "", WithHelp(
			fmt.Errorf("load path %q is not a .star or .bzl file", module),
			"load() only reads Starlark files; rename the file or use a .star extension",
		)
	}

	dir := filepath.Dir(currentFile)
	abs, err := filepath.Abs(filepath.Join(dir, module))
	if filepath.IsAbs(module) {
		abs, err = filepath.Clean(module), nil
	}
	if err != nil {
		return "", err
	}
	if !l.trusted && !within(l.rootDir, abs) {
		return "", l.leavesRoot(module)
	}
	explicit := strings.HasPrefix(module, "./") || strings.HasPrefix(module, "../")
	if !explicit {
		if _, err := os.Lstat(abs); err != nil {
			return "", WithHelp(
				fmt.Errorf("%w: %s (searched %s)", ErrModuleNotFound, module, dir),
				moduleNotFoundHelp,
			)
		}
	}
	return abs, nil
}

func (l *Loader) leavesRoot(module string) error {
	return WithHelp(
		fmt.Errorf("load path %q leaves the config directory %s", module, l.rootDir),
		"loaded files must live inside the directory of the config file, and symlinks there must be relative and stay inside it; move or copy the file there",
	)
}

func isStarlarkName(name string) bool {
	ext := filepath.Ext(name)
	return ext == ".star" || ext == ".bzl"
}

// within reports whether path is dir or lies under it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// moduleNotFoundHelp is shown when a load() path does not resolve. The
// working directory is deliberately not searched: the same config must load
// the same files wherever bz runs.
const moduleNotFoundHelp = "the working directory is not searched; put the file next to the loading file or use a path relative to it"

// loadFile loads a file by absolute path, using cache and cycle detection.
func (l *Loader) loadFile(thread *starlark.Thread, module, absPath string) (starlark.StringDict, error) {
	l.mu.Lock()

	// Check cache
	if entry, ok := l.cache[absPath]; ok {
		l.mu.Unlock()
		return entry.globals, entry.err
	}

	// Check for cycles
	if l.loading[absPath] {
		l.mu.Unlock()
		return nil, WithHelp(
			fmt.Errorf("%w: %s", ErrCyclicLoad, absPath),
			"remove the load() cycle by moving shared definitions into a third file",
		)
	}

	// Mark as loading
	l.loading[absPath] = true
	l.mu.Unlock()

	// Load the file
	globals, err := l.doLoad(thread, module, absPath)

	// Update cache
	l.mu.Lock()
	l.cache[absPath] = &cacheEntry{globals: globals, err: err}
	delete(l.loading, absPath)
	l.mu.Unlock()

	return globals, err
}

// doLoad executes the file on the loading thread so thread-locals, print and
// the execution step budget carry over into loaded files.
func (l *Loader) doLoad(thread *starlark.Thread, module, absPath string) (starlark.StringDict, error) {
	// Read file content
	src, err := l.readFile(module, absPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, WithHelp(fmt.Errorf("%w: %s", ErrModuleNotFound, absPath), moduleNotFoundHelp)
	}
	if _, ok := errors.AsType[*helpError](err); ok {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", absPath, err)
	}

	// Execute the file
	globals, err := starlark.ExecFileOptions(l.fileOptions, thread, absPath, src, l.predeclared)
	if err != nil {
		return nil, WrapError(err)
	}

	return globals, nil
}

// readFile reads a loaded file. A confined loader reads through the root, which
// refuses any path that resolves outside it. It then checks that a symlink does
// not turn a .star name into some other kind of file, whose text would show up
// in parse errors. That check defends against repo-shipped content, not against
// a concurrent writer: anyone who can write the config directory can rename a
// file to x.star anyway.
func (l *Loader) readFile(module, absPath string) ([]byte, error) {
	if l.trusted {
		return os.ReadFile(absPath)
	}
	rel, err := filepath.Rel(l.rootDir, absPath)
	if err != nil {
		return nil, l.leavesRoot(module)
	}
	src, err := l.root.ReadFile(rel)
	if err != nil && isRootEscape(err) {
		return nil, l.leavesRoot(module)
	}
	if err != nil {
		return nil, err
	}
	if err := l.checkSymlink(rel, absPath); err != nil {
		return nil, WithHelp(fmt.Errorf("load path %q %w", module, err.error), err.help)
	}
	return src, nil
}

// symlinkProblem is a refusal with its fix.
type symlinkProblem struct {
	error error
	help  string
}

// checkSymlink refuses a symlink, found through the root, whose target is not
// a .star or .bzl file. Only symlinks are resolved: a regular file's name is
// its type, and resolving every path would misreport long or case-folded ones.
func (l *Loader) checkSymlink(rel, absPath string) *symlinkProblem {
	info, err := l.root.Lstat(rel)
	if err != nil {
		return &symlinkProblem{
			fmt.Errorf("cannot be inspected: %w", err),
			"shorten the path or check the file's permissions",
		}
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	target, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return &symlinkProblem{
			fmt.Errorf("is a symlink that cannot be resolved: %w", err),
			"point the symlink at a .star or .bzl file inside the config directory",
		}
	}
	if !isStarlarkName(target) {
		return &symlinkProblem{
			fmt.Errorf("is a symlink to %s, which is not a .star or .bzl file", filepath.Base(target)),
			"load() only reads Starlark files; point the symlink at a .star or .bzl file",
		}
	}
	return nil
}

// isRootEscape reports whether err is os.Root refusing a path that leaves the
// root. The os package does not export that error (errPathEscapes), so match
// its text.
func isRootEscape(err error) bool {
	return strings.Contains(err.Error(), "path escapes from parent")
}

// readEntry reads the entry config file. A confined loader refuses a symlink
// that leaves the file's directory.
func (l *Loader) readEntry(absPath string) ([]byte, error) {
	if l.trusted {
		return os.ReadFile(absPath)
	}
	src, err := l.root.ReadFile(filepath.Base(absPath))
	if err != nil && isRootEscape(err) {
		return nil, &Error{
			Message: fmt.Sprintf("config file %s is a symlink that leaves its directory", absPath),
			Cause:   err,
			Help:    "keep the config file itself in its directory; symlinks must be relative and stay inside it",
		}
	}
	if err != nil {
		return nil, err
	}
	// Only a symlinked entry is checked, so -c myconfig.txt keeps working.
	if p := l.checkSymlink(filepath.Base(absPath), absPath); p != nil {
		return nil, &Error{
			Message: fmt.Sprintf("config file %s %s", absPath, p.error),
			Help:    p.help,
		}
	}
	return src, nil
}
