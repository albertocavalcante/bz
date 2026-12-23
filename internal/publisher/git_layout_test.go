package publisher

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The clone holds the same registry layout as a file destination: module
// paths go under modules/, and files outside it, such as those earlier
// releases wrote at the root, are neither read nor changed.
func TestGitPublisher_RegistryLayout(t *testing.T) {
	t.Parallel()
	remoteDir := setupTestGitRepo(t)
	work := t.TempDir()
	runGit(t, work, "clone", remoteDir, ".")
	if err := os.MkdirAll(filepath.Join(work, "m", "1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "m", "1.0", "MODULE.bazel"), []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "legacy layout")
	runGit(t, work, "push", "origin", "main")

	ctx := t.Context()
	pub, err := NewGitPublisher(ctx, remoteDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()

	if _, err := pub.Read("m/1.0/MODULE.bazel"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Read(legacy root path) error = %v, want ErrNotExist", err)
	}
	if ok, err := pub.Exists(ctx, "m/1.0/MODULE.bazel"); err != nil || ok {
		t.Fatalf("Exists(legacy root path) = %t, %v; want false", ok, err)
	}
	if err := pub.Put(ctx, "m/1.0/MODULE.bazel", []byte("module")); err != nil {
		t.Fatal(err)
	}
	if err := pub.Replace("m/metadata.json", []byte(`{"versions":["1.0"]}`)); err != nil {
		t.Fatal(err)
	}
	if got, err := pub.Read("m/1.0/MODULE.bazel"); err != nil || string(got) != "module" {
		t.Fatalf("Read() = %q, %v; want module", got, err)
	}
	if ok, err := pub.Exists(ctx, "m/metadata.json"); err != nil || !ok {
		t.Fatalf("Exists(metadata.json) = %t, %v; want true", ok, err)
	}
	if err := pub.Finalize(ctx, "sync"); err != nil {
		t.Fatal(err)
	}

	verify := t.TempDir()
	runGit(t, verify, "clone", remoteDir, ".")
	got := gitOutput(t, verify, "show", "--name-only", "--format=", "HEAD")
	if want := "modules/m/1.0/MODULE.bazel\nmodules/m/metadata.json"; got != want {
		t.Errorf("committed files = %q, want %q", got, want)
	}
	if got := gitOutput(t, verify, "show", "HEAD:m/1.0/MODULE.bazel"); got != "legacy" {
		t.Errorf("legacy root file = %q, want it unchanged", got)
	}
}

// Revert undoes Replace as well as Put, and a module directory that a
// reverted write created leaves nothing to commit.
func TestGitPublisher_RevertReplaceAndPartialWrites(t *testing.T) {
	t.Parallel()
	remoteDir := setupTestGitRepo(t)
	ctx := t.Context()

	seed, err := NewGitPublisher(ctx, remoteDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	if err := seed.Put(ctx, "m/metadata.json", []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := seed.Finalize(ctx, "seed"); err != nil {
		t.Fatal(err)
	}
	head := gitOutput(t, remoteDir, "rev-parse", "main")

	pub, err := NewGitPublisher(ctx, remoteDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	if err := pub.Replace("m/metadata.json", []byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := pub.Put(ctx, "m/2.0/source.json", []byte("partial")); err != nil {
		t.Fatal(err)
	}
	if err := pub.Revert("m/metadata.json", "m/2.0/source.json", "m/3.0/never-written"); err != nil {
		t.Fatalf("Revert() error = %v", err)
	}
	if got, err := pub.Read("m/metadata.json"); err != nil || string(got) != "old" {
		t.Errorf("metadata.json after Revert = %q, %v; want old", got, err)
	}
	if _, err := pub.Read("m/2.0/source.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("source.json after Revert: error = %v, want ErrNotExist", err)
	}
	if err := pub.Finalize(ctx, "nothing"); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if got := gitOutput(t, remoteDir, "rev-parse", "main"); got != head {
		t.Errorf("Finalize pushed %s after a full revert, want no commit", got)
	}
}

// A push that the remote rejects, here because another writer pushed first,
// fails Finalize and leaves the other writer's commit in place.
func TestGitPublisher_PushFailure(t *testing.T) {
	t.Parallel()
	remoteDir := setupTestGitRepo(t)
	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()

	other := t.TempDir()
	runGit(t, other, "clone", remoteDir, ".")
	if err := os.WriteFile(filepath.Join(other, "theirs.txt"), []byte("theirs"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, other, "add", ".")
	runGit(t, other, "commit", "-m", "theirs")
	runGit(t, other, "push", "origin", "main")
	theirs := gitOutput(t, remoteDir, "rev-parse", "main")

	if err := pub.Put(t.Context(), "m/1.0/MODULE.bazel", []byte("module")); err != nil {
		t.Fatal(err)
	}
	err = pub.Finalize(t.Context(), "sync")
	if err == nil || !strings.HasPrefix(err.Error(), "git push:") {
		t.Fatalf("Finalize() error = %v, want a git push failure", err)
	}
	if got := gitOutput(t, remoteDir, "rev-parse", "main"); got != theirs {
		t.Errorf("remote main = %s after a rejected push, want %s", got, theirs)
	}
}

// A modules directory that is a symbolic link out of the clone is refused,
// so no write lands outside it.
func TestGitPublisher_ModulesSymlinkOutsideClone(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("git checks out symbolic links as files on Windows by default")
	}
	remoteDir := setupTestGitRepo(t)
	outside := t.TempDir()
	work := t.TempDir()
	runGit(t, work, "clone", remoteDir, ".")
	if err := os.Symlink(outside, filepath.Join(work, "modules")); err != nil {
		t.Fatal(err)
	}
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "link")
	runGit(t, work, "push", "origin", "main")

	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	if err := pub.Put(t.Context(), "m/1.0/MODULE.bazel", []byte("x")); err == nil {
		t.Error("Put() through a modules symlink out of the clone succeeded")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("outside directory = %v, %v; want empty", entries, err)
	}
}

// Every method fails once the publisher is closed.
func TestGitPublisher_Closed(t *testing.T) {
	t.Parallel()
	pub, err := NewGitPublisher(t.Context(), setupTestGitRepo(t), "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := pub.Close(); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"Put":     pub.Put(t.Context(), "m/1.0/MODULE.bazel", nil),
		"Replace": pub.Replace("m/metadata.json", nil),
		"Revert":  pub.Revert("m/1.0/MODULE.bazel"),
	} {
		if err == nil {
			t.Errorf("%s after Close succeeded", name)
		}
	}
	if _, err := pub.Read("m/1.0/MODULE.bazel"); err == nil {
		t.Error("Read after Close succeeded")
	}
	if _, err := pub.Exists(t.Context(), "m/1.0/MODULE.bazel"); err == nil {
		t.Error("Exists after Close succeeded")
	}
}

// A .gitattributes file would change how every clone of the destination
// checks out the files below it, so a git destination refuses one anywhere in
// a registry path, in any letter case and with the trailing dots or spaces
// Windows ignores.
func TestGitPublisher_RefusesGitAttributes(t *testing.T) {
	t.Parallel()
	pub, err := NewGitPublisher(t.Context(), setupTestGitRepo(t), "main")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	for _, name := range []string{
		"m/1.0/overlay/.gitattributes",
		"m/1.0/overlay/sub/.GitAttributes",
		"m/1.0/overlay/.gitattributes.",
		"m/1.0/overlay/.gitattributes /x",
		"m/.gitattributes",
	} {
		const want = "git destinations do not accept .gitattributes files"
		if err := pub.Put(t.Context(), name, []byte("* text eol=crlf\n")); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), name) {
			t.Errorf("Put(%q) error = %v, want it to name the path and say %q", name, err, want)
		}
		if err := pub.Replace(name, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Replace(%q) error = %v, want %q", name, err, want)
		}
	}
	if len(pub.dirty) != 0 {
		t.Errorf("refused writes marked %v for staging", pub.dirty)
	}
}

// Finalize commits without running pre-commit hooks, which could restage or
// reject the checksum-pinned files.
func TestGitPublisher_CommitSkipsPreCommitHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell hooks are not portable to Windows")
	}
	remoteDir := setupTestGitRepo(t)
	hooks := t.TempDir()
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte("#!/bin/sh\necho hook ran >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// TestMain points core.hooksPath (GIT_CONFIG_KEY_2) at an empty directory.
	t.Setenv("GIT_CONFIG_VALUE_2", hooks)

	pub, err := NewGitPublisher(t.Context(), remoteDir, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer pub.Close()
	if err := pub.Put(t.Context(), "m/1.0/MODULE.bazel", []byte("module")); err != nil {
		t.Fatal(err)
	}
	if err := pub.Finalize(t.Context(), "sync"); err != nil {
		t.Fatalf("Finalize() error = %v, want the pre-commit hook skipped", err)
	}
	if got := gitOutput(t, remoteDir, "show", "main:modules/m/1.0/MODULE.bazel"); got != "module" {
		t.Errorf("committed MODULE.bazel = %q, want module", got)
	}
}
