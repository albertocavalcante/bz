package publisher

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	got, err := os.ReadFile(filepath.Join(verify, "modules/rules_go/0.50.0/MODULE.bazel"))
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
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	env := gitEnv()
	if got := env[len(env)-1]; got != "GIT_TERMINAL_PROMPT=0" {
		t.Fatalf("last gitEnv() entry = %q, want GIT_TERMINAL_PROMPT=0 so an inherited value cannot win", got)
	}
}

// A remote that accepts the connection and never answers must fail at the
// deadline even though git's helper keeps its pipes open.
func TestGitPublisher_SilentRemoteTimesOut(t *testing.T) {
	skipIfNoGit(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	old := gitTimeout
	gitTimeout = time.Second
	t.Cleanup(func() { gitTimeout = old })

	done := make(chan error, 1)
	go func() {
		_, err := NewGitPublisher(t.Context(), "http://"+ln.Addr().String()+"/registry.git", "main")
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil || err.Error() != "git clone: timed out after 1s" {
			t.Fatalf("NewGitPublisher() error = %v, want %q", err, "git clone: timed out after 1s")
		}
	case <-time.After(gitTimeout + gitWaitDelay + 5*time.Second):
		t.Fatal("NewGitPublisher() still blocked long after the deadline: the killed git's helper holds its pipes")
	}
}

// Bootstrapping an empty repository must not overwrite what another run pushed
// first: the push is a plain push, never forced.
func TestGitPublisher_BootstrapDoesNotForcePush(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare", "--initial-branch=main")
	pub, err := NewGitPublisher(t.Context(), remote, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()

	other := t.TempDir()
	runGit(t, other, "init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(other, "theirs.txt"), []byte("theirs"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, other, "add", ".")
	runGit(t, other, "commit", "-m", "theirs")
	runGit(t, other, "push", remote, "main")

	if err := pub.Put(t.Context(), "rules_go/0.50.0/MODULE.bazel", []byte("mine")); err != nil {
		t.Fatal(err)
	}
	if err := pub.Finalize(t.Context(), "mine"); err == nil {
		t.Fatal("Finalize() overwrote a commit pushed first; the push must be rejected")
	}

	verify := t.TempDir()
	runGit(t, verify, "clone", "--branch", "main", remote, ".")
	if _, err := os.Stat(filepath.Join(verify, "theirs.txt")); err != nil {
		t.Fatalf("the other run's commit is gone: %v", err)
	}
}
