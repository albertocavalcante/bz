package module

import (
	"fmt"

	ast "github.com/albertocavalcante/go-bzlmod-ast"
)

// depSite is one evaluation of a bazel_dep statement. A file included twice
// yields two sites for the same statement.
type depSite struct {
	dep   *ast.BazelDep
	file  string
	chain []ast.IncludeSite
}

func (s depSite) String() string {
	loc := fmt.Sprintf("%s:%d:%d", s.file, s.dep.Pos.Start.Line, s.dep.Pos.Start.Column)
	if len(s.chain) == 0 {
		return loc
	}
	includer := moduleFileName
	if len(s.chain) > 1 {
		includer = s.chain[len(s.chain)-2].Path
	}
	site := s.chain[len(s.chain)-1]
	return fmt.Sprintf("%s (included at %s:%d:%d)", loc, includer, site.Pos.Start.Line, site.Pos.Start.Column)
}

// repoName is the name the dependency is visible under, or "" for a nodep
// dependency (repo_name = None), which creates no repo.
func repoName(d *ast.BazelDep) string {
	switch {
	case d.IsNodepDep:
		return ""
	case d.RepoName.String() != "":
		return d.RepoName.String()
	default:
		return d.Name.String()
	}
}

// DuplicateDepError reports two bazel_dep evaluations that use the same repo
// name. Bazel rejects this in ModuleThreadContext.addRepoNameUsage, called from
// ModuleFileGlobals.bazelDep (Bazel 8.2.1): "The repo name '%s' is already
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
	return fmt.Sprintf("%s: the repo name %q is already used by the bazel_dep at %s\n  note: Bazel rejects a repo name used by two bazel_dep() calls\n  help: %s",
		e.Then, e.RepoName, e.First, help)
}

// Unwrap lets callers that match ErrAmbiguousDep keep working.
func (e *DuplicateDepError) Unwrap() error { return ErrAmbiguousDep }

// checkDuplicateDeps returns the first bazel_dep, in evaluation order, whose
// repo name an earlier one already uses.
func checkDuplicateDeps(sites []depSite) error {
	first := map[string]depSite{}
	for _, s := range sites {
		name := repoName(s.dep)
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
