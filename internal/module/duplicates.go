package module

import (
	"fmt"

	ast "github.com/albertocavalcante/go-bzlmod-ast"
	"github.com/albertocavalcante/go-bzlmod-ast/third_party/buildtools/build"
)

// depSite is one evaluation of a bazel_dep statement. A file included twice
// yields two sites for the same statement.
type depSite struct {
	dep   *ast.BazelDep
	src   *ast.ModuleFile // the file that declares dep
	file  string
	root  string // name shown for the root file
	chain []ast.IncludeSite
}

func (s depSite) String() string {
	return position(s.file, s.dep.Pos.Start.Line, s.dep.Pos.Start.Column, includeSteps(s.root, s.chain))
}

// repoName is the name the dependency is visible under. It is "" when the
// dependency creates no repo (repo_name = None) or when repo_name is not a
// string literal: the value is unknown, and a file Bazel accepts must never be
// rejected on a guess.
func (s depSite) repoName() string {
	d := s.dep
	switch {
	case d.IsNodepDep:
		return ""
	case d.RepoName.String() != "":
		return d.RepoName.String()
	case s.hasComputedRepoName():
		return ""
	default:
		return d.Name.String()
	}
}

// hasComputedRepoName reports whether the bazel_dep call passes repo_name as
// something other than a string literal, which go-bzlmod-ast leaves empty.
func (s depSite) hasComputedRepoName() bool {
	return computedArgument(s.src, s.dep, "repo_name")
}

// computedArgument reports whether the call behind stmt, declared in src,
// passes the keyword argument name as something other than a string literal.
func computedArgument(src *ast.ModuleFile, stmt ast.Statement, name string) bool {
	for _, raw := range src.Raw().Stmt {
		call, ok := raw.(*build.CallExpr)
		if !ok || !startsAt(call, stmt.Span().Start) {
			continue
		}
		for _, arg := range call.List {
			kw, ok := arg.(*build.AssignExpr)
			if !ok {
				continue
			}
			if id, ok := kw.LHS.(*build.Ident); ok && id.Name == name {
				_, literal := kw.RHS.(*build.StringExpr)
				return !literal
			}
		}
	}
	return false
}

// computed reports whether the call behind stmt passes the keyword argument
// name as something other than a string literal.
func (f *File) computed(stmt ast.Statement, name string) bool {
	src := f.raw
	if s, ok := f.sources[stmt]; ok {
		src = s
	}
	return src != nil && computedArgument(src, stmt, name)
}

// ComputedVersion reports whether a bazel_dep call passes its version as
// something other than a string literal, such as a variable. go-bzlmod-ast
// leaves such a version empty, as it does an omitted one.
func (f *File) ComputedVersion(dep *ast.BazelDep) bool {
	return f.computed(dep, "version")
}

// ComputedOverrideVersion reports whether a single_version_override of the
// named module passes its version as something other than a string literal,
// which go-bzlmod-ast leaves empty, so the override does not appear to pin.
func (f *File) ComputedOverrideVersion(name string) bool {
	for _, o := range f.Overrides {
		if _, ok := o.(*ast.SingleVersionOverride); ok && o.ModuleName().String() == name && f.computed(o, "version") {
			return true
		}
	}
	return false
}

// DuplicateDepError reports two bazel_dep evaluations that use the same repo
// name. Bazel rejects this in ModuleThreadContext.addRepoNameUsage, called from
// ModuleFileGlobals.bazelDep (Bazel 8.2.1, tag 615b63d): "The repo name '%s' is already
// being used by a bazel_dep at %s". include() has no deduplication, so a file
// included twice fails the same way.
type DuplicateDepError struct {
	RepoName    string
	First, Then string
	SameStmt    bool
}

func (e *DuplicateDepError) Error() string {
	help := "remove one declaration, or give one of them a different repo_name"
	if e.SameStmt {
		help = "include the file only once"
	}
	return fmt.Sprintf("%s: the repo name %q is already used by the bazel_dep at %s\n  note: %s\n  help: %s",
		e.Then, e.RepoName, e.First, repoNameNote, help)
}

// Unwrap lets callers that match ErrAmbiguousDep keep working.
func (e *DuplicateDepError) Unwrap() error { return ErrAmbiguousDep }

const repoNameNote = "Bazel rejects a repo name used by two bazel_dep() calls"

// RepoNameInUseError reports a bazel_dep that cannot be added because an
// existing one already uses its repo name.
type RepoNameInUseError struct {
	Module, RepoName string
	UsedAt           string // position of the bazel_dep that uses the name
	File             string // file that declares it
}

func (e *RepoNameInUseError) Error() string {
	return fmt.Sprintf("cannot add %s: the repo name %q is already used by the bazel_dep at %s\n  note: %s\n  help: edit %s to give the existing dependency another repo_name, then add %s again",
		e.Module, e.RepoName, e.UsedAt, repoNameNote, e.File, e.Module)
}

// repoNameSite returns the first bazel_dep that uses repo name name.
func (f *File) repoNameSite(name string) (depSite, bool) {
	for _, s := range f.depSites {
		if s.repoName() == name {
			return s, true
		}
	}
	return depSite{}, false
}

// checkDuplicateDeps returns the first bazel_dep, in evaluation order, whose
// repo name an earlier one already uses.
func checkDuplicateDeps(sites []depSite) error {
	first := map[string]depSite{}
	for _, s := range sites {
		name := s.repoName()
		if name == "" {
			continue
		}
		prev, ok := first[name]
		if !ok {
			first[name] = s
			continue
		}
		return &DuplicateDepError{
			RepoName: name,
			First:    prev.String(),
			Then:     s.String(),
			SameStmt: prev.dep == s.dep,
		}
	}
	return nil
}

func startsAt(e build.Expr, pos ast.Position) bool {
	start, _ := e.Span()
	return start.Line == pos.Line && start.LineRune == pos.Column
}
