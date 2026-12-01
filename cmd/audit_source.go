package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	bzlmodregistry "github.com/albertocavalcante/go-bzlmod/registry"

	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

// osvGIT is OSV's ecosystem for upstream Git repositories. OSV matches a tag
// against the tags its records enumerate for the repository
// (https://ossf.github.io/osv-schema/#affectedversions-field).
const osvGIT = "GIT"

// Upstream is the OSV query bz sends for a module: its upstream repository at
// the tag the registry source fetches.
type Upstream struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Version   string `json:"version"`
}

// Coverage statuses of a direct dependency.
const (
	statusChecked     = "checked"
	statusUnmatchable = "unmatchable"
	statusFailed      = "failed"
)

// ModuleCoverage says what bz did for one direct dependency: the OSV query it
// sent (checked), or why it sent none (unmatchable) or got no answer (failed).
type ModuleCoverage struct {
	Module  string    `json:"module"`
	Version string    `json:"version"`
	Status  string    `json:"status"`
	Query   *Upstream `json:"query,omitempty"`
	Reason  string    `json:"reason,omitempty"`
}

// planQuery decides the OSV query for one direct dependency of f. With an
// ecosystem the module name is the package name; otherwise the registry's
// source.json leads to the upstream repository and tag. An overridden module
// is queried only when Override.LookupVersion says bz's registry describes it
// and Bazel builds one version of it: the pinned one for single_version_override
// (Bazel 9.3.3, Discovery.applyOverrides). Under multiple_version_override each
// dependent gets the lowest allowed version at or above its own, and several
// can coexist (Selection.computeSelectionGroup, allowedVersionSet.ceiling), so
// no single version describes the module.
func planQuery(ctx context.Context, f *module.File, reg registry.Registry, ecosystem, name, version string) ModuleCoverage {
	cov := ModuleCoverage{Module: name, Version: version}
	unmatchable := func(reason string) ModuleCoverage {
		cov.Status, cov.Reason = statusUnmatchable, reason
		return cov
	}
	if ov, ok := f.VersionOverride(name); ok {
		looked, lookup := ov.LookupVersion(version)
		switch {
		case lookup && ov.Type != module.OverrideMultipleVersion:
			cov.Version = looked
		case lookup || !ov.FromDefaultRegistry():
			reason := ov.SkipReason()
			if ov.Registry != "" {
				reason = "Bazel fetches it from the override's registry, which bz does not query"
			}
			return unmatchable(fmt.Sprintf("overridden (%s) at %s: %s", ov.Kind(), ov.Location(filepath.Base(f.Path)), reason))
		}
	}
	if cov.Version == "" {
		return unmatchable("the bazel_dep has no version")
	}
	if ecosystem != "" {
		cov.Query = &Upstream{Ecosystem: ecosystem, Name: name, Version: cov.Version}
		return cov
	}

	sg, ok := reg.(registry.SourceGetter)
	if !ok {
		return unmatchable("the registry cannot serve source.json")
	}
	data, err := sg.GetSource(ctx, name, cov.Version)
	switch {
	case errors.Is(err, registry.ErrModuleNotFound), errors.Is(err, registry.ErrVersionNotFound):
		return unmatchable("the registry has no source.json for this version")
	case err != nil:
		cov.Status, cov.Reason = statusFailed, "source.json lookup failed: "+err.Error()
		return cov
	}
	var src bzlmodregistry.Source
	if json.Unmarshal(data, &src) != nil {
		cov.Status, cov.Reason = statusFailed, "the registry's source.json is not valid JSON"
		return cov
	}
	up, err := upstreamOf(&src)
	if err != nil {
		return unmatchable(err.Error())
	}
	cov.Query = &up
	return cov
}

var (
	gitHubName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	commitHash = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// validGitHubName reports whether s can be a GitHub owner or repository name.
func validGitHubName(s string) bool {
	return gitHubName.MatchString(s) && s != "." && s != ".."
}

// errPinsCommit marks a source fetched by commit: OSV can be queried by
// commit, but bz does not do that yet.
var errPinsCommit = errors.New("the source is pinned to a commit, which bz cannot look up yet")

// upstreamOf maps a registry source.json to the GitHub repository and tag it
// fetches. Only GitHub release assets and tag archives (and git_repository
// tags) identify a tag reliably; anything else is reported as unmatchable.
func upstreamOf(src *bzlmodregistry.Source) (Upstream, error) {
	switch {
	case src.IsArchive():
		var err error
		for _, raw := range append([]string{src.URL}, src.MirrorURLs...) {
			var up Upstream
			if up, err = gitHubArchiveTag(raw); err == nil {
				return up, nil
			}
			if errors.Is(err, errPinsCommit) {
				return Upstream{}, err
			}
		}
		return Upstream{}, err
	case src.IsGitRepository():
		repo, err := gitHubRepo(src.Remote)
		if err != nil {
			return Upstream{}, err
		}
		if src.Tag == "" {
			return Upstream{}, errPinsCommit
		}
		return Upstream{Ecosystem: osvGIT, Name: repo, Version: src.Tag}, nil
	default:
		return Upstream{}, fmt.Errorf("a %s source has no upstream repository bz can query", src.Type)
	}
}

// gitHubArchiveTag reads the tag from a GitHub release asset URL
// (/<owner>/<repo>/releases/download/<tag>/<asset>) or tag archive URL
// (/<owner>/<repo>/archive/refs/tags/<tag>.tar.gz, or /archive/<tag>.zip).
func gitHubArchiveTag(raw string) (Upstream, error) {
	repo, rest, err := splitGitHubURL(raw)
	if err != nil {
		return Upstream{}, err
	}
	var tag string
	switch {
	case len(rest) == 4 && rest[0] == "releases" && rest[1] == "download":
		tag = rest[2]
	case len(rest) == 4 && rest[0] == "archive" && rest[1] == "refs" && rest[2] == "tags":
		tag = trimArchiveExt(rest[3])
	case len(rest) == 2 && rest[0] == "archive":
		tag = trimArchiveExt(rest[1])
		if commitHash.MatchString(tag) {
			return Upstream{}, errPinsCommit
		}
	}
	if tag == "" {
		return Upstream{}, errors.New("the source archive is on GitHub but is not a release asset or tag archive")
	}
	return Upstream{Ecosystem: osvGIT, Name: repo, Version: tag}, nil
}

// gitHubRepo returns the canonical https://github.com/<owner>/<repo> URL of a
// git_repository remote.
func gitHubRepo(remote string) (string, error) {
	repo, rest, err := splitGitHubURL(remote)
	if err != nil {
		return "", err
	}
	if len(rest) > 0 {
		return "", errors.New("the git_repository remote is not a GitHub repository URL")
	}
	return repo, nil
}

// splitGitHubURL splits an https://github.com URL into the repository URL and
// the remaining path segments. Neither the URL nor its credentials go into the
// result or an error, since a registry URL may carry credentials; the host is
// enough to explain.
func splitGitHubURL(raw string) (string, []string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", nil, errors.New("the source URL cannot be parsed")
	}
	if !strings.EqualFold(u.Hostname(), "github.com") {
		return "", nil, fmt.Errorf("the source is on %s, not on github.com", u.Hostname())
	}
	if u.Scheme != "https" {
		return "", nil, fmt.Errorf("the source URL uses %s, not https", u.Scheme)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || !validGitHubName(parts[0]) || !validGitHubName(strings.TrimSuffix(parts[1], ".git")) {
		return "", nil, errors.New("the source URL names no GitHub repository")
	}
	repo := "https://github.com/" + parts[0] + "/" + strings.TrimSuffix(parts[1], ".git")
	return repo, parts[2:], nil
}

// trimArchiveExt drops the archive extension GitHub adds to a ref.
func trimArchiveExt(name string) string {
	for _, ext := range []string{".tar.gz", ".zip"} {
		if ref, ok := strings.CutSuffix(name, ext); ok {
			return ref
		}
	}
	return ""
}
