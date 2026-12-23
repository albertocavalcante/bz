package publisher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/registry"
)

// GitPublisher writes module files to a git repository in the registry
// layout: module-relative paths land under modules/ in a clone of the
// branch, as they do for a file destination, and Finalize commits and pushes
// them.
type GitPublisher struct {
	repoURL    string
	branch     string
	workDir    string         // temp directory with cloned repo
	root       *os.Root       // confines file access to workDir
	files      *FilePublisher // registry layout inside workDir
	hasChanges bool
	prior      map[string]priorFile // content before this session's first write, by module-relative path
}

type priorFile struct {
	content []byte
	existed bool
}

// gitTimeout bounds every git command, so an unreachable or stalled remote
// cannot hang a sync.
var gitTimeout = 5 * time.Minute

// gitWaitDelay is how long a killed git may keep the output pipes open. git
// starts helpers (git-remote-https, ssh) that inherit them and outlive it.
const gitWaitDelay = 3 * time.Second

// NewGitPublisher creates a new git repository publisher.
// It clones the repository to a temporary directory; an empty repository
// (no refs yet) is initialized on the branch instead, and the first push
// creates it.
func NewGitPublisher(ctx context.Context, repoURL, branch string) (*GitPublisher, error) {
	if repoURL == "" {
		return nil, fmt.Errorf("repository URL is required")
	}
	if branch == "" {
		branch = "main"
	}

	// Create temp directory
	workDir, err := os.MkdirTemp("", "bz-git-publisher-*")
	if err != nil {
		return nil, fmt.Errorf("create temp directory: %w", err)
	}

	p := &GitPublisher{
		repoURL: repoURL,
		branch:  branch,
		workDir: workDir,
	}

	// Clone the repository
	if err := p.clone(ctx); err != nil {
		// Clean up on failure
		_ = os.RemoveAll(workDir)
		return nil, err
	}

	root, err := os.OpenRoot(workDir)
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("open work directory: %w", err)
	}
	files, err := NewFileRegistryPublisher(workDir)
	if err != nil {
		_ = root.Close()
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("open work directory: %w", err)
	}
	p.root, p.files = root, files

	return p, nil
}

// Put writes content to a module-relative path under modules/ in the clone.
// The path must be a valid registry path (see coord.ValidateRegistryPath);
// the write is confined to the clone.
func (p *GitPublisher) Put(ctx context.Context, path string, content []byte) error {
	if err := p.remember(path); err != nil {
		return err
	}
	return p.files.Put(ctx, path, content)
}

// Replace atomically replaces a file in an existing module directory of the
// clone, such as a module's metadata.json.
func (p *GitPublisher) Replace(path string, content []byte) error {
	if err := p.remember(path); err != nil {
		return err
	}
	return p.files.Replace(path, content)
}

// remember records a path's content before this session's first write to it,
// for Revert, and marks the clone as changed.
func (p *GitPublisher) remember(path string) error {
	if p.root == nil {
		return errors.New("git publisher is closed")
	}
	if err := coord.ValidateRegistryPath(path); err != nil {
		return err
	}
	if _, seen := p.prior[path]; !seen {
		old, err := p.root.ReadFile(clonePath(path))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("read file: %w", err)
		}
		if p.prior == nil {
			p.prior = make(map[string]priorFile)
		}
		p.prior[path] = priorFile{content: old, existed: err == nil}
	}
	p.hasChanges = true
	return nil
}

// clonePath maps a module-relative registry path to its location in the clone.
func clonePath(path string) string {
	return filepath.Join(registry.ModulesDir, filepath.FromSlash(path))
}

// Revert restores module-relative paths written in this session to their
// prior content, or removes them if they did not exist, so Finalize does not
// commit them.
func (p *GitPublisher) Revert(paths ...string) error {
	if p.root == nil {
		return errors.New("git publisher is closed")
	}
	for _, path := range paths {
		prior, seen := p.prior[path]
		if !seen {
			continue
		}
		var err error
		if prior.existed {
			err = replaceInRoot(p.root, filepath.ToSlash(clonePath(path)), prior.content)
		} else if err = p.root.Remove(clonePath(path)); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return fmt.Errorf("revert %s: %w", path, err)
		}
	}
	return nil
}

// Read returns a module-relative file from the clone, with the size and
// file-type limits of registry reads.
func (p *GitPublisher) Read(path string) ([]byte, error) {
	if p.root == nil {
		return nil, errors.New("git publisher is closed")
	}
	return p.files.Read(path)
}

// Exists checks if a module-relative path exists in the clone.
func (p *GitPublisher) Exists(ctx context.Context, path string) (bool, error) {
	if p.root == nil {
		return false, errors.New("git publisher is closed")
	}
	return p.files.Exists(ctx, path)
}

// Finalize commits and pushes all changes.
func (p *GitPublisher) Finalize(ctx context.Context, message string) error {
	if !p.hasChanges {
		return nil
	}

	if message == "" {
		message = "Update module files"
	}

	// Stage all changes
	if err := p.runGitCommand(ctx, "add", "."); err != nil {
		return fmt.Errorf("git add: %w", err)
	}

	// Check if there are staged changes
	// diff --cached --quiet exits with 0 if no changes, 1 if changes
	if err := p.runGitCommand(ctx, "diff", "--cached", "--quiet"); err == nil {
		// No changes to commit
		return nil
	}

	// Commit
	if err := p.runGitCommand(ctx, "commit", "-m", message); err != nil {
		return fmt.Errorf("git commit: %w", err)
	}

	// Push
	if err := p.runGitCommand(ctx, "push", "origin", "HEAD:refs/heads/"+p.branch); err != nil {
		return fmt.Errorf("git push: %w", err)
	}

	return nil
}

// Type returns the publisher type identifier.
func (p *GitPublisher) Type() string {
	return TypeGit
}

// Close removes the temporary directory.
func (p *GitPublisher) Close() error {
	if p.files != nil {
		_ = p.files.Close()
		p.files = nil
	}
	if p.root != nil {
		_ = p.root.Close()
		p.root = nil
	}
	if p.workDir != "" {
		return os.RemoveAll(p.workDir)
	}
	return nil
}

// clone clones the repository to the work directory, or initializes it when
// the remote has no refs at all (a freshly created bare repository).
func (p *GitPublisher) clone(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	_, stderr, err := execGit(ctx, "", "clone", "--depth", "1", "--branch", p.branch, "--", p.repoURL, p.workDir)
	if err == nil {
		return nil
	}
	if ctx.Err() == nil {
		refs, lsErr := lsRemote(ctx, p.repoURL)
		if lsErr == nil && refs == "" {
			return p.bootstrap(ctx)
		}
	}
	return fmt.Errorf("git clone: %w", gitFailure(ctx, stderr, err))
}

// bootstrap turns the work directory into a clone of an empty remote.
func (p *GitPublisher) bootstrap(ctx context.Context) error {
	for _, args := range [][]string{
		{"init", "--initial-branch=" + p.branch},
		{"remote", "add", "--", "origin", p.repoURL},
	} {
		if _, stderr, err := execGit(ctx, p.workDir, args...); err != nil {
			return fmt.Errorf("git %s: %w", args[0], gitFailure(ctx, stderr, err))
		}
	}
	return nil
}

// lsRemote lists the refs of a remote; empty output means the repository
// has none.
func lsRemote(ctx context.Context, url string) (string, error) {
	out, _, err := execGit(ctx, "", "ls-remote", "--", url)
	return strings.TrimSpace(out), err
}

// execGit runs git in dir (the current directory when empty) with the
// scrubbed environment and returns its stdout and stderr. A killed git cannot
// keep the call waiting for its helpers' pipes longer than gitWaitDelay.
func execGit(ctx context.Context, dir string, args ...string) (stdout, stderr string, err error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	cmd.WaitDelay = gitWaitDelay
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	return out.String(), errOut.String(), err
}

// gitFailure explains a failed git command: the deadline or cancellation when
// that is why it was killed, otherwise git's own message.
func gitFailure(ctx context.Context, stderr string, err error) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return fmt.Errorf("timed out after %s", gitTimeout)
	case context.Canceled:
		return errors.New("canceled")
	}
	if msg := strings.TrimSpace(stderr); msg != "" {
		return errors.New(msg)
	}
	return err
}

// runGitCommand runs a git command and returns an error if it fails.
// The stdout is discarded; only stderr is captured for error messages.
func (p *GitPublisher) runGitCommand(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	if _, stderr, err := execGit(ctx, p.workDir, args...); err != nil {
		return gitFailure(ctx, stderr, err)
	}

	return nil
}

// repoSelectingEnv lists environment variables that make git operate on a
// repository other than the one in the command's working directory. They are
// set, for example, while git hooks run.
var repoSelectingEnv = []string{
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_COMMON_DIR",
	"GIT_NAMESPACE",
	"GIT_PREFIX",
}

// gitEnv returns the current environment without repository-selecting
// variables, so git subprocesses act only on the publisher's clone, and with
// GIT_TERMINAL_PROMPT=0 last so git's own username and password prompt cannot
// wait for a person even if the caller set it to 1. It does not cover other
// prompts, such as ssh's.
func gitEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !isRepoSelectingEnv(name) {
			out = append(out, kv)
		}
	}
	return append(out, "GIT_TERMINAL_PROMPT=0")
}

func isRepoSelectingEnv(name string) bool {
	for _, v := range repoSelectingEnv {
		if strings.EqualFold(name, v) {
			return true
		}
	}
	return false
}

// Verify GitPublisher implements Publisher and Reverter.
var (
	_ Publisher = (*GitPublisher)(nil)
	_ Reverter  = (*GitPublisher)(nil)
)
