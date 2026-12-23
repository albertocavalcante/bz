package modsync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/albertocavalcante/bz/internal/config"
	"github.com/albertocavalcante/bz/internal/publisher"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func recoveryWorkflow(origin string, dest *config.Registry) *config.Workflow {
	return &config.Workflow{
		Name:        "sync",
		Origin:      &config.Registry{Type: "file", URL: origin},
		Destination: dest,
		Modules:     []string{"rules_go"},
		Versions:    &config.VersionSelector{Type: "all"},
	}
}

// A failed upload never leaves MODULE.bazel, the file that makes a version
// present, and the next sync uploads the rest of the version exactly once.
func TestRemoteRecovery_HTTPPut(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		preload   string // a file already on the server
		fail      string // the upload that fails in the first run
		wantErr   string // the first run's error; %s is the server URL
		wantFirst []string
		wantRetry []string
	}{
		{
			name:      "source.json upload fails",
			fail:      "rules_go/2.0/source.json",
			wantErr:   "rules_go@2.0: write source.json: PUT %s/reg/rules_go/2.0/source.json: HTTP 500",
			wantFirst: []string{"rules_go/1.0/source.json", "rules_go/1.0/MODULE.bazel", "rules_go/2.0/source.json failed"},
			wantRetry: []string{"rules_go/2.0/source.json", "rules_go/2.0/MODULE.bazel"},
		},
		{
			name:      "MODULE.bazel upload fails",
			fail:      "rules_go/2.0/MODULE.bazel",
			wantErr:   "rules_go@2.0: write MODULE.bazel: PUT %s/reg/rules_go/2.0/MODULE.bazel: HTTP 500",
			wantFirst: []string{"rules_go/1.0/source.json", "rules_go/1.0/MODULE.bazel", "rules_go/2.0/source.json", "rules_go/2.0/MODULE.bazel failed"},
			wantRetry: []string{"rules_go/2.0/source.json", "rules_go/2.0/MODULE.bazel"},
		},
		{
			name:      "version without source.json is completed",
			preload:   "rules_go/2.0/MODULE.bazel",
			wantFirst: []string{"rules_go/1.0/source.json", "rules_go/1.0/MODULE.bazel", "rules_go/2.0/source.json"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			stored := map[string]bool{tc.preload: true}
			var puts []string
			failing := true
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				file := strings.TrimPrefix(r.URL.Path, "/reg/")
				switch r.Method {
				case http.MethodHead:
					if !stored[file] {
						w.WriteHeader(http.StatusNotFound)
					}
				case http.MethodPut:
					if failing && file == tc.fail {
						puts = append(puts, file+" failed")
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					puts = append(puts, file)
					stored[file] = true
					w.WriteHeader(http.StatusCreated)
				default:
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			}))
			defer server.Close()

			origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"1.0", "2.0"}}})
			svc := NewService(&config.Config{Workflows: []*config.Workflow{
				recoveryWorkflow(origin, &config.Registry{Type: "http_put", URL: server.URL + "/reg"}),
			}})
			run := func(wantErr string, want []string) {
				t.Helper()
				mu.Lock()
				puts = nil
				mu.Unlock()
				result, err := svc.Run(t.Context(), "sync", Options{})
				if err != nil {
					t.Fatal(err)
				}
				if got := fmt.Sprint(errors.Join(result.Errors...)); got != wantErr {
					t.Errorf("errors = %q, want %q", got, wantErr)
				}
				mu.Lock()
				defer mu.Unlock()
				if !slices.Equal(puts, want) {
					t.Errorf("uploads:\n got: %q\nwant: %q", puts, want)
				}
			}

			wantErr := "<nil>"
			if tc.wantErr != "" {
				wantErr = fmt.Sprintf(tc.wantErr, server.URL)
			}
			run(wantErr, tc.wantFirst)
			mu.Lock()
			failing = false
			mu.Unlock()
			run("<nil>", tc.wantRetry)
			run("<nil>", nil)
		})
	}
}

// failingGit fails one write. With partial set, the write first leaves an
// empty file behind, as an interrupted non-atomic write would.
type failingGit struct {
	*publisher.GitPublisher
	fail      string
	partial   bool
	revertErr error
}

func (p *failingGit) Put(ctx context.Context, path string, content []byte) error {
	if path != p.fail {
		return p.GitPublisher.Put(ctx, path, content)
	}
	if p.partial {
		if err := p.GitPublisher.Put(ctx, path, nil); err != nil {
			return err
		}
	}
	return errors.New("injected write failure")
}

func (p *failingGit) Revert(paths ...string) error {
	if p.revertErr != nil {
		return p.revertErr
	}
	return p.GitPublisher.Revert(paths...)
}

// A version whose files cannot all be written is left out of the commit, a
// committed version with a missing or invalid file is repaired, and the next
// sync commits a version exactly once.
func TestRemoteRecovery_Git(t *testing.T) {
	git := isolateGit(t)
	const module20 = `module(name = "rules_go", version = "2.0")`
	const (
		v10Module = "modules/rules_go/1.0/MODULE.bazel"
		v10Source = "modules/rules_go/1.0/source.json"
		v20Module = "modules/rules_go/2.0/MODULE.bazel"
		v20Source = "modules/rules_go/2.0/source.json"
		metadata  = "modules/rules_go/metadata.json"
	)
	for _, tc := range []struct {
		name      string
		preload   map[string]string // files already committed
		dest      failingGit        // the first run's failure
		wantErr   string            // the first run's errors
		wantFirst []string          // files in the first run's commit
		wantRetry []string          // files in the retry's commit; nil for no commit
	}{
		{
			name:      "source.json write fails",
			dest:      failingGit{fail: "rules_go/2.0/source.json"},
			wantErr:   "rules_go@2.0: write source.json: injected write failure",
			wantFirst: []string{v10Module, v10Source, metadata},
			wantRetry: []string{v20Module, v20Source, metadata},
		},
		{
			name:      "MODULE.bazel write fails",
			dest:      failingGit{fail: "rules_go/2.0/MODULE.bazel"},
			wantErr:   "rules_go@2.0: write MODULE.bazel: injected write failure",
			wantFirst: []string{v10Module, v10Source, metadata},
			wantRetry: []string{v20Module, v20Source, metadata},
		},
		{
			name:      "MODULE.bazel write fails after a partial write",
			dest:      failingGit{fail: "rules_go/2.0/MODULE.bazel", partial: true},
			wantErr:   "rules_go@2.0: write MODULE.bazel: injected write failure",
			wantFirst: []string{v10Module, v10Source, metadata},
			wantRetry: []string{v20Module, v20Source, metadata},
		},
		{
			// The orphan source.json is committed, but without MODULE.bazel
			// the version is not present or listed, and the retry completes it.
			name:      "revert fails",
			dest:      failingGit{fail: "rules_go/2.0/MODULE.bazel", revertErr: errors.New("injected revert failure")},
			wantErr:   "rules_go@2.0: write MODULE.bazel: injected write failure\ninjected revert failure",
			wantFirst: []string{v10Module, v10Source, v20Source, metadata},
			wantRetry: []string{v20Module, metadata},
		},
		{
			name:      "version without source.json is completed",
			preload:   map[string]string{v20Module: module20},
			wantErr:   "<nil>",
			wantFirst: []string{v10Module, v10Source, v20Source, metadata},
		},
		{
			name:      "empty MODULE.bazel is replaced",
			preload:   map[string]string{v20Module: "", v20Source: `{"url": "https://example.com/a.tar.gz"}`},
			wantErr:   "<nil>",
			wantFirst: []string{v10Module, v10Source, v20Module, metadata},
		},
		{
			// Files that earlier releases wrote outside modules/ are left
			// alone, and the versions are written to the registry layout.
			name:      "root-level files from earlier releases",
			preload:   map[string]string{"rules_go/2.0/MODULE.bazel": module20},
			wantErr:   "<nil>",
			wantFirst: []string{v10Module, v10Source, v20Module, v20Source, metadata},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote, work := t.TempDir(), t.TempDir()
			git(t, remote, "init", "--bare", "--initial-branch=main")
			git(t, work, "init", "--initial-branch=main")
			for name, content := range tc.preload {
				file := filepath.Join(work, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			git(t, work, "add", "-A")
			git(t, work, "commit", "--allow-empty", "-m", "base")
			git(t, work, "push", remote, "main")
			base := git(t, remote, "rev-parse", "main")

			origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"1.0", "2.0"}}})
			runSync := func(dest failingGit, wantErr string) {
				t.Helper()
				pub, err := publisher.NewGitPublisher(t.Context(), remote, "main")
				if err != nil {
					t.Fatal(err)
				}
				dest.GitPublisher = pub
				r := &runner{
					workflow: recoveryWorkflow(origin, &config.Registry{Type: "git", URL: remote}),
					source:   registry.NewFileRegistry(origin),
					dest:     &dest,
					local:    &dest,
				}
				defer r.close()
				if got := fmt.Sprint(errors.Join(r.run(t.Context()).Errors...)); got != wantErr {
					t.Errorf("errors = %q, want %q", got, wantErr)
				}
			}
			changed := func(rev string) []string {
				t.Helper()
				out := git(t, remote, "diff", "--name-only", rev+"^", rev)
				return strings.Split(out, "\n")
			}

			runSync(tc.dest, tc.wantErr)
			if got := changed("main"); !slices.Equal(got, tc.wantFirst) || git(t, remote, "rev-parse", "main^") != base {
				t.Errorf("first commit:\n got: %q\nwant: %q (one commit on the base)", got, tc.wantFirst)
			}
			first := git(t, remote, "rev-parse", "main")

			runSync(failingGit{}, "<nil>")
			head := git(t, remote, "rev-parse", "main")
			switch {
			case tc.wantRetry == nil && head != first:
				t.Errorf("retry committed %q, want no commit", changed("main"))
			case tc.wantRetry != nil && (git(t, remote, "rev-parse", "main^") != first || !slices.Equal(changed("main"), tc.wantRetry)):
				t.Errorf("retry commit:\n got: %q\nwant: %q (one commit on the first)", changed("main"), tc.wantRetry)
			}

			runSync(failingGit{}, "<nil>")
			if again := git(t, remote, "rev-parse", "main"); again != head {
				t.Errorf("third sync committed %q, want no commit", changed("main"))
			}
		})
	}
}

// A git destination is checked like a file destination, so origin files that
// the check rejects are refused on every sync instead of being committed and
// rewritten forever.
func TestRemoteRecovery_GitRefusesInvalidOrigin(t *testing.T) {
	git := isolateGit(t)
	for _, tc := range []struct {
		name, file, content, wantErr string
	}{
		{
			name:    "MODULE.bazel names another module",
			file:    "MODULE.bazel",
			content: `module(name = "other", version = "1.0")`,
			wantErr: "rules_go@1.0: MODULE.bazel is empty or invalid",
		},
		{
			name:    "source.json patch with an invalid name",
			file:    "source.json",
			content: `{"url": "https://example.com/a.tar.gz", "patches": {".git": "sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="}}`,
			wantErr: `rules_go@1.0: invalid registry path "rules_go/1.0/patches/.git": '.git' segment`,
		},
		{
			name:    "source.json patch with a character the file segment pattern refuses",
			file:    "source.json",
			content: `{"url": "https://example.com/a.tar.gz", "patches": {"fix:ads.patch": "sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="}}`,
			wantErr: `rules_go@1.0: invalid registry path "rules_go/1.0/patches/fix:ads.patch": file segment "fix:ads.patch" must match ^[A-Za-z0-9._+-]+$`,
		},
		{
			name:    "source.json patch with an unsupported integrity",
			file:    "source.json",
			content: `{"url": "https://example.com/a.tar.gz", "patches": {"fix.patch": "md5-1B2M2Y8AsgTpgAmY7PhCfg=="}}`,
			wantErr: "rules_go@1.0: patches/fix.patch: unsupported attachment integrity algorithm",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote, work := t.TempDir(), t.TempDir()
			git(t, remote, "init", "--bare", "--initial-branch=main")
			git(t, work, "init", "--initial-branch=main")
			git(t, work, "commit", "--allow-empty", "-m", "base")
			git(t, work, "push", remote, "main")
			base := git(t, remote, "rev-parse", "main")

			origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"1.0"}}})
			bad := filepath.Join(origin, "modules", "rules_go", "1.0", tc.file)
			if err := os.WriteFile(bad, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			svc := NewService(&config.Config{Workflows: []*config.Workflow{
				recoveryWorkflow(origin, &config.Registry{Type: "git", URL: remote}),
			}})
			for run := 1; run <= 2; run++ {
				result, err := svc.Run(t.Context(), "sync", Options{})
				if err != nil {
					t.Fatal(err)
				}
				if got := fmt.Sprint(errors.Join(result.Errors...)); got != tc.wantErr || result.ModulesWritten != 0 {
					t.Errorf("run %d: errors = %q, written = %d; want %q, 0", run, got, result.ModulesWritten, tc.wantErr)
				}
			}
			if head := git(t, remote, "rev-parse", "main"); head != base {
				t.Errorf("sync committed %s, want no commit", head)
			}
		})
	}
}
