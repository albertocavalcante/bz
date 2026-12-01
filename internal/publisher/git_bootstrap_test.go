package publisher

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGitPublisher_BootstrapsAnEmptyRepository(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare", "--initial-branch=main")

	pub, err := NewGitPublisher(t.Context(), remote, "main")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}
	defer pub.Close()
	content := []byte(`module(name = "rules_go", version = "0.50.0")`)
	if err := pub.Put(t.Context(), "rules_go/0.50.0/MODULE.bazel", content); err != nil {
		t.Fatal(err)
	}
	if err := pub.Finalize(t.Context(), "first"); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}

	verify := t.TempDir()
	runGit(t, verify, "clone", "--branch", "main", remote, ".")
	got, err := os.ReadFile(filepath.Join(verify, "rules_go/0.50.0/MODULE.bazel"))
	if err != nil || string(got) != string(content) {
		t.Fatalf("pushed file = %q, %v; want %q", got, err, content)
	}
}

func TestGitPublisher_MissingBranchOfANonEmptyRepositoryFails(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remote := setupTestGitRepo(t)

	_, err := NewGitPublisher(t.Context(), remote, "release")

	if err == nil || !strings.Contains(err.Error(), "Remote branch release not found") {
		t.Fatalf("NewGitPublisher() error = %v, want the missing branch named", err)
	}
}

func TestGitPublisher_CanceledContextStopsTheClone(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remote := setupTestGitRepo(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := NewGitPublisher(ctx, remote, "main"); err == nil {
		t.Fatal("NewGitPublisher() with a canceled context succeeded")
	}
}

func TestGitEnv_NeverPromptsForCredentials(t *testing.T) {
	t.Parallel()
	if !slices.Contains(gitEnv(), "GIT_TERMINAL_PROMPT=0") {
		t.Fatal("gitEnv() does not set GIT_TERMINAL_PROMPT=0")
	}
}
