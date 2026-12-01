//go:build unix

package module

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestInitInDir_ForceReplacesSymlinkInsteadOfWritingThrough(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "MODULE.bazel")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}

	if _, _, err := InitInDir(dir, "my_module", "1.0.0", true); err != nil {
		t.Fatal(err)
	}

	if got, _ := os.ReadFile(victim); string(got) != "precious" {
		t.Fatalf("symlink target was overwritten: %q", got)
	}
	info, err := os.Lstat(link)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("MODULE.bazel should now be a regular file, got %v (err %v)", info, err)
	}
}

func TestInitInDir_NonForceDoesNotFollowDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "missing")
	if err := os.Symlink(target, filepath.Join(dir, "MODULE.bazel")); err != nil {
		t.Fatal(err)
	}

	if _, _, err := InitInDir(dir, "my_module", "1.0.0", false); !errors.Is(err, ErrModuleFileExists) {
		t.Fatalf("InitInDir() error = %v, want ErrModuleFileExists", err)
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("dangling symlink target was created")
	}
}

func TestInitInDir_ForceRefusesNonRegularFile(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "MODULE.bazel"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _, err := InitInDir(dir, "my_module", "1.0.0", true)
	if !errors.Is(err, ErrModuleFileNotRegular) {
		t.Fatalf("InitInDir() error = %v, want ErrModuleFileNotRegular", err)
	}
}
