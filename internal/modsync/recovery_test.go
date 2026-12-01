package modsync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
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

// failingGit fails one write before it reaches the clone.
type failingGit struct {
	*publisher.GitPublisher
	fail string
}

func (p *failingGit) Put(ctx context.Context, path string, content []byte) error {
	if path == p.fail {
		return errors.New("injected write failure")
	}
	return p.GitPublisher.Put(ctx, path, content)
}

// A version whose files cannot all be written is left out of the commit, and
// the next sync commits it exactly once.
func TestRemoteRecovery_Git(t *testing.T) {
	git := isolateGit(t)
	for _, tc := range []struct {
		name      string
		preload   string // a file already committed
		fail      string // the write that fails in the first run
		wantFirst []string
		wantRetry []string // files in the retry's commit; nil for no commit
	}{
		{
			name:      "source.json write fails",
			fail:      "rules_go/2.0/source.json",
			wantFirst: []string{"rules_go/1.0/MODULE.bazel", "rules_go/1.0/source.json"},
			wantRetry: []string{"rules_go/2.0/MODULE.bazel", "rules_go/2.0/source.json"},
		},
		{
			name:      "MODULE.bazel write fails",
			fail:      "rules_go/2.0/MODULE.bazel",
			wantFirst: []string{"rules_go/1.0/MODULE.bazel", "rules_go/1.0/source.json"},
			wantRetry: []string{"rules_go/2.0/MODULE.bazel", "rules_go/2.0/source.json"},
		},
		{
			name:      "version without source.json is completed",
			preload:   "rules_go/2.0/MODULE.bazel",
			wantFirst: []string{"rules_go/1.0/MODULE.bazel", "rules_go/1.0/source.json", "rules_go/2.0/source.json"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote, work := t.TempDir(), t.TempDir()
			git(t, remote, "init", "--bare", "--initial-branch=main")
			git(t, work, "init", "--initial-branch=main")
			if tc.preload != "" {
				file := filepath.Join(work, filepath.FromSlash(tc.preload))
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte("preloaded"), 0o644); err != nil {
					t.Fatal(err)
				}
				git(t, work, "add", ".")
			}
			git(t, work, "commit", "--allow-empty", "-m", "base")
			git(t, work, "push", remote, "main")
			base := git(t, remote, "rev-parse", "main")

			origin := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"rules_go": {Versions: []string{"1.0", "2.0"}}})
			runSync := func(fail string) {
				t.Helper()
				pub, err := publisher.NewGitPublisher(remote, "main")
				if err != nil {
					t.Fatal(err)
				}
				r := &runner{
					workflow: recoveryWorkflow(origin, &config.Registry{Type: "git", URL: remote}),
					source:   registry.NewFileRegistry(origin),
					dest:     &failingGit{GitPublisher: pub, fail: fail},
				}
				defer r.close()
				wantErr := "<nil>"
				if fail != "" {
					wantErr = "rules_go@2.0: write " + path.Base(fail) + ": injected write failure"
				}
				if got := fmt.Sprint(errors.Join(r.run(t.Context()).Errors...)); got != wantErr {
					t.Errorf("errors = %q, want %q", got, wantErr)
				}
			}
			changed := func(rev string) []string {
				t.Helper()
				out := git(t, remote, "diff", "--name-only", rev+"^", rev)
				return strings.Split(out, "\n")
			}

			runSync(tc.fail)
			if got := changed("main"); !slices.Equal(got, tc.wantFirst) || git(t, remote, "rev-parse", "main^") != base {
				t.Errorf("first commit:\n got: %q\nwant: %q (one commit on the base)", got, tc.wantFirst)
			}
			first := git(t, remote, "rev-parse", "main")

			runSync("")
			head := git(t, remote, "rev-parse", "main")
			switch {
			case tc.wantRetry == nil && head != first:
				t.Errorf("retry committed %q, want no commit", changed("main"))
			case tc.wantRetry != nil && (git(t, remote, "rev-parse", "main^") != first || !slices.Equal(changed("main"), tc.wantRetry)):
				t.Errorf("retry commit:\n got: %q\nwant: %q (one commit on the first)", changed("main"), tc.wantRetry)
			}

			runSync("")
			if again := git(t, remote, "rev-parse", "main"); again != head {
				t.Errorf("third sync committed %q, want no commit", changed("main"))
			}
		})
	}
}
