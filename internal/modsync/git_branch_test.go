package modsync

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/bz/internal/config"
	"github.com/albertocavalcante/bz/internal/testutil"
)

// isolateGit isolates git fixture commands and publisher subprocesses (see
// testutil.IsolateGit). Callers cannot run in parallel.
var isolateGit = testutil.IsolateGit

func TestService_Run_GitDestinationBranch(t *testing.T) {
	git := isolateGit(t)
	for _, tc := range []struct{ name, branch, target string }{{"default", "", "main"}, {"named", "release", "release"}} {
		t.Run(tc.name, func(t *testing.T) {
			remote, work := t.TempDir(), t.TempDir()
			git(t, remote, "init", "--bare")
			git(t, work, "init")
			for _, branch := range []string{"decoy", "main", "release"} {
				git(t, work, "checkout", "--orphan", branch)
				git(t, work, "commit", "--allow-empty", "-m", branch)
				git(t, work, "push", remote, branch)
			}
			git(t, remote, "symbolic-ref", "HEAD", "refs/heads/decoy")
			refs := func() string { return git(t, remote, "show-ref", "--heads") }
			before := refs()
			origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"0.50.0"}}})
			workflow := &config.Workflow{Versions: &config.VersionSelector{Type: "latest", Count: 1}, Name: "sync", Origin: &config.Registry{Type: "file", URL: origin}, Destination: &config.Registry{Type: "git", URL: remote, Branch: tc.branch}, Modules: []string{"rules_go"}}
			svc := NewService(&config.Config{Workflows: []*config.Workflow{workflow}})
			result, err := svc.Run(t.Context(), "sync", Options{DryRun: true})
			if err != nil || len(result.Errors) != 0 || result.VersionsPlanned != 1 {
				t.Fatalf("preview = %+v, %v", result, err)
			}
			if got := refs(); got != before {
				t.Fatalf("preview changed refs: before %s after %s", before, got)
			}
			result, err = svc.Run(t.Context(), "sync", Options{})
			if err != nil || len(result.Errors) != 0 || result.ModulesWritten != 1 {
				t.Fatalf("sync = %+v, %v", result, err)
			}
			for _, branch := range []string{"decoy", "main", "release"} {
				old := git(t, remote, "rev-parse", branch+"^{}")
				var prior string
				for _, line := range strings.Split(before, "\n") {
					fields := strings.Fields(line)
					if len(fields) == 2 && fields[1] == "refs/heads/"+branch {
						prior = fields[0]
					}
				}
				if (old != prior) != (branch == tc.target) {
					t.Errorf("branch %s changed = %t, want %t", branch, old != prior, branch == tc.target)
				}
			}
			for _, file := range []string{"modules/rules_go/metadata.json", "modules/rules_go/0.50.0/MODULE.bazel", "modules/rules_go/0.50.0/source.json"} {
				git(t, remote, "show", tc.target+":"+file)
			}
		})
	}
}

// A git destination receives the patches and overlay files that source.json
// references, and a sync that only changes metadata.json, such as a newly
// yanked version, still pushes it.
func TestService_Run_GitDestinationAttachmentsAndMetadata(t *testing.T) {
	git := isolateGit(t)
	const patch = "--- a/message.txt\n+++ b/message.txt\n@@ -1 +1 @@\n-before\n+after\n"
	const overlay = "from the registry\n"
	integrity := func(content string) string {
		sum := sha256.Sum256([]byte(content))
		return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	}
	origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"1.0"}}})
	versionDir := filepath.Join(origin, "modules", "rules_go", "1.0")
	for name, content := range map[string]string{
		"source.json":         fmt.Sprintf(`{"url":"https://example.com/a.tar.gz","patches":{"fix.patch":%q},"overlay":{"BUILD.bazel":%q}}`, integrity(patch), integrity(overlay)),
		"patches/fix.patch":   patch,
		"overlay/BUILD.bazel": overlay,
	} {
		file := filepath.Join(versionDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	remote := t.TempDir()
	git(t, remote, "init", "--bare", "--initial-branch=main")
	svc := NewService(&config.Config{Workflows: []*config.Workflow{
		recoveryWorkflow(origin, &config.Registry{Type: "git", URL: remote}),
	}})
	sync := func() {
		t.Helper()
		result, err := svc.Run(t.Context(), "sync", Options{})
		if err != nil || len(result.Errors) != 0 {
			t.Fatalf("sync = %+v, %v", result, err)
		}
	}

	sync()
	tree := strings.Split(git(t, remote, "ls-tree", "-r", "--name-only", "main"), "\n")
	want := []string{
		"modules/rules_go/1.0/MODULE.bazel",
		"modules/rules_go/1.0/overlay/BUILD.bazel",
		"modules/rules_go/1.0/patches/fix.patch",
		"modules/rules_go/1.0/source.json",
		"modules/rules_go/metadata.json",
	}
	if !slices.Equal(tree, want) {
		t.Fatalf("pushed tree:\n got: %q\nwant: %q", tree, want)
	}
	if got := git(t, remote, "show", "main:modules/rules_go/1.0/patches/fix.patch"); got+"\n" != patch {
		t.Errorf("fix.patch = %q, want %q", got, patch)
	}

	if err := os.WriteFile(filepath.Join(origin, "modules", "rules_go", "metadata.json"),
		[]byte(`{"versions":["1.0"],"yanked_versions":{"1.0":"broken"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	first := git(t, remote, "rev-parse", "main")
	sync()
	if got := git(t, remote, "diff", "--name-only", first, "main"); got != "modules/rules_go/metadata.json" {
		t.Errorf("yank sync changed %q, want only metadata.json", got)
	}
	if got := git(t, remote, "log", "-1", "--format=%s", "main"); got != "Update module metadata from sync" {
		t.Errorf("yank commit message = %q", got)
	}
	if got := git(t, remote, "show", "main:modules/rules_go/metadata.json"); !strings.Contains(got, `"1.0": "broken"`) {
		t.Errorf("metadata.json = %s, want 1.0 yanked", got)
	}

	second := git(t, remote, "rev-parse", "main")
	sync()
	if head := git(t, remote, "rev-parse", "main"); head != second {
		t.Errorf("unchanged sync pushed %s", head)
	}
}
