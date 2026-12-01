package starlark

import (
	"os"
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

	// searchPaths for module resolution
	searchPaths []string

	// fileOptions controls Starlark parsing and execution options
	fileOptions *syntax.FileOptions

	// maxSteps is the execution step budget of each thread.
	maxSteps uint64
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

// WithPredeclared adds a predeclared value to globals.
// This can be any Starlark value (string, int, dict, struct, etc.).
//
// Example:
//
//	interp := starlark.New(starlark.WithPredeclared("VERSION", starlark.String("1.0.0")))
//
// In Starlark:
//
//	print(VERSION)  # prints "1.0.0"
func WithPredeclared(name string, value starlark.Value) Option {
	return func(i *Interpreter) {
		i.predeclared[name] = value
	}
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
//	    starlark.WithPredeclared("DEBUG", starlark.Bool(true)),
//	)
func New(opts ...Option) *Interpreter {
	i := &Interpreter{
		predeclared: make(starlark.StringDict),
		thread:      &starlark.Thread{Name: "main"},
		fileOptions: defaultFileOptions,
		maxSteps:    defaultMaxSteps,
	}

	// Apply options
	for _, opt := range opts {
		opt(i)
	}
	i.thread.SetMaxExecutionSteps(i.maxSteps)

	// Create loader with search paths and predeclared values
	i.loader = NewLoader(
		WithSearchPaths(i.searchPaths...),
		WithLoaderPredeclared(i.predeclared),
		WithLoaderFileOptions(i.fileOptions),
	)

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

	// Read the file
	src, err := os.ReadFile(absPath)
	if err != nil {
		return nil, err
	}

	// Execute
	globals, err := starlark.ExecFileOptions(i.fileOptions, i.thread, absPath, src, i.predeclared)
	if err != nil {
		return nil, WrapError(err)
	}

	return globals, nil
}

// ExecSource executes Starlark source code directly and returns the global bindings.
// The filename parameter is used for error messages.
//
// Example:
//
//	globals, err := interp.ExecSource("<inline>", `x = 1 + 2`)
func (i *Interpreter) ExecSource(filename string, src []byte) (starlark.StringDict, error) {
	globals, err := starlark.ExecFileOptions(i.fileOptions, i.thread, filename, src, i.predeclared)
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
