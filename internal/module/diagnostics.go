package module

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	ast "github.com/albertocavalcante/go-bzlmod-ast"
	"github.com/albertocavalcante/go-bzlmod-ast/third_party/buildtools/build"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/display"
)

// Every MODULE.bazel diagnostic names its file the same way: relative to the
// workspace root with forward slashes, "MODULE.bazel" for the root file. A
// diagnostic inside an included file also names the include() calls that led
// to it, innermost first:
//
//	deps/b.MODULE.bazel:1:1 (included at deps/a.MODULE.bazel:3:1, included at MODULE.bazel:2:1): message

// includeStep is one include() call: the file that contains it and where.
type includeStep struct {
	file      string
	line, col int
}

// includeSteps converts an include chain, outermost first, to the call sites
// it names.
func includeSteps(root string, chain []ast.IncludeSite) []includeStep {
	steps := make([]includeStep, len(chain))
	includer := root
	for i, site := range chain {
		steps[i] = includeStep{file: includer, line: site.Pos.Start.Line, col: site.Pos.Start.Column}
		includer = site.Path
	}
	return steps
}

// position renders file:line:col followed by the include chain.
func position(file string, line, col int, steps []includeStep) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s:%d:%d", bzconfig.DisplayPath(file), line, col)
	for i, step := range slices.Backward(steps) {
		sep := " ("
		if i < len(steps)-1 {
			sep = ", "
		}
		fmt.Fprintf(&b, "%sincluded at %s:%d:%d", sep, bzconfig.DisplayPath(step.file), step.line, step.col)
	}
	if len(steps) > 0 {
		b.WriteByte(')')
	}
	return b.String()
}

// diagnostic is an error with a rewritten message that still matches the
// error it describes under errors.Is and errors.As.
type diagnostic struct {
	msg string
	err error
}

func (d *diagnostic) Error() string { return d.msg }
func (d *diagnostic) Unwrap() error { return d.err }

// diagnostics formats the errors of one workspace load. root is the path the
// parser knows the root file by and shown is the name to print for it.
type diagnostics struct {
	root, shown string
	// noHelp leaves out help lines about the user's syntax, for checks of
	// text bz generated itself.
	noHelp bool
}

func (d diagnostics) file(name string) string {
	if name == d.root {
		return d.shown
	}
	return name
}

// parseError positions a syntax or statement error at its own file.
func (d diagnostics) parseError(e *ast.ParseError, steps []includeStep) error {
	pos, msg, help := e.Pos, e.Message, ""
	var syntax build.ParseError
	if pos.Line == 0 && errors.As(e.Wrapped, &syntax) {
		// A file that does not parse reports no position of its own; the
		// buildtools error underneath has it.
		pos = ast.Position{Filename: syntax.Filename, Line: syntax.Pos.Line, Column: syntax.Pos.LineRune}
		msg = syntax.Message
	}
	if h := cmp.Or(syntaxHelp(msg), versionHelp(msg)); h != "" && !d.noHelp {
		help = "\n  help: " + h
	}
	return &diagnostic{msg: fmt.Sprintf("%s: %s%s", position(d.file(pos.Filename), pos.Line, pos.Column, steps), msg, help), err: e}
}

// versionHelp names the allowed characters when a declared version does not
// match Bazel's grammar.
func versionHelp(msg string) string {
	if strings.HasSuffix(msg, "does not match version pattern") {
		return "a version is RELEASE[-PRERELEASE][+BUILD] using only A-Z, a-z, 0-9, '.', '-' and '+' ('_' is not allowed)"
	}
	return ""
}

var syntaxNearWord = regexp.MustCompile(`^syntax error near ([A-Za-z_][A-Za-z0-9_]*)$`)

// starlarkKeywords are words a "near <word>" error cannot blame on a missing
// comma.
var starlarkKeywords = map[string]bool{
	"and": true, "else": true, "elif": true, "for": true, "if": true, "in": true,
	"not": true, "or": true, "pass": true, "def": true, "return": true, "lambda": true,
	"load": true, "break": true, "continue": true, "indent": true,
}

// syntaxHelp names the likely fix for the parser messages it can read
// reliably and returns "" for the rest (a stray ')' or '=', an unexpected
// character), where the parser's own wording is the better guide.
func syntaxHelp(msg string) string {
	switch {
	case msg == "syntax error":
		return "a bracket or string is still open at the end of the file, or a ',' is missing: check the last statement"
	case strings.HasSuffix(msg, "in string"):
		return "close the string with the same quote on the same line"
	case msg == "syntax error near indent":
		return "start each statement in the first column; indentation is only allowed inside brackets"
	}
	if m := syntaxNearWord.FindStringSubmatch(msg); len(m) == 2 && !starlarkKeywords[m[1]] {
		return fmt.Sprintf("a ',' (inside a call) or a line break may be missing before %s", m[1])
	}
	return ""
}

// stepsTo returns the include chain that reaches file, found among the
// statements of the expanded module.
func (d diagnostics) stepsTo(x *ast.ExpandedFile, file string) []includeStep {
	for _, es := range x.Statements {
		for i, site := range es.Chain {
			if site.Path == file {
				return includeSteps(d.shown, es.Chain[:i+1])
			}
		}
	}
	return nil
}

// includeError positions an include failure. A syntax error inside an
// included file is reported at its real position in that file, not as
// "unreadable" at the include() call.
func (d diagnostics) includeError(err error) error {
	var ie *ast.IncludeError
	if !errors.As(err, &ie) {
		return err
	}
	steps := includeSteps(d.shown, ie.Chain)

	if pe, ok := errors.AsType[*ast.ParseError](ie.Err); ok {
		includer := d.shown
		if n := len(ie.Chain); n > 0 {
			includer = ie.Chain[n-1].Path
		}
		perr := d.parseError(pe, append(steps, includeStep{file: includer, line: ie.Pos.Line, col: ie.Pos.Column}))
		return &diagnostic{msg: perr.Error(), err: ie}
	}

	msg := includeMessage(ie)
	return &diagnostic{msg: fmt.Sprintf("%s: %s%s", position(d.file(ie.Pos.Filename), ie.Pos.Line, ie.Pos.Column, steps), msg, includeHelp(ie)), err: ie}
}

// includeHelp names the fix, and for a limit the limit that was hit.
func includeHelp(ie *ast.IncludeError) string {
	switch {
	case errors.Is(ie, ast.ErrIncludeNotFound):
		return "\n  help: labels are relative to the workspace root, for example //deps:extra.MODULE.bazel"
	case errors.Is(ie, ast.ErrIncludeLimit):
		return fmt.Sprintf("\n  note: bz follows at most %d include() calls, %d levels deep, %d KiB per file and %d MiB in total\n  help: merge small included files or drop include() calls that are not needed",
			ast.DefaultIncludeMaxFiles, ast.DefaultIncludeMaxDepth, ast.DefaultIncludeFileBytes>>10, ast.DefaultIncludeTotalBytes>>20)
	}
	return ""
}

// includeMessage is the error's own text without its position, with every
// path shown through bzconfig.DisplayPath. A missing file is not followed by
// the file system's error, which repeats the path and names an internal call.
func includeMessage(ie *ast.IncludeError) string {
	var b strings.Builder
	b.WriteString(ie.Kind.Error())
	if ie.Label != "" {
		fmt.Fprintf(&b, ": %q", ie.Label)
	}
	if ie.Path != "" {
		fmt.Fprintf(&b, " (%s)", bzconfig.DisplayPath(ie.Path))
	}
	if ie.Detail != "" {
		b.WriteString(": " + display.Escape(ie.Detail))
	}
	if ie.Err != nil && !errors.Is(ie.Err, fs.ErrNotExist) {
		b.WriteString(": " + display.Escape(ie.Err.Error()))
	}
	return b.String()
}

// cleanReadError drops the raw path that a file system error embeds; the
// caller names the file through bzconfig.DisplayPath.
func cleanReadError(err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Err
	}
	return &diagnostic{msg: display.Escape(err.Error()), err: err}
}
