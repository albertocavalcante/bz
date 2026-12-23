package modsync

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/bz/internal/config"
	"github.com/albertocavalcante/bz/internal/publisher"
	"github.com/albertocavalcante/bz/internal/registry"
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
	origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"1.0"}}})
	writeOriginFiles(t, origin, "rules_go", "1.0", map[string]string{
		"source.json":         fmt.Sprintf(`{"url":"https://example.com/a.tar.gz","patches":{"fix.patch":%q},"overlay":{"BUILD.bazel":%q}}`, sri(patch), sri(overlay)),
		"patches/fix.patch":   patch,
		"overlay/BUILD.bazel": overlay,
	})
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

// sri returns the SHA-256 subresource integrity of content.
func sri(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

// writeOriginFiles writes version files, such as source.json and its
// attachments, into a test registry.
func writeOriginFiles(t *testing.T, origin, module, version string, files map[string]string) {
	t.Helper()
	versionDir := filepath.Join(origin, "modules", module, version)
	for name, content := range files {
		file := filepath.Join(versionDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// gitBlob returns a committed file's exact bytes.
func gitBlob(t *testing.T, repo, object string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "cat-file", "blob", object)
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git cat-file blob %s: %v", object, err)
	}
	return string(out)
}

// The checksum-pinned bytes of registry files reach the commit unchanged, and
// the next sync reads them back unchanged, whatever ignore rules, attributes
// or line-ending settings the user or the destination repository has.
func TestService_Run_GitDestinationKeepsExactBytes(t *testing.T) {
	git := isolateGit(t)
	const patch = "--- a/message.txt\r\n+++ b/message.txt\r\n@@ -1 +1 @@\r\n-before\r\n+after\r\n"
	const overlay = "line one\nline two\n"
	source := fmt.Sprintf(`{"url":"https://example.com/a.tar.gz","patches":{"fix.patch":%q},"overlay":{"BUILD.bazel":%q}}`, sri(patch), sri(overlay))
	for _, tc := range []struct {
		name       string
		userConfig string            // global git configuration; %s is a directory for extra files
		repoFiles  map[string]string // files committed in the destination before the sync
	}{
		{
			name:       "user ignore and line-ending configuration",
			userConfig: "[core]\n\texcludesFile = %s/ignore\n\tautocrlf = true\n",
		},
		{
			name: "repository ignore rules and attributes",
			repoFiles: map[string]string{
				".gitignore":     "*.patch\n*.json\n*.bazel\nmodules/\n",
				".gitattributes": "* text=auto eol=crlf\n",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote, work := t.TempDir(), t.TempDir()
			git(t, remote, "init", "--bare", "--initial-branch=main")
			if tc.repoFiles != nil {
				git(t, work, "init", "--initial-branch=main")
				for name, content := range tc.repoFiles {
					if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				git(t, work, "add", "-f", ".")
				git(t, work, "commit", "-m", "base")
				git(t, work, "push", remote, "main")
			}
			if tc.userConfig != "" {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "ignore"), []byte("*.patch\n*.json\n*.bazel\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				config := filepath.Join(dir, "gitconfig")
				if err := os.WriteFile(config, []byte(fmt.Sprintf(tc.userConfig, filepath.ToSlash(dir))), 0o644); err != nil {
					t.Fatal(err)
				}
				t.Setenv("GIT_CONFIG_GLOBAL", config)
			}
			origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"1.0"}}})
			writeOriginFiles(t, origin, "rules_go", "1.0", map[string]string{
				"source.json":         source,
				"patches/fix.patch":   patch,
				"overlay/BUILD.bazel": overlay,
			})
			svc := NewService(&config.Config{Workflows: []*config.Workflow{
				recoveryWorkflow(origin, &config.Registry{Type: "git", URL: remote}),
			}})

			result, err := svc.Run(t.Context(), "sync", Options{})
			if err != nil || len(result.Errors) != 0 || result.ModulesWritten != 1 {
				t.Fatalf("sync = %+v, %v", result, err)
			}
			for name, want := range map[string]string{
				"patches/fix.patch":   patch,
				"overlay/BUILD.bazel": overlay,
				"source.json":         source,
			} {
				if got := gitBlob(t, remote, "main:modules/rules_go/1.0/"+name); got != want {
					t.Errorf("committed %s = %q, want %q", name, got, want)
				}
			}
			if got := gitBlob(t, remote, "main:modules/rules_go/1.0/patches/fix.patch"); sri(got) != sri(patch) {
				t.Errorf("committed fix.patch integrity = %s, want %s", sri(got), sri(patch))
			}

			head := git(t, remote, "rev-parse", "main")
			result, err = svc.Run(t.Context(), "sync", Options{})
			if err != nil || len(result.Errors) != 0 || result.ModulesWritten != 0 {
				t.Errorf("second sync = %+v, %v; want nothing written", result, err)
			}
			if again := git(t, remote, "rev-parse", "main"); again != head {
				t.Errorf("second sync pushed %s", again)
			}
		})
	}
}

// Attachments written for a version that then fails are reverted with the
// version's other files, so the commit holds none of it.
func TestRemoteRecovery_GitRevertsAttachments(t *testing.T) {
	git := isolateGit(t)
	const patch = "--- a/message.txt\n+++ b/message.txt\n@@ -1 +1 @@\n-before\n+after\n"
	for _, tc := range []struct {
		name    string
		corrupt bool       // the second patch fails verification
		dest    failingGit // the run's failure
		wantErr string
	}{
		{
			name:    "MODULE.bazel write fails",
			dest:    failingGit{fail: "rules_go/2.0/MODULE.bazel"},
			wantErr: "rules_go@2.0: write MODULE.bazel: injected write failure",
		},
		{
			name:    "a later attachment fails",
			corrupt: true,
			wantErr: "rules_go@2.0: patches/b.patch: attachment integrity mismatch",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := t.TempDir()
			git(t, remote, "init", "--bare", "--initial-branch=main")
			origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"1.0", "2.0"}}})
			second := patch
			if tc.corrupt {
				second = "corrupt"
			}
			writeOriginFiles(t, origin, "rules_go", "2.0", map[string]string{
				"source.json":     fmt.Sprintf(`{"url":"https://example.com/a.tar.gz","patches":{"a.patch":%q,"b.patch":%q}}`, sri(patch), sri(patch)),
				"patches/a.patch": patch,
				"patches/b.patch": second,
			})
			pub, err := publisher.NewGitPublisher(t.Context(), remote, "main")
			if err != nil {
				t.Fatal(err)
			}
			dest := tc.dest
			dest.GitPublisher = pub
			r := &runner{
				workflow: recoveryWorkflow(origin, &config.Registry{Type: "git", URL: remote}),
				source:   registry.NewFileRegistry(origin),
				dest:     &dest,
				local:    &dest,
			}
			defer r.close()
			if got := fmt.Sprint(errors.Join(r.run(t.Context()).Errors...)); got != tc.wantErr {
				t.Errorf("errors = %q, want %q", got, tc.wantErr)
			}
			tree := strings.Split(git(t, remote, "ls-tree", "-r", "--name-only", "main"), "\n")
			want := []string{"modules/rules_go/1.0/MODULE.bazel", "modules/rules_go/1.0/source.json", "modules/rules_go/metadata.json"}
			if !slices.Equal(tree, want) {
				t.Errorf("pushed tree:\n got: %q\nwant: %q", tree, want)
			}
		})
	}
}
