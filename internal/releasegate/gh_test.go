package releasegate

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func fakeRun(t *testing.T, out string, gotArgs *[]string, gotDir *string) RunFunc {
	t.Helper()
	return func(_ context.Context, dir string, args ...string) ([]byte, error) {
		*gotArgs, *gotDir = args, dir
		return []byte(out), nil
	}
}

func TestGHCommands(t *testing.T) {
	ctx := context.Background()
	var args []string
	var dir string

	g := GH{Run: fakeRun(t, `[{"id":1,"tag_name":"a","html_url":"u1","draft":true,"prerelease":true}][{"id":2,"tag_name":"b"}]`, &args, &dir)}
	rels, err := g.ListReleases(ctx, "o/r")
	if err != nil || len(rels) != 2 || rels[0].ID != 1 || !rels[0].Draft || rels[1].TagName != "b" {
		t.Fatalf("ListReleases = %+v, %v", rels, err)
	}
	if want := []string{"api", "--paginate", "repos/o/r/releases"}; !slices.Equal(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}

	g = GH{Run: fakeRun(t, "abc\n", &args, &dir)}
	if sha, _ := g.TagCommit(ctx, "o/r", "v1"); sha != "abc" {
		t.Errorf("TagCommit = %q", sha)
	}
	if want := []string{"api", "repos/o/r/commits/refs/tags/v1", "--jq", ".sha"}; !slices.Equal(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}

	g = GH{Run: fakeRun(t, "https://x\n", &args, &dir)}
	if url, _ := g.CreateDraft(ctx, "o/r", "v1", "rel", []string{"f1", "f2"}); url != "https://x" || dir != "rel" {
		t.Errorf("CreateDraft = %q in %q", url, dir)
	}
	if want := "release create v1 f1 f2 --repo o/r --draft --prerelease --verify-tag --latest=false --generate-notes"; strings.Join(args, " ") != want {
		t.Errorf("args = %q, want %q", strings.Join(args, " "), want)
	}

	g = GH{Run: fakeRun(t, `[{"name":"n","state":"uploaded","digest":"sha256:1"}]`, &args, &dir)}
	assets, err := g.ListAssets(ctx, "o/r", 7)
	if err != nil || len(assets) != 1 || assets[0].Digest != "sha256:1" {
		t.Fatalf("ListAssets = %+v, %v", assets, err)
	}
	if want := "api --paginate repos/o/r/releases/7/assets"; strings.Join(args, " ") != want {
		t.Errorf("args = %q", args)
	}

	g = GH{Run: fakeRun(t, "https://y\n", &args, &dir)}
	if _, err := g.Publish(ctx, "o/r", 7); err != nil {
		t.Fatal(err)
	}
	if want := "api --method PATCH repos/o/r/releases/7 -F draft=false -F prerelease=true -f make_latest=false --jq .html_url"; strings.Join(args, " ") != want {
		t.Errorf("args = %q", strings.Join(args, " "))
	}
}
