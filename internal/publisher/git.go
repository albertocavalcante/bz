package publisher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/registry"
)

// GitPublisher writes module files to a git repository in the registry
// layout: module-relative paths land under modules/ in a clone of the
// branch, as they do for a file destination, and Finalize commits and pushes
// them.
//
// Registry files are pinned by checksums (attachments by their SRI
// integrity), so their bytes must reach the commit unchanged, and what the
// next run reads from its clone must be the committed bytes. The clone is
// checked out with every git attribute that converts content unset, and
// Finalize stages exactly the files written in this session with
// hash-object --no-filters and update-index, so no ignore rule (.gitignore,
// core.excludesFile) and no attribute or core.autocrlf setting drops or
// rewrites them.
type GitPublisher struct {
	repoURL string
	branch  string
	workDir string               // temp directory with cloned repo
	root    *os.Root             // confines file access to workDir
	files   *FilePublisher       // registry layout inside workDir
	prior   map[string]priorFile // content before this session's first write, by module-relative path
	dirty   map[string]bool      // module-relative paths that differ from the checkout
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
func (p *GitPublisher) Put(ctx context.Context, name string, content []byte) error {
	if err := p.remember(name); err != nil {
		return err
	}
	return p.files.Put(ctx, name, content)
}

// Replace atomically replaces a file in an existing module directory of the
// clone, such as a module's metadata.json.
func (p *GitPublisher) Replace(name string, content []byte) error {
	if err := p.remember(name); err != nil {
		return err
	}
	return p.files.Replace(name, content)
}

// remember records a path's content before this session's first write to it,
// for Revert, and marks it for staging.
func (p *GitPublisher) remember(name string) error {
	if p.root == nil {
		return errors.New("git publisher is closed")
	}
	if err := refuseGitAttributes(name); err != nil {
		return err
	}
	if err := coord.ValidateRegistryPath(name); err != nil {
		return err
	}
	if _, seen := p.prior[name]; !seen {
		prior, err := p.readPrior(name)
		if err != nil {
			return err
		}
		if p.prior == nil {
			p.prior = make(map[string]priorFile)
		}
		p.prior[name] = prior
	}
	if p.dirty == nil {
		p.dirty = make(map[string]bool)
	}
	p.dirty[name] = true
	return nil
}

// readPrior reads a file's checked-out content with the limits of registry
// reads. A path that is not a regular file is refused, as a write to it is.
func (p *GitPublisher) readPrior(name string) (priorFile, error) {
	info, err := p.root.Lstat(clonePath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return priorFile{}, nil
	}
	if err != nil {
		return priorFile{}, fmt.Errorf("read file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return priorFile{}, fmt.Errorf("cannot replace non-regular file %q", name)
	}
	content, err := registry.ReadBounded(p.root, clonePath(name))
	if err != nil {
		return priorFile{}, fmt.Errorf("read file: %w", err)
	}
	return priorFile{content: content, existed: true}, nil
}

// refuseGitAttributes rejects a .gitattributes file anywhere in the registry
// path. Committed, it would change how every clone of the destination checks
// out the files below it (line endings, ident expansion, filters such as
// Git LFS), so their bytes would no longer match their checksums. Windows
// ignores trailing dots and spaces in names, so those are ignored here too.
// A .gitignore or .gitmodules file is harmless: Finalize stages exact paths
// without consulting ignore rules, and submodules are read only from the
// repository root.
func refuseGitAttributes(name string) error {
	for _, segment := range strings.Split(name, "/") {
		if strings.EqualFold(strings.TrimRight(segment, ". "), ".gitattributes") {
			return fmt.Errorf("invalid registry path %q: git destinations do not accept .gitattributes files, which would change how every clone checks out the registry", name)
		}
	}
	return nil
}

// clonePath maps a module-relative registry path to its location in the clone.
func clonePath(name string) string {
	return filepath.Join(registry.ModulesDir, filepath.FromSlash(name))
}

// Revert restores module-relative paths written in this session to their
// prior content, or removes them if they did not exist, so Finalize does not
// commit them.
func (p *GitPublisher) Revert(paths ...string) error {
	if p.root == nil {
		return errors.New("git publisher is closed")
	}
	// Undo the latest write first, so paths that alias on a case-insensitive
	// file system end with their oldest content.
	for _, name := range slices.Backward(paths) {
		prior, seen := p.prior[name]
		if !seen {
			continue
		}
		var err error
		if prior.existed {
			err = replaceInRoot(p.root, filepath.ToSlash(clonePath(name)), prior.content)
		} else if err = p.root.Remove(clonePath(name)); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return fmt.Errorf("revert %s: %w", name, err)
		}
		// The checkout's content is back, so there is nothing to stage.
		delete(p.dirty, name)
	}
	return nil
}

// Read returns a module-relative file from the clone, with the size and
// file-type limits of registry reads.
func (p *GitPublisher) Read(name string) ([]byte, error) {
	if p.root == nil {
		return nil, errors.New("git publisher is closed")
	}
	return p.files.Read(name)
}

// Exists checks if a module-relative path exists in the clone.
func (p *GitPublisher) Exists(ctx context.Context, name string) (bool, error) {
	if p.root == nil {
		return false, errors.New("git publisher is closed")
	}
	return p.files.Exists(ctx, name)
}

// Finalize commits and pushes the files written in this session.
func (p *GitPublisher) Finalize(ctx context.Context, message string) error {
	if len(p.dirty) == 0 {
		return nil
	}
	if p.root == nil {
		return errors.New("git publisher is closed")
	}

	if message == "" {
		message = "Update module files"
	}

	if err := p.stage(ctx); err != nil {
		return err
	}

	// Check if there are staged changes
	// diff --cached --quiet exits with 0 if no changes, 1 if changes
	if err := p.runGitCommand(ctx, "diff", "--cached", "--quiet"); err == nil {
		// No changes to commit
		return nil
	}

	// --no-verify skips pre-commit and commit-msg hooks, such as a global
	// core.hooksPath, which could restage or reject the checksum-pinned files.
	// Identity, signing and the push's credential helpers still come from the
	// user's configuration.
	if err := p.runGitCommand(ctx, "commit", "--no-verify", "-m", message); err != nil {
		return fmt.Errorf("git commit: %w", err)
	}

	// Push
	if err := p.runGitCommand(ctx, "push", "origin", "HEAD:refs/heads/"+p.branch); err != nil {
		return fmt.Errorf("git push: %w", err)
	}

	return nil
}

// stage puts exactly the files written in this session into the index, with
// the bytes on disk: no ignore rule is consulted and no filter or line-ending
// conversion applies. A written path that no longer exists is removed.
func (p *GitPublisher) stage(ctx context.Context) error {
	var present, removed []string
	for _, name := range slices.Sorted(maps.Keys(p.dirty)) {
		info, err := p.root.Lstat(clonePath(name))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			removed = append(removed, path.Join(registry.ModulesDir, name))
		case err != nil:
			return fmt.Errorf("stage %s: %w", name, err)
		case !info.Mode().IsRegular():
			return fmt.Errorf("stage %s: not a regular file", name)
		default:
			present = append(present, path.Join(registry.ModulesDir, name))
		}
	}
	if len(present) > 0 {
		out, err := p.gitInput(ctx, strings.Join(present, "\n")+"\n", "hash-object", "-w", "--no-filters", "--stdin-paths")
		if err != nil {
			return fmt.Errorf("git hash-object: %w", err)
		}
		oids := strings.Fields(out)
		if len(oids) != len(present) {
			return fmt.Errorf("git hash-object: got %d object IDs for %d files", len(oids), len(present))
		}
		var entries strings.Builder
		for i, name := range present {
			fmt.Fprintf(&entries, "100644 %s\t%s\n", oids[i], name)
		}
		if _, err := p.gitInput(ctx, entries.String(), "update-index", "--add", "--index-info"); err != nil {
			return fmt.Errorf("git update-index: %w", err)
		}
	}
	if len(removed) > 0 {
		if _, err := p.gitInput(ctx, "", append([]string{"update-index", "--force-remove", "--"}, removed...)...); err != nil {
			return fmt.Errorf("git update-index: %w", err)
		}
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

	_, stderr, err := execGit(ctx, "", "", "clone", "--no-checkout", "--depth", "1", "--branch", p.branch, "--", p.repoURL, p.workDir)
	if err == nil {
		return p.checkout(ctx)
	}
	if ctx.Err() == nil {
		refs, lsErr := lsRemote(ctx, p.repoURL)
		if lsErr == nil && refs == "" {
			return p.bootstrap(ctx)
		}
	}
	return fmt.Errorf("git clone: %w", gitFailure(ctx, stderr, err))
}

// literalAttributes unsets, for every path, the git attributes that convert
// content between the repository and the work tree. $GIT_DIR/info/attributes
// takes precedence over every .gitattributes file and, with text unset,
// core.autocrlf and core.eol do not apply.
const literalAttributes = "* -text -eol -crlf -ident -filter -working-tree-encoding\n"

// checkout writes the branch's files to the work tree byte for byte, whatever
// the repository's .gitattributes or the user's configuration say.
func (p *GitPublisher) checkout(ctx context.Context) error {
	if err := p.writeLiteralAttributes(); err != nil {
		return err
	}
	if _, stderr, err := execGit(ctx, p.workDir, "", "reset", "--hard", "--quiet", "HEAD"); err != nil {
		return fmt.Errorf("git checkout: %w", gitFailure(ctx, stderr, err))
	}
	return nil
}

func (p *GitPublisher) writeLiteralAttributes() error {
	info := filepath.Join(p.workDir, ".git", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		return fmt.Errorf("write git attributes: %w", err)
	}
	if err := os.WriteFile(filepath.Join(info, "attributes"), []byte(literalAttributes), 0o644); err != nil {
		return fmt.Errorf("write git attributes: %w", err)
	}
	return nil
}

// bootstrap turns the work directory into a clone of an empty remote.
func (p *GitPublisher) bootstrap(ctx context.Context) error {
	for _, args := range [][]string{
		{"init", "--initial-branch=" + p.branch},
		{"remote", "add", "--", "origin", p.repoURL},
	} {
		if _, stderr, err := execGit(ctx, p.workDir, "", args...); err != nil {
			return fmt.Errorf("git %s: %w", args[0], gitFailure(ctx, stderr, err))
		}
	}
	return p.writeLiteralAttributes()
}

// lsRemote lists the refs of a remote; empty output means the repository
// has none.
func lsRemote(ctx context.Context, url string) (string, error) {
	out, _, err := execGit(ctx, "", "", "ls-remote", "--", url)
	return strings.TrimSpace(out), err
}

// execGit runs git in dir (the current directory when empty) with the
// scrubbed environment and the given standard input, and returns its stdout
// and stderr. A killed git cannot keep the call waiting for its helpers'
// pipes longer than gitWaitDelay.
func execGit(ctx context.Context, dir, stdin string, args ...string) (stdout, stderr string, err error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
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
	_, err := p.gitInput(ctx, "", args...)
	return err
}

// gitInput runs a git command in the clone with the given standard input and
// returns its stdout.
func (p *GitPublisher) gitInput(ctx context.Context, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	stdout, stderr, err := execGit(ctx, p.workDir, stdin, args...)
	if err != nil {
		return "", gitFailure(ctx, stderr, err)
	}
	return stdout, nil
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
