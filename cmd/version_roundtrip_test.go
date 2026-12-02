package cmd

import (
	"strings"
	"testing"
)

// A version Bazel accepts but a numeric-first parser rejects, such as
// "snapshot", must load again after init writes it.
func TestInitThenListRoundTripsATextFirstVersion(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir+"/.config")

	if _, stderr, code := runCLI(t, "init", "--name=demo", "--version=snapshot"); code != 0 {
		t.Fatalf("init exit %d: %s", code, stderr)
	}
	stdout, stderr, code := runCLI(t, "mod", "list")
	if code != 0 || stderr != "" {
		t.Fatalf("mod list exit %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "demo (snapshot)") {
		t.Errorf("mod list output %q does not show demo (snapshot)", stdout)
	}

	if _, stderr, code := runCLI(t, "mod", "add", "--no-verify", "foo@snapshot"); code != 0 {
		t.Fatalf("mod add exit %d: %s", code, stderr)
	}
	stdout, _, code = runCLI(t, "mod", "list")
	if code != 0 || !strings.Contains(stdout, "foo") || !strings.Contains(stdout, "snapshot") {
		t.Errorf("mod list after add (exit %d) = %q, want foo at snapshot", code, stdout)
	}
}
