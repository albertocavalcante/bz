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

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/registry"
)

// GitPublisher writes module files to a git repository.
type GitPublisher struct {
	repoURL    string
	branch     string
	workDir    string   // temp directory with cloned repo
	root       *os.Root // confines file access to workDir
	hasChanges bool
	prior      map[string]priorFile // content before this session's first write
}

type priorFile struct {
	content []byte
	existed bool
}

// NewGitPublisher creates a new git repository publisher.
// It clones the repository to a temporary directory.
func NewGitPublisher(repoURL, branch string) (*GitPublisher, error) {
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
	if err := p.clone(); err != nil {
		// Clean up on failure
		_ = os.RemoveAll(workDir)
		return nil, err
	}

	root, err := os.OpenRoot(workDir)
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("open work directory: %w", err)
	}
	p.root = root

	return p, nil
}

// Put writes content to a file in the cloned repository.
// The path must be a valid registry path (see coord.ValidateRegistryPath);
// the write is confined to the clone.
func (p *GitPublisher) Put(_ context.Context, path string, content []byte) error {
	if p.root == nil {
		return errors.New("git publisher is closed")
	}
	if err := coord.ValidateRegistryPath(path); err != nil {
		return err
	}
	if _, seen := p.prior[path]; !seen {
		old, err := p.root.ReadFile(filepath.FromSlash(path))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("read file: %w", err)
		}
		if p.prior == nil {
			p.prior = make(map[string]priorFile)
		}
		p.prior[path] = priorFile{content: old, existed: err == nil}
	}
	if err := putInRoot(p.root, path, content); err != nil {
		return err
	}
	p.hasChanges = true
	return nil
}

// Revert restores paths written in this session to their prior content, or
// removes them if they did not exist, so Finalize does not commit them.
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
			err = replaceInRoot(p.root, path, prior.content)
		} else if err = p.root.Remove(filepath.FromSlash(path)); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return fmt.Errorf("revert %s: %w", path, err)
		}
	}
	return nil
}

// Read returns a file from the clone, with the size and file-type limits of
// registry reads.
func (p *GitPublisher) Read(path string) ([]byte, error) {
	if p.root == nil {
		return nil, errors.New("git publisher is closed")
	}
	if err := coord.ValidateRegistryPath(path); err != nil {
		return nil, err
	}
	return registry.ReadBounded(p.root, filepath.FromSlash(path))
}

// Exists checks if a file exists in the cloned repository.
func (p *GitPublisher) Exists(_ context.Context, path string) (bool, error) {
	if p.root == nil {
		return false, errors.New("git publisher is closed")
	}
	return existsInRoot(p.root, path)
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
	if err := p.runGitCommand(ctx, "push"); err != nil {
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
	if p.root != nil {
		_ = p.root.Close()
		p.root = nil
	}
	if p.workDir != "" {
		return os.RemoveAll(p.workDir)
	}
	return nil
}

// clone clones the repository to the work directory.
func (p *GitPublisher) clone() error {
	ctx := context.Background()

	args := []string{"clone", "--depth", "1", "--branch", p.branch, "--", p.repoURL, p.workDir}

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = gitEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone: %s: %w", strings.TrimSpace(stderr.String()), err)
	}

	return nil
}

// runGitCommand runs a git command and returns an error if it fails.
// The stdout is discarded; only stderr is captured for error messages.
func (p *GitPublisher) runGitCommand(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = p.workDir
	cmd.Env = gitEnv()

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = err.Error()
		}
		return fmt.Errorf("%s", errMsg)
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
// variables, so git subprocesses act only on the publisher's clone.
func gitEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !isRepoSelectingEnv(name) {
			out = append(out, kv)
		}
	}
	return out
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
