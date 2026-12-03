package releasegate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// RunFunc runs a command in dir and returns its stdout.
type RunFunc func(ctx context.Context, dir string, args ...string) ([]byte, error)

// GH implements Client by shelling out to the gh CLI, which reads GH_TOKEN.
type GH struct {
	Run RunFunc
}

// NewGH returns a Client backed by the gh executable on PATH.
func NewGH() GH { return GH{Run: runGH} }

func runGH(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// decodePages decodes the concatenated JSON arrays `gh api --paginate` prints.
func decodePages[T any](out []byte) ([]T, error) {
	dec := json.NewDecoder(bytes.NewReader(out))
	var all []T
	for {
		var page []T
		if err := dec.Decode(&page); errors.Is(err, io.EOF) {
			return all, nil
		} else if err != nil {
			return nil, err
		}
		all = append(all, page...)
	}
}

func (g GH) ListReleases(ctx context.Context, repo string) ([]Release, error) {
	out, err := g.Run(ctx, "", "api", "--paginate", "repos/"+repo+"/releases")
	if err != nil {
		return nil, err
	}
	return decodePages[Release](out)
}

func (g GH) TagCommit(ctx context.Context, repo, tag string) (string, error) {
	out, err := g.Run(ctx, "", "api", "repos/"+repo+"/commits/refs/tags/"+tag, "--jq", ".sha")
	return strings.TrimSpace(string(out)), err
}

func (g GH) CreateDraft(ctx context.Context, repo, tag, dir string, files []string) (string, error) {
	args := append([]string{"release", "create", tag}, files...)
	args = append(args, "--repo", repo, "--draft", "--prerelease", "--verify-tag", "--latest=false", "--generate-notes")
	out, err := g.Run(ctx, dir, args...)
	return strings.TrimSpace(string(out)), err
}

func (g GH) ListAssets(ctx context.Context, repo string, releaseID int64) ([]Asset, error) {
	out, err := g.Run(ctx, "", "api", "--paginate", "repos/"+repo+"/releases/"+strconv.FormatInt(releaseID, 10)+"/assets")
	if err != nil {
		return nil, err
	}
	return decodePages[Asset](out)
}

func (g GH) Publish(ctx context.Context, repo string, releaseID int64) (string, error) {
	out, err := g.Run(ctx, "", "api", "--method", "PATCH", "repos/"+repo+"/releases/"+strconv.FormatInt(releaseID, 10),
		"-F", "draft=false", "-F", "prerelease=true", "-f", "make_latest=false", "--jq", ".html_url")
	return strings.TrimSpace(string(out)), err
}
