package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/bz/internal/testutil"
)

// A git destination receives the registry layout a file destination gets, so
// a clone of the pushed branch is a registry that bz can read.
func TestModSync_GitDestinationIsARegistry(t *testing.T) {
	syncEnv(t)
	git := testutil.IsolateGit(t)
	dir := t.TempDir()
	bare := filepath.Join(dir, "registry.git")
	git(t, dir, "init", "--bare", "-b", "main", bare)
	cfg := filepath.Join(dir, "bz.star")
	if err := os.WriteFile(cfg, []byte(`
sync.workflow(
    name = "mirror",
    origin = registry.file(`+quote(fixtureOrigin(t))+`),
    destination = registry.git(url = `+quote(bare)+`, branch = "main"),
    modules = ["rules_go"],
    versions = sync.all(),
)
`), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runCLI(t, "mod", "sync", "-f", cfg, "mirror")
	if code != 0 {
		t.Fatalf("sync: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	tree := strings.Split(git(t, bare, "ls-tree", "-r", "--name-only", "main"), "\n")
	want := []string{
		"modules/rules_go/0.49.0/MODULE.bazel",
		"modules/rules_go/0.49.0/source.json",
		"modules/rules_go/0.50.1/MODULE.bazel",
		"modules/rules_go/0.50.1/source.json",
		"modules/rules_go/metadata.json",
	}
	if !slices.Equal(tree, want) {
		t.Fatalf("pushed tree:\n got: %q\nwant: %q", tree, want)
	}
	var metadata struct {
		Versions []string `json:"versions"`
	}
	if err := json.Unmarshal([]byte(git(t, bare, "show", "main:modules/rules_go/metadata.json")), &metadata); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(metadata.Versions, []string{"0.49.0", "0.50.1"}) {
		t.Errorf("metadata.json versions = %q, want [0.49.0 0.50.1]", metadata.Versions)
	}

	clone := filepath.Join(dir, "clone")
	git(t, dir, "clone", bare, clone)
	for _, module := range []string{"rules_go", "rules_go@0.50.1"} {
		stdout, stderr, code := runCLI(t, "mod", "info", module, "--registry", clone, "--format=json")
		if code != 0 || !strings.Contains(stdout, `"0.50.1"`) {
			t.Errorf("info %s: code=%d stdout=%s stderr=%s", module, code, stdout, stderr)
		}
	}

	// A second sync finds every version in place and pushes nothing.
	head := git(t, bare, "rev-parse", "main")
	stdout, stderr, code = runCLI(t, "mod", "sync", "-f", cfg, "mirror")
	if code != 0 {
		t.Fatalf("second sync: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if again := git(t, bare, "rev-parse", "main"); again != head {
		t.Errorf("second sync pushed %s, want no new commit", again)
	}
}
