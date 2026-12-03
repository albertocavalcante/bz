package releasegate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
)

// Release is the subset of a GitHub release the gate inspects.
type Release struct {
	ID         int64  `json:"id"`
	TagName    string `json:"tag_name"`
	HTMLURL    string `json:"html_url"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

// Asset is a release asset as reported by GitHub.
type Asset struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Digest string `json:"digest"`
}

// Client is the GitHub access the publish sequence needs.
type Client interface {
	ListReleases(ctx context.Context, repo string) ([]Release, error)
	TagCommit(ctx context.Context, repo, tag string) (string, error)
	// CreateDraft creates a draft prerelease from files in dir and returns its URL.
	CreateDraft(ctx context.Context, repo, tag, dir string, files []string) (string, error)
	ListAssets(ctx context.Context, repo string, releaseID int64) ([]Asset, error)
	// Publish turns the draft into a published prerelease that is not latest.
	Publish(ctx context.Context, repo string, releaseID int64) (string, error)
}

// PublishOptions describes one publish. Commit is the commit the archives were
// built from.
type PublishOptions struct {
	Dir    string
	Repo   string
	Tag    string
	Commit string
	DryRun bool
	Out    io.Writer
}

// Publish uploads a draft, verifies what GitHub stored, and publishes it. The
// release directory is read through fsys, which must hold the files of
// opts.Dir. With DryRun it prints the planned calls and makes none.
func Publish(ctx context.Context, c Client, fsys fs.FS, opts PublishOptions) error {
	files := ExpectedAssets()
	if opts.DryRun {
		if err := checkAssetFiles(fsys, files); err != nil {
			return err
		}
		printPlan(opts, files)
		return nil
	}

	releases, err := c.ListReleases(ctx, opts.Repo)
	if err != nil {
		return err
	}
	if len(releasesForTag(releases, opts.Tag)) != 0 {
		return fmt.Errorf("a release or draft already exists for %s; see the release recovery instructions", opts.Tag)
	}
	if err := verifyTagCommit(ctx, c, opts); err != nil {
		return err
	}
	if err := checkAssetFiles(fsys, files); err != nil {
		return err
	}

	draftURL, err := c.CreateDraft(ctx, opts.Repo, opts.Tag, opts.Dir, files)
	if err != nil {
		return err
	}
	fmt.Fprintf(opts.Out, "Uploaded draft %s\n", draftURL)

	releases, err = c.ListReleases(ctx, opts.Repo)
	if err != nil {
		return err
	}
	draft, err := newDraft(releasesForTag(releases, opts.Tag), draftURL)
	if err != nil {
		return err
	}

	local, err := localDigests(fsys, files)
	if err != nil {
		return err
	}
	uploaded, err := c.ListAssets(ctx, opts.Repo, draft.ID)
	if err != nil {
		return err
	}
	if err := compareAssets(local, uploaded); err != nil {
		return err
	}
	if err := verifyTagCommit(ctx, c, opts); err != nil {
		return err
	}

	url, err := c.Publish(ctx, opts.Repo, draft.ID)
	if err != nil {
		return err
	}
	fmt.Fprintln(opts.Out, url)
	return nil
}

func releasesForTag(all []Release, tag string) []Release {
	var out []Release
	for _, r := range all {
		if r.TagName == tag {
			out = append(out, r)
		}
	}
	return out
}

func verifyTagCommit(ctx context.Context, c Client, opts PublishOptions) error {
	actual, err := c.TagCommit(ctx, opts.Repo, opts.Tag)
	if err != nil {
		return err
	}
	if actual != opts.Commit {
		return fmt.Errorf("tag %s does not point to built commit %s\nnote: the tag points to %s", opts.Tag, opts.Commit, actual)
	}
	return nil
}

func newDraft(releases []Release, draftURL string) (Release, error) {
	if len(releases) == 1 && releases[0].Draft && releases[0].Prerelease && releases[0].HTMLURL == draftURL {
		return releases[0], nil
	}
	return Release{}, errors.New("expected exactly one newly created prerelease draft")
}

// checkAssetFiles requires the release directory to hold exactly the expected
// assets: the workflow's globs must match every file and nothing else.
func checkAssetFiles(fsys fs.FS, want []string) error {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return err
	}
	var have []string
	for _, e := range entries {
		if e.Type().IsRegular() {
			have = append(have, e.Name())
		}
	}
	slices.Sort(have)
	sorted := slices.Sorted(slices.Values(want))
	if slices.Equal(have, sorted) {
		return nil
	}
	return fmt.Errorf("release directory does not hold the %d expected assets\n%s", len(want), diffLines(sorted, have))
}

// localDigests returns the lines GitHub is expected to report, one per asset:
// name, state and digest separated by tabs.
func localDigests(fsys fs.FS, files []string) ([]string, error) {
	lines := make([]string, 0, len(files))
	for _, name := range files {
		sum, _, err := fileSHA256(fsys, name)
		if err != nil {
			return nil, err
		}
		lines = append(lines, fmt.Sprintf("%s\tuploaded\tsha256:%s", name, sum))
	}
	slices.Sort(lines)
	return lines, nil
}

func compareAssets(local []string, uploaded []Asset) error {
	got := make([]string, 0, len(uploaded))
	for _, a := range uploaded {
		got = append(got, fmt.Sprintf("%s\t%s\t%s", a.Name, a.State, a.Digest))
	}
	slices.Sort(got)
	if slices.Equal(local, got) {
		return nil
	}
	return fmt.Errorf("uploaded assets differ from the local files: expected %d assets, got %d\n%s",
		len(local), len(got), diffLines(local, got))
}

// diffLines lists lines only in want with "-" and lines only in got with "+".
func diffLines(want, got []string) string {
	var b strings.Builder
	for _, l := range want {
		if !slices.Contains(got, l) {
			fmt.Fprintf(&b, "-%s\n", l)
		}
	}
	for _, l := range got {
		if !slices.Contains(want, l) {
			fmt.Fprintf(&b, "+%s\n", l)
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func printPlan(opts PublishOptions, files []string) {
	fmt.Fprintf(opts.Out, "dry run: no GitHub calls are made. Planned calls for %s in %s:\n", opts.Tag, opts.Repo)
	steps := []string{
		"list releases, and refuse if one or a draft exists for the tag",
		"verify the tag points to " + opts.Commit,
		fmt.Sprintf("gh release create %s %s --draft --prerelease --verify-tag --latest=false --generate-notes", opts.Tag, strings.Join(files, " ")),
		"list releases, and require exactly one new prerelease draft",
		"compare the draft's asset names, states and digests with the local sha256",
		"verify the tag still points to " + opts.Commit,
		"publish the draft as a prerelease with latest=false",
	}
	for i, s := range steps {
		fmt.Fprintf(opts.Out, "%d. %s\n", i+1, s)
	}
}
