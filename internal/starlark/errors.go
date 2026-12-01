package starlark

import (
	"errors"
	"fmt"
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/albertocavalcante/bz/internal/display"
)

// Sentinel errors for Starlark operations.
var (
	// ErrCyclicLoad indicates a circular dependency in load() statements.
	ErrCyclicLoad = errors.New("cyclic load detected")

	// ErrModuleNotFound indicates the requested module file does not exist.
	ErrModuleNotFound = errors.New("module not found")

	// ErrInvalidType indicates a type conversion error.
	ErrInvalidType = errors.New("invalid type")
)

// Error wraps a Starlark error with source context.
type Error struct {
	// Pos is the source position where the error occurred.
	Pos syntax.Position

	// Message is the error message.
	Message string

	// Cause is the underlying error, if any.
	Cause error

	// Source is the source line content, if available.
	Source string

	// Help is a one-line suggestion for fixing the problem.
	Help string
}

// Error implements the error interface. Text from the script is untrusted, so
// it is escaped here. fail() messages arrive already escaped by
// FailError.Error; escaping is idempotent.
func (e *Error) Error() string {
	var b strings.Builder

	// Write position if available
	if e.Pos.IsValid() {
		fmt.Fprintf(&b, "%s:%d:%d: ", display.Escape(e.Pos.Filename()), e.Pos.Line, e.Pos.Col)
	}

	// Write message
	b.WriteString(display.Escape(e.Message))

	// Write source snippet if available
	if e.Source != "" {
		b.WriteString("\n  ")
		b.WriteString(strings.TrimSpace(e.Source))
		if e.Pos.Col > 0 {
			b.WriteString("\n  ")
			b.WriteString(strings.Repeat(" ", int(e.Pos.Col-1)))
			b.WriteString("^")
		}
	}

	if e.Help != "" {
		b.WriteString("\n  help: ")
		b.WriteString(e.Help)
	}

	return b.String()
}

// Unwrap returns the underlying error.
func (e *Error) Unwrap() error {
	return e.Cause
}

type helpError struct {
	err  error
	help string
}

func (e *helpError) Error() string { return e.err.Error() }
func (e *helpError) Unwrap() error { return e.err }

// WithHelp attaches a one-line fix suggestion that WrapError shows to the user.
func WithHelp(err error, help string) error {
	return &helpError{err: err, help: help}
}

// stepLimitMessage is the text go.starlark.net reports when
// Thread.SetMaxExecutionSteps is exceeded (starlark/interp.go, Thread.Cancel).
const stepLimitMessage = "Starlark computation cancelled: too many steps" //nolint:misspell // upstream spelling

// WrapError wraps a Starlark error with its source position and a help line.
func WrapError(err error) error {
	if err == nil {
		return nil
	}

	var wrapped *Error
	if errors.As(err, &wrapped) {
		return wrapped
	}

	var evalErr *starlark.EvalError
	if errors.As(err, &evalErr) {
		return &Error{
			Pos:     innermostPosition(evalErr.CallStack),
			Message: evalErr.Msg,
			Cause:   err,
			Help:    helpFor(err, evalErr.Msg),
		}
	}

	var syntaxErr syntax.Error
	if errors.As(err, &syntaxErr) {
		return &Error{
			Pos:     syntaxErr.Pos,
			Message: syntaxErr.Msg,
			Cause:   err,
		}
	}

	var resolveErrs resolve.ErrorList
	if errors.As(err, &resolveErrs) && len(resolveErrs) > 0 {
		return &Error{
			Pos:     resolveErrs[0].Pos,
			Message: resolveErrs[0].Msg,
			Cause:   err,
		}
	}

	return err
}

func innermostPosition(stack starlark.CallStack) syntax.Position {
	for i := range stack {
		if pos := stack.At(i).Pos; pos.Line > 0 {
			return pos
		}
	}
	return syntax.Position{}
}

// stackOverflowMessage is the error go.starlark.net returns when the call
// depth limit is exceeded (starlark/interp.go, CallInternal).
const stackOverflowMessage = "Starlark stack overflow"

// helpFor matches whole messages so a script's own fail("...") text cannot
// trigger runtime-limit help. The step-limit position is the frame PC mapped
// through the line table, which records only some instructions, so the line
// can lag where execution stopped.
func helpFor(err error, msg string) string {
	var h *helpError
	switch {
	case errors.As(err, &h):
		return h.help
	case msg == stepLimitMessage:
		return "the script ran past the execution step limit; look for an unbounded loop or runaway recursion near this location"
	case msg == stackOverflowMessage:
		return "a function calls itself without end; add a base case"
	}
	return ""
}

// FormatError formats any error with improved readability.
// For Starlark errors, this provides source context.
// For other errors, this returns the standard error string.
func FormatError(err error) string {
	if err == nil {
		return ""
	}

	// Check if it's already our wrapped error
	var starlarkErr *Error
	if errors.As(err, &starlarkErr) {
		return starlarkErr.Error()
	}

	// Format Starlark evaluation errors nicely
	var evalErr *starlark.EvalError
	if errors.As(err, &evalErr) {
		return formatEvalError(evalErr)
	}

	// Format syntax errors
	var syntaxErr syntax.Error
	if errors.As(err, &syntaxErr) {
		return fmt.Sprintf("%s:%d:%d: %s", syntaxErr.Pos.Filename(), syntaxErr.Pos.Line, syntaxErr.Pos.Col, syntaxErr.Msg)
	}

	return err.Error()
}

// formatEvalError formats an evaluation error with its backtrace.
func formatEvalError(err *starlark.EvalError) string {
	var b strings.Builder

	b.WriteString("error: ")
	b.WriteString(err.Msg)
	b.WriteString("\n")

	// Include backtrace
	backtrace := err.Backtrace()
	if backtrace != "" {
		b.WriteString("\nBacktrace:\n")
		b.WriteString(backtrace)
	}

	return b.String()
}

// NewTypeError creates a type conversion error.
func NewTypeError(expected, got string) error {
	return fmt.Errorf("%w: expected %s, got %s", ErrInvalidType, expected, got)
}

// NewTypeErrorf creates a formatted type conversion error.
func NewTypeErrorf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidType, fmt.Sprintf(format, args...))
}
