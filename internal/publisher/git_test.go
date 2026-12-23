package publisher

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/albertocavalcante/bz/internal/coord"
)

// skipIfNoGit skips the test if git is not available.
func skipIfNoGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available, skipping test")
	}
}

// setupTestGitRepo creates a temporary git repository for testing.
func setupTestGitRepo(t *testing.T) string {
	t.Helper()
	skipIfNoGit(t)

	// Create a bare repository to act as remote
	remoteDir := t.TempDir()
	runGit(t, remoteDir, "init", "--bare")

	// Create a working repository and push initial commit
	workDir := t.TempDir()
	runGit(t, workDir, "init")

	// Create initial file and commit
	readmePath := filepath.Join(workDir, "README.md")
	if err := os.WriteFile(readmePath, []byte("# Test Repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, workDir, "add", ".")
	runGit(t, workDir, "commit", "-m", "Initial commit")
	runGit(t, workDir, "branch", "-M", "main")
	runGit(t, workDir, "remote", "add", "origin", remoteDir)
	runGit(t, workDir, "push", "-u", "origin", "main")
	runGit(t, remoteDir, "symbolic-ref", "HEAD", "refs/heads/main")

	return remoteDir
}

// runGit runs a git command in the specified directory. It uses the same
// scrubbed environment as the publisher, and TestMain isolates identity and
// global/system configuration, so it can only affect repositories under dir.
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, output)
	}
}

func TestGitPublisher_Type(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remoteDir := setupTestGitRepo(t)

	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}
	defer pub.Close()

	if got := pub.Type(); got != TypeGit {
		t.Errorf("Type() = %q, want %q", got, TypeGit)
	}
}

func TestGitPublisher_Put(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remoteDir := setupTestGitRepo(t)

	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}
	defer pub.Close()

	ctx := context.Background()
	content := []byte(`module(name = "rules_go", version = "0.50.0")`)

	// Put a file
	err = pub.Put(ctx, "rules_go/0.50.0/MODULE.bazel", content)
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	// The file lands in the registry layout of the work directory.
	fullPath := filepath.Join(pub.workDir, "modules/rules_go/0.50.0/MODULE.bazel")
	data, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}

	if string(data) != string(content) {
		t.Errorf("file content = %q, want %q", string(data), string(content))
	}
}

func TestGitPublisher_Exists(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remoteDir := setupTestGitRepo(t)

	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}
	defer pub.Close()

	ctx := context.Background()

	// File doesn't exist yet
	exists, err := pub.Exists(ctx, "rules_go/0.50.0/MODULE.bazel")
	if err != nil {
		t.Fatalf("Exists() error = %v", err)
	}
	if exists {
		t.Error("Exists() = true, want false")
	}

	// After a Put the file exists.
	if err := pub.Put(ctx, "rules_go/0.50.0/MODULE.bazel", []byte("module()")); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	exists, err = pub.Exists(ctx, "rules_go/0.50.0/MODULE.bazel")
	if err != nil {
		t.Fatalf("Exists() error = %v", err)
	}
	if !exists {
		t.Error("Exists() = false, want true")
	}

	// Paths outside the registry layout (such as README.md from the initial
	// commit) are not addressable through the publisher.
	if _, err := pub.Exists(ctx, "README.md"); !errors.Is(err, coord.ErrInvalidPath) {
		t.Errorf("Exists(README.md) error = %v, want ErrInvalidPath", err)
	}
}

func TestGitPublisher_Finalize(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remoteDir := setupTestGitRepo(t)

	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}
	defer pub.Close()

	ctx := context.Background()

	// Put a file
	content := []byte(`module(name = "rules_go", version = "0.50.0")`)
	err = pub.Put(ctx, "rules_go/0.50.0/MODULE.bazel", content)
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	// Finalize (commit and push)
	err = pub.Finalize(ctx, "Add rules_go module")
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}

	// Verify the commit was pushed by cloning fresh
	verifyDir := t.TempDir()
	runGit(t, verifyDir, "clone", remoteDir, ".")

	// Check that the file exists in the new clone
	fullPath := filepath.Join(verifyDir, "modules/rules_go/0.50.0/MODULE.bazel")
	data, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v (file not pushed?)", err)
	}

	if string(data) != string(content) {
		t.Errorf("file content = %q, want %q", string(data), string(content))
	}
}

func TestGitPublisher_Finalize_NoChanges(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remoteDir := setupTestGitRepo(t)

	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}
	defer pub.Close()

	ctx := context.Background()

	// Finalize without any changes should be a no-op
	err = pub.Finalize(ctx, "Empty commit")
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
}

func TestGitPublisher_Close(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remoteDir := setupTestGitRepo(t)

	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}

	workDir := pub.workDir

	// Verify work directory exists
	if _, err := os.Stat(workDir); err != nil {
		t.Fatalf("work directory doesn't exist: %v", err)
	}

	// Close should remove the work directory
	err = pub.Close()
	if err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	// Verify work directory was removed
	if _, err := os.Stat(workDir); !os.IsNotExist(err) {
		t.Error("Close() did not remove work directory")
	}
}

func TestGitPublisher_DefaultBranch(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	remoteDir := setupTestGitRepo(t)

	// Empty branch should default to "main"
	pub, err := NewGitPublisher(t.Context(), remoteDir, "")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}
	defer pub.Close()

	if pub.branch != "main" {
		t.Errorf("branch = %q, want %q", pub.branch, "main")
	}
}

func TestGitPublisher_EmptyURL(t *testing.T) {
	t.Parallel()
	_, err := NewGitPublisher(t.Context(), "", "main")
	if err == nil {
		t.Error("NewGitPublisher() expected error for empty URL")
	}
}

func TestGitPublisher_InvalidRepo(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)

	// Try to clone a non-existent repo
	_, err := NewGitPublisher(t.Context(), "/nonexistent/repo", "main")
	if err == nil {
		t.Error("NewGitPublisher() expected error for invalid repo")
	}
}

// Revert restores a file to its content before the session's first write
// and removes a file the session created, so Finalize commits neither.
func TestGitPublisher_Revert(t *testing.T) {
	t.Parallel()
	remoteDir := setupTestGitRepo(t)
	ctx := context.Background()

	seed, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}
	defer seed.Close()
	if err := seed.Put(ctx, "m/1.0/source.json", []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := seed.Finalize(ctx, "seed"); err != nil {
		t.Fatal(err)
	}

	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}
	defer pub.Close()
	for _, put := range []struct{ path, content string }{
		{"m/1.0/source.json", "new"},
		{"m/1.0/source.json", "newer"},
		{"m/1.0/MODULE.bazel", "module"},
		{"m/2.0/MODULE.bazel", "kept"},
	} {
		if err := pub.Put(ctx, put.path, []byte(put.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := pub.Revert("m/1.0/source.json", "m/1.0/MODULE.bazel"); err != nil {
		t.Fatalf("Revert() error = %v", err)
	}
	if err := pub.Finalize(ctx, "sync"); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}

	verifyDir := t.TempDir()
	runGit(t, verifyDir, "clone", remoteDir, ".")
	if got := gitOutput(t, verifyDir, "show", "--name-only", "--format=", "HEAD"); got != "modules/m/2.0/MODULE.bazel" {
		t.Errorf("committed files = %q, want modules/m/2.0/MODULE.bazel", got)
	}
	if got := gitOutput(t, verifyDir, "show", "HEAD:modules/m/1.0/source.json"); got != "old" {
		t.Errorf("source.json = %q, want old", got)
	}
}

// Put replaces a file in the clone rather than writing through a symbolic
// link committed in the repository.
func TestGitPublisher_PutDoesNotFollowSymlinks(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("git checks out symbolic links as files on Windows by default")
	}
	remoteDir := setupTestGitRepo(t)
	work := t.TempDir()
	runGit(t, work, "clone", remoteDir, ".")
	if err := os.MkdirAll(filepath.Join(work, "modules", "m", "1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../README.md", filepath.Join(work, "modules", "m", "1.0", "MODULE.bazel")); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "link")
	runGit(t, work, "push", "origin", "main")

	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatalf("NewGitPublisher() error = %v", err)
	}
	defer pub.Close()
	err = pub.Put(context.Background(), "m/1.0/MODULE.bazel", []byte("module"))
	if want := `cannot replace non-regular file "m/1.0/MODULE.bazel"`; err == nil || err.Error() != want {
		t.Errorf("Put() error = %v, want %s", err, want)
	}
	if got, err := pub.root.ReadFile("README.md"); err != nil || string(got) != "# Test Repo\n" {
		t.Errorf("README.md = %q, %v; want it unchanged", got, err)
	}
}
