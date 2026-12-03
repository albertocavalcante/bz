package releasegate

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	testRepo   = "owner/bz"
	testTag    = "v0.1.0-rc.1"
	testCommit = "abc123"
	draftURL   = "https://github.com/owner/bz/releases/tag/untagged-1"
)

type fakeClient struct {
	calls []string

	existing   []Release
	tagCommits []string // returned by successive TagCommit calls
	assets     func(fsys fstest.MapFS) []Asset
	fsys       fstest.MapFS
	listed     int
	draft      Release
}

func (f *fakeClient) ListReleases(context.Context, string) ([]Release, error) {
	f.calls = append(f.calls, "ListReleases")
	f.listed++
	if f.listed == 1 {
		return f.existing, nil
	}
	return []Release{f.draft}, nil
}

func (f *fakeClient) TagCommit(context.Context, string, string) (string, error) {
	f.calls = append(f.calls, "TagCommit")
	c := f.tagCommits[0]
	f.tagCommits = f.tagCommits[1:]
	return c, nil
}

func (f *fakeClient) CreateDraft(_ context.Context, _, tag, _ string, files []string) (string, error) {
	f.calls = append(f.calls, "CreateDraft "+tag+" "+strings.Join(files, ","))
	return draftURL, nil
}

func (f *fakeClient) ListAssets(context.Context, string, int64) ([]Asset, error) {
	f.calls = append(f.calls, "ListAssets")
	return f.assets(f.fsys), nil
}

func (f *fakeClient) Publish(_ context.Context, _ string, id int64) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("Publish %d", id))
	return "https://github.com/owner/bz/releases/tag/" + testTag, nil
}

func goodAssets(fsys fstest.MapFS) []Asset {
	out := make([]Asset, 0, len(ExpectedAssets()))
	for _, name := range ExpectedAssets() {
		out = append(out, Asset{Name: name, State: "uploaded", Digest: "sha256:" + sumOf(fsys[name].Data)})
	}
	return out
}

func newFake() *fakeClient {
	fsys := withChecksums(releaseFS())
	return &fakeClient{
		fsys:       fsys,
		tagCommits: []string{testCommit, testCommit},
		assets:     goodAssets,
		draft:      Release{ID: 7, TagName: testTag, HTMLURL: draftURL, Draft: true, Prerelease: true},
	}
}

func publishFake(f *fakeClient, dry bool) (string, error) {
	var out bytes.Buffer
	err := Publish(context.Background(), f, f.fsys, PublishOptions{
		Dir: "release", Repo: testRepo, Tag: testTag, Commit: testCommit, DryRun: dry, Out: &out,
	})
	return out.String(), err
}

func TestPublish(t *testing.T) {
	createCall := "CreateDraft " + testTag + " " + strings.Join(ExpectedAssets(), ",")
	happy := []string{"ListReleases", "TagCommit", createCall, "ListReleases", "ListAssets", "TagCommit", "Publish 7"}

	tests := []struct {
		name      string
		setup     func(*fakeClient)
		wantErr   string
		wantCalls []string
	}{
		{"happy path", func(*fakeClient) {}, "", happy},
		{"release exists",
			func(f *fakeClient) { f.existing = []Release{{ID: 1, TagName: testTag, HTMLURL: "u"}} },
			"a release or draft already exists for v0.1.0-rc.1; see the release recovery instructions",
			[]string{"ListReleases"}},
		{"draft exists",
			func(f *fakeClient) { f.existing = []Release{{ID: 1, TagName: testTag, Draft: true}} },
			"a release or draft already exists for v0.1.0-rc.1;",
			[]string{"ListReleases"}},
		{"other tag's release is ignored",
			func(f *fakeClient) { f.existing = []Release{{ID: 1, TagName: "v0.1.0-rc.0"}} },
			"", happy},
		{"tag moved before upload",
			func(f *fakeClient) { f.tagCommits = []string{"def456"} },
			"tag v0.1.0-rc.1 does not point to built commit abc123\nnote: the tag points to def456",
			[]string{"ListReleases", "TagCommit"}},
		{"tag moved after upload",
			func(f *fakeClient) { f.tagCommits = []string{testCommit, "def456"} },
			"tag v0.1.0-rc.1 does not point to built commit abc123",
			[]string{"ListReleases", "TagCommit", createCall, "ListReleases", "ListAssets", "TagCommit"}},
		{"digest mismatch",
			func(f *fakeClient) {
				f.assets = func(m fstest.MapFS) []Asset {
					a := goodAssets(m)
					a[0].Digest = "sha256:" + strings.Repeat("0", 64)
					return a
				}
			},
			"uploaded assets differ from the local files",
			[]string{"ListReleases", "TagCommit", createCall, "ListReleases", "ListAssets"}},
		{"asset not uploaded",
			func(f *fakeClient) {
				f.assets = func(m fstest.MapFS) []Asset { a := goodAssets(m); a[0].State = "starter"; return a }
			},
			"uploaded assets differ from the local files",
			[]string{"ListReleases", "TagCommit", createCall, "ListReleases", "ListAssets"}},
		{"missing remote asset",
			func(f *fakeClient) {
				f.assets = func(m fstest.MapFS) []Asset { return goodAssets(m)[1:] }
			},
			"-bz-darwin-amd64.tar.gz\tuploaded\tsha256:",
			[]string{"ListReleases", "TagCommit", createCall, "ListReleases", "ListAssets"}},
		{"duplicate remote asset",
			func(f *fakeClient) {
				f.assets = func(m fstest.MapFS) []Asset { a := goodAssets(m); return append(a, a[0]) }
			},
			"expected 11 assets, got 12",
			[]string{"ListReleases", "TagCommit", createCall, "ListReleases", "ListAssets"}},
		{"extra remote asset",
			func(f *fakeClient) {
				f.assets = func(m fstest.MapFS) []Asset {
					return append(goodAssets(m), Asset{Name: "extra.bin", State: "uploaded", Digest: "sha256:1"})
				}
			},
			"+extra.bin\tuploaded\tsha256:1",
			[]string{"ListReleases", "TagCommit", createCall, "ListReleases", "ListAssets"}},
		{"extra local file",
			func(f *fakeClient) { f.fsys["notes.txt"] = &fstest.MapFile{Data: []byte("x")} },
			"release directory does not hold the 11 expected assets\n+notes.txt",
			[]string{"ListReleases", "TagCommit"}},
		{"missing local file",
			func(f *fakeClient) { delete(f.fsys, checksumsFile) },
			"release directory does not hold the 11 expected assets\n-checksums.txt",
			[]string{"ListReleases", "TagCommit"}},
		{"draft is not the one created",
			func(f *fakeClient) { f.draft.HTMLURL = "https://elsewhere" },
			"expected exactly one newly created prerelease draft",
			[]string{"ListReleases", "TagCommit", createCall, "ListReleases"}},
		{"draft is not a prerelease",
			func(f *fakeClient) { f.draft.Prerelease = false },
			"expected exactly one newly created prerelease draft",
			[]string{"ListReleases", "TagCommit", createCall, "ListReleases"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake()
			tc.setup(f)
			out, err := publishFake(f, false)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("error: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
			if !slices.Equal(f.calls, tc.wantCalls) {
				t.Errorf("calls =\n%q\nwant\n%q", f.calls, tc.wantCalls)
			}
			if tc.wantErr == "" && !strings.Contains(out, "Uploaded draft "+draftURL+"\n") {
				t.Errorf("output %q lacks the draft URL", out)
			}
		})
	}
}

func TestPublishDryRunMakesNoCalls(t *testing.T) {
	f := newFake()
	out, err := publishFake(f, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 0 {
		t.Errorf("dry run made calls: %q", f.calls)
	}
	for _, want := range []string{"1. list releases", "verify the tag points to abc123", "--draft --prerelease --verify-tag --latest=false", "7. publish"} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
}

func TestPublishDryRunChecksLocalFiles(t *testing.T) {
	f := newFake()
	delete(f.fsys, checksumsFile)
	if _, err := publishFake(f, true); err == nil {
		t.Fatal("want error for missing checksums.txt")
	}
}
