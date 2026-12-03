package releasegate

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runMain(t *testing.T, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Main(context.Background(), args, func(k string) string { return env[k] }, &out, &errb)
	return code, out.String(), errb.String()
}

func TestMainTag(t *testing.T) {
	if code, _, _ := runMain(t, nil, "tag", "v0.1.0-rc.2"); code != 0 {
		t.Errorf("valid tag: exit %d", code)
	}
	code, _, stderr := runMain(t, nil, "tag", "v0.1.0")
	if code != 1 || stderr != "error: expected a v0.1.0 release candidate tag such as v0.1.0-rc.1, got v0.1.0\n" {
		t.Errorf("invalid tag: exit %d, stderr %q", code, stderr)
	}
}

func TestMainUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}} {
		if code, _, stderr := runMain(t, nil, args...); code != 2 || !strings.Contains(stderr, "usage: releasegate") {
			t.Errorf("args %q: exit %d, stderr %q", args, code, stderr)
		}
	}
	for _, args := range [][]string{{"tag"}, {"checksums"}, {"publish", "--dir", "d"}} {
		if code, _, _ := runMain(t, nil, args...); code != 1 {
			t.Errorf("args %q: exit %d, want 1", args, code)
		}
	}
	code, _, stderr := runMain(t, nil, "publish", "--dir", "d", "--tag", "v0.1.0-rc.1", "--commit", "c")
	if code != 1 || !strings.Contains(stderr, "GITHUB_REPOSITORY is not set") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestMainChecksumsWritesFile(t *testing.T) {
	dir := t.TempDir()
	for name, f := range releaseFS() {
		if err := os.WriteFile(filepath.Join(dir, name), f.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code, stdout, stderr := runMain(t, nil, "checksums", "--dir", dir)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want, _ := os.ReadFile("testdata/checksums.golden.txt")
	got, _ := os.ReadFile(filepath.Join(dir, "checksums.txt"))
	if string(got) != string(want) || stdout != string(want) {
		t.Errorf("checksums.txt = %q, stdout = %q", got, stdout)
	}
}

func TestMainPublishDryRun(t *testing.T) {
	dir := t.TempDir()
	for name, f := range withChecksums(releaseFS()) {
		if err := os.WriteFile(filepath.Join(dir, name), f.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code, stdout, stderr := runMain(t, map[string]string{"GITHUB_REPOSITORY": "o/r"},
		"publish", "--dir", dir, "--tag", "v0.1.0-rc.1", "--commit", "abc", "--dry-run")
	if code != 0 || !strings.Contains(stdout, "dry run") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

type panicClient struct{ Client }

func TestPublishRejectsBadTagBeforeAnyCall(t *testing.T) {
	env := map[string]string{"GITHUB_REPOSITORY": "o/r"}
	for _, tag := range []string{"--x", "v0.1.0-rc.1/x", "v0.1.0"} {
		var out, errb bytes.Buffer
		code := run(context.Background(), panicClient{}, []string{"publish", "--dir", "d", "--tag", tag, "--commit", "c"},
			func(k string) string { return env[k] }, &out, &errb)
		if code != 1 || !strings.Contains(errb.String(), "expected a v0.1.0 release candidate tag") {
			t.Errorf("tag %q: exit %d, stderr %q", tag, code, errb.String())
		}
	}
}

func TestMainRejectsExtraArgsAndHelp(t *testing.T) {
	for _, args := range [][]string{{"checksums", "--dir", "d", "extra"}, {"publish", "--dir", "d", "--tag", "t", "--commit", "c", "extra"}} {
		code, _, stderr := runMain(t, map[string]string{"GITHUB_REPOSITORY": "o/r"}, args...)
		if code != 1 || !strings.Contains(stderr, `unexpected argument "extra"`) {
			t.Errorf("args %q: exit %d, stderr %q", args, code, stderr)
		}
	}
	for _, args := range [][]string{{"-h"}, {"--help"}, {"publish", "-h"}, {"checksums", "--help"}} {
		code, stdout, _ := runMain(t, nil, args...)
		if code != 0 || !strings.Contains(stdout, "usage: releasegate") {
			t.Errorf("args %q: exit %d, stdout %q", args, code, stdout)
		}
	}
}
