package starlark

import (
	"path/filepath"

	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
	"go.starlark.net/syntax"
)

// defaultFileOptions provides the default Starlark file options.
// These enable useful Starlark features while maintaining reasonable safety.
var defaultFileOptions = &syntax.FileOptions{
	Set:             true, // allow set() builtin
	While:           true, // allow while loops
	TopLevelControl: true, // allow if/for/while at top level
	GlobalReassign:  true, // allow reassignment to top-level names
	Recursion:       true, // allow recursive functions
}

// defaultMaxSteps bounds the work a config file may do so that an unbounded
// loop fails with a located error instead of hanging.
const defaultMaxSteps = 50_000_000

// defaultMemoryBudget bounds heap growth while a config file executes.
const defaultMemoryBudget = 256 << 20

// Interpreter wraps go.starlark.net with extension points for adding modules and builtins.
//
// Design goals:
//   - Reusable across different config use cases
//   - Easy to add custom modules (like "registry", "sync", "auth")
//   - Easy to add global builtins (like "env")
//   - Good error messages with source locations
type Interpreter struct {
	// predeclared holds all global values (modules, builtins, and other values)
	predeclared starlark.StringDict

	// thread is the Starlark execution thread
	thread *starlark.Thread

	// loader handles load() statements
	loader *Loader

	// fileOptions controls Starlark parsing and execution options
	fileOptions *syntax.FileOptions

	// maxSteps is the execution step budget of each thread.
	maxSteps uint64

	// trusted lifts load() confinement for the executed file.
	trusted bool

	// memoryBudget is the heap growth, in bytes, a script may cause; 0 disables
	// the limit. heapReader replaces the runtime heap metric in tests.
	memoryBudget uint64
	heapReader   func() uint64
}

// Option configures an Interpreter.
type Option func(*Interpreter)

// WithModule adds a Starlark module accessible as module.function().
//
// Example:
//
//	registryModule := starlark.StringDict{
//	    "search": starlark.NewBuiltin("search", searchImpl),
//	    "get":    starlark.NewBuiltin("get", getImpl),
//	}
//	interp := starlark.New(starlark.WithModule("registry", registryModule))
//
// In Starlark:
//
//	result = registry.search("rules_go")
func WithModule(name string, members starlark.StringDict) Option {
	return func(i *Interpreter) {
		// Create a struct module from the dict
		module := starlarkstruct.FromStringDict(starlark.String(name), members)
		i.predeclared[name] = module
	}
}

// WithBuiltin adds a global builtin function.
//
// Example:
//
//	upperFn := starlark.NewBuiltin("upper", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
//	    // implementation
//	})
//	interp := starlark.New(starlark.WithBuiltin("upper", upperFn))
//
// In Starlark:
//
//	name = upper("go")
func WithBuiltin(name string, fn *starlark.Builtin) Option {
	return func(i *Interpreter) {
		i.predeclared[name] = fn
	}
}

// WithTrustedConfig lets load() read outside the directory of the executed
// file. Without it, load() is confined to that directory. Use it only for
// configuration the user owns.
func WithTrustedConfig() Option {
	return func(i *Interpreter) { i.trusted = true }
}

// WithMemoryBudget sets how many bytes the heap may grow while a file executes
// before the script is canceled; 0 disables the limit. See watchMemory for
// what it can and cannot stop.
func WithMemoryBudget(bytes uint64) Option {
	return func(i *Interpreter) { i.memoryBudget = bytes }
}

// WithMaxSteps sets the execution step budget of the interpreter's threads.
// The budget is cumulative across files executed on the same thread.
func WithMaxSteps(n uint64) Option {
	return func(i *Interpreter) {
		i.maxSteps = n
	}
}

// New creates a configured interpreter.
//
// Example:
//
//	interp := starlark.New(
//	    starlark.WithModule("registry", registryModule),
//	    starlark.WithBuiltin("upper", upperFn),
//	)
func New(opts ...Option) *Interpreter {
	i := &Interpreter{
		predeclared:  make(starlark.StringDict),
		thread:       &starlark.Thread{Name: "main"},
		fileOptions:  defaultFileOptions,
		maxSteps:     defaultMaxSteps,
		memoryBudget: defaultMemoryBudget,
	}

	// Apply options
	for _, opt := range opts {
		opt(i)
	}
	i.thread.SetMaxExecutionSteps(i.maxSteps)

	// Create loader with predeclared values
	loaderOpts := []LoaderOption{
		WithLoaderPredeclared(i.predeclared),
		WithLoaderFileOptions(i.fileOptions),
	}
	if i.trusted {
		loaderOpts = append(loaderOpts, WithTrustedLoads())
	}
	i.loader = NewLoader(loaderOpts...)

	// Set up load function on thread
	i.thread.Load = i.loader.Load

	return i
}

// ExecFile executes a Starlark file and returns the global bindings.
//
// The file path can be absolute or relative to the current working directory.
// Returns an error with source location information if execution fails.
//
// Example:
//
//	globals, err := interp.ExecFile("config.star")
//	if err != nil {
//	    log.Fatal(starlark.FormatError(err))
//	}
//	name, _ := globals["name"]
func (i *Interpreter) ExecFile(filename string) (starlark.StringDict, error) {
	// Resolve to absolute path
	absPath, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}

	leave, err := i.loader.enter(filepath.Dir(absPath))
	if err != nil {
		return nil, err
	}
	defer leave()

	src, err := i.loader.readEntry(absPath)
	if err != nil {
		return nil, err
	}

	stopWatch := i.watchMemory()

	// Execute
	globals, err := starlark.ExecFileOptions(i.fileOptions, i.thread, absPath, src, i.predeclared)
	// A cancel that fires just as the script finishes must not leave the
	// thread canceled for the next file.
	if stopWatch() && err == nil {
		i.thread.Uncancel()
	}
	if err != nil {
		return nil, WrapError(err)
	}

	return globals, nil
}

// Thread returns the Starlark thread.
// This is useful for advanced use cases like setting thread-local values.
func (i *Interpreter) Thread() *starlark.Thread {
	return i.thread
}
