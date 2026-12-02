package cache

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/coord"
)

var (
	clearFormat   string
	clearForce    bool
	clearCacheDir string
)

var clearCmd = &cobra.Command{
	Use:   "clear [modules...]",
	Args:  cmdutil.Names("module"),
	Short: "Clear the local module cache",
	Long: `Clears the local module cache.

If no modules are specified, clears the entire cache.
If modules are specified, only those modules are removed.

Use --force to skip confirmation prompts.

Examples:
  bz cache clear                  # Clear entire cache (with confirmation)
  bz cache clear --force          # Clear without confirmation
  bz cache clear rules_go         # Clear only rules_go from cache
  bz cache clear --format=json    # Output as JSON`,
	RunE:          runClear,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configureClearCmd() {
	cmdutil.AddFormatFlag(clearCmd, &clearFormat)
	clearCmd.Flags().BoolVarP(&clearForce, "force", "f", false, "Skip confirmation prompt")
	clearCmd.Flags().StringVar(&clearCacheDir, "cache-dir", "", "Cache directory (default: ~/.cache/bz)")
	Cmd.AddCommand(clearCmd)
}

// clearResult holds the result of a clear operation for JSON output.
type clearResult struct {
	ModulesCleared int      `json:"modules_cleared"`
	BytesCleared   int64    `json:"bytes_cleared"`
	SizeCleared    string   `json:"size_cleared"`
	Modules        []string `json:"modules,omitempty"`
	// Failed lists the modules that could not be removed, with the reason.
	Failed []clearFailure `json:"failed,omitempty"`
	// Skipped counts cache entries left in place because their names are
	// not valid module names (only when clearing the whole cache).
	Skipped int `json:"skipped,omitempty"`
}

// clearFailure is a module that could not be removed.
type clearFailure struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

// removeModule deletes one module directory under the cache root. It is a
// variable so tests can make a removal fail.
var removeModule = func(root *os.Root, name string) error { return root.RemoveAll(name) }

func runClear(cmd *cobra.Command, args []string) error {
	if err := cli.CheckCommandAllowed("clear"); err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	in := cmd.InOrStdin()

	if err := validateClearArgs(args); err != nil {
		return err
	}

	cacheDir, err := resolveCacheDir(clearCacheDir)
	if err != nil {
		return err
	}

	modulesDir := filepath.Join(cacheDir, "modules")

	// Check if cache exists
	if _, err := os.Stat(modulesDir); os.IsNotExist(err) {
		if len(args) > 0 {
			return notCachedError(modulesDir, args)
		}
		if clearFormat == cmdutil.FormatJSON {
			return printClearJSON(out, clearResult{})
		}
		fmt.Fprintln(out, "Cache already empty or does not exist.")
		fmt.Fprintln(out, cli.Success("Cache cleared."))
		return nil
	}

	if err := checkClearDirsSafe(cacheDir, modulesDir); err != nil {
		return err
	}

	if missing := notCached(modulesDir, args); len(missing) > 0 {
		return notCachedError(modulesDir, missing)
	}

	modulesToClear, skipped, err := selectClearTargets(modulesDir, args)
	if err != nil {
		return err
	}
	if skipped > 0 && clearFormat != cmdutil.FormatJSON {
		fmt.Fprintf(out, "Skipping %d entr%s in %s that %s not module names.\n",
			skipped, plural(skipped, "y", "ies"), modulesDir, plural(skipped, "is", "are"))
	}

	if len(modulesToClear) == 0 {
		if clearFormat == cmdutil.FormatJSON {
			return printClearJSON(out, clearResult{Skipped: skipped})
		}
		fmt.Fprintln(out, "Cache already empty.")
		fmt.Fprintln(out, cli.Success("Cache cleared."))
		return nil
	}

	totalSize, err := targetsSize(modulesDir, modulesToClear)
	if err != nil {
		return err
	}

	// The prompt is written to stdout, which --format=json keeps for the
	// document, so JSON output never implies consent.
	if !clearForce && clearFormat == cmdutil.FormatJSON {
		return fmt.Errorf("refusing to clear %d module(s) without confirmation: pass --force with --format=json", len(modulesToClear))
	}

	// Confirm if not forced
	if !clearForce && !confirmClear(out, in, len(modulesToClear), totalSize) {
		return nil
	}

	// Deletes go through os.Root so that nothing outside modulesDir can be
	// removed, even through a symlinked path component.
	root, err := os.OpenRoot(modulesDir)
	if err != nil {
		return fmt.Errorf("open cache directory: %w", err)
	}
	defer root.Close()

	result := removeTargets(root, modulesDir, modulesToClear)
	result.Skipped = skipped

	if clearFormat == cmdutil.FormatJSON {
		if err := printClearJSON(out, result); err != nil {
			return err
		}
		return clearFailureError(result, len(modulesToClear))
	}
	if len(result.Failed) > 0 {
		return clearFailureError(result, len(modulesToClear))
	}

	if result.ModulesCleared == 1 {
		fmt.Fprintf(out, "Cleared 1 module (%s) from cache.\n", result.SizeCleared)
	} else {
		fmt.Fprintf(out, "Cleared %d modules (%s) from cache.\n", result.ModulesCleared, result.SizeCleared)
	}
	fmt.Fprintln(out, cli.Success("Cache cleared."))

	return nil
}

// removeTargets removes the named modules and reports what happened. Only what
// was actually removed is counted: a failed module adds neither to the module
// count nor to the bytes.
func removeTargets(root *os.Root, modulesDir string, names []string) clearResult {
	var result clearResult
	for _, moduleName := range names {
		size := moduleSize(modulesDir, moduleName)
		if err := removeModule(root, moduleName); err != nil {
			result.Failed = append(result.Failed, clearFailure{Name: moduleName, Error: err.Error()})
			continue
		}
		result.ModulesCleared++
		result.BytesCleared += size
		result.Modules = append(result.Modules, moduleName)
	}
	result.SizeCleared = formatSize(result.BytesCleared)
	return result
}

// moduleSize is the size of one module directory, 0 when it cannot be read.
func moduleSize(modulesDir, name string) int64 {
	dir, err := coord.Join(modulesDir, name)
	if err != nil {
		return 0
	}
	return calculateDirSize(dir)
}

// clearFailureError is nil when nothing failed. Otherwise it names each
// failure and says what was cleared, so a partial clear is never reported as
// a success. In JSON mode the result was already printed.
func clearFailureError(result clearResult, total int) error {
	if len(result.Failed) == 0 {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "failed to clear %d of %d module%s", len(result.Failed), total, plural(total, "", "s"))
	for _, f := range result.Failed {
		fmt.Fprintf(&b, "\n  - %q: %s", f.Name, f.Error)
	}
	if result.ModulesCleared == 0 {
		b.WriteString("\nnote: nothing was cleared")
	} else {
		fmt.Fprintf(&b, "\nnote: cleared %d module%s (%s); the rest are still in the cache", result.ModulesCleared, plural(result.ModulesCleared, "", "s"), result.SizeCleared)
	}
	return errors.New(b.String())
}

// notCached returns the named modules that have no directory in the cache.
func notCached(modulesDir string, names []string) []string {
	var missing []string
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(modulesDir, name)); err != nil && !slices.Contains(missing, name) {
			missing = append(missing, name)
		}
	}
	return missing
}

// notCachedError says nothing was cleared: clearing a module that is not
// cached would otherwise report a success that did nothing.
func notCachedError(modulesDir string, names []string) error {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = fmt.Sprintf("%q", n)
	}
	return fmt.Errorf("cannot clear %s: not in the cache at %s\nnote: nothing was cleared\nhelp: name modules that are cached, or run bz cache clear with no names to clear them all",
		strings.Join(quoted, ", "), modulesDir)
}

// uniqueNames drops repeated names, keeping the first occurrence's order, so a
// module named twice is cleared and counted once.
func uniqueNames(names []string) []string {
	var out []string
	for _, n := range names {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// selectClearTargets returns the module directories to remove. Explicit
// arguments (already validated) are used as given. When clearing the whole
// cache, only directories whose names are valid module names are selected;
// anything else (for example ".git" or stray user directories) is left in
// place and counted in skipped.
func selectClearTargets(modulesDir string, args []string) (names []string, skipped int, err error) {
	if len(args) > 0 {
		return uniqueNames(args), 0, nil
	}
	entries, err := os.ReadDir(modulesDir)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to read cache directory: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if coord.ValidateModuleName(entry.Name()) != nil {
			skipped++
			continue
		}
		names = append(names, entry.Name())
	}
	return names, skipped, nil
}

// lookupHome returns the user's home directory. It is a variable so tests
// can simulate an environment where no home directory can be determined.
var lookupHome = func() (string, error) {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home, nil
	}
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	if u.HomeDir == "" {
		return "", errors.New("user has no home directory")
	}
	return u.HomeDir, nil
}

// checkClearDirsSafe refuses to clear when the cache directory or its modules
// directory is, by file identity (following symlinks), a filesystem root, the
// user's home directory, or any parent of it. Identity rather than path text
// is compared, so case-insensitive filesystems and symlinked spellings cannot
// slip past. If no home directory can be determined the guard refuses
// instead of being skipped.
func checkClearDirsSafe(dirs ...string) error {
	home, err := lookupHome()
	if err != nil {
		return fmt.Errorf("refusing to clear the cache: cannot determine the home directory to protect (%w); set HOME", err)
	}
	protected, err := protectedDirs(home)
	if err != nil {
		return fmt.Errorf("refusing to clear the cache: %w", err)
	}
	for _, dir := range dirs {
		info, err := os.Stat(dir)
		if err != nil {
			return fmt.Errorf("refusing to clear %s: %w", dir, err)
		}
		if isFilesystemRoot(dir) {
			return fmt.Errorf("refusing to clear %s: it resolves to the filesystem root", dir)
		}
		for _, p := range protected {
			if os.SameFile(info, p.info) {
				return fmt.Errorf("refusing to clear %s: it is the home directory or one of its parents (%s)", dir, p.path)
			}
		}
	}
	return nil
}

type protectedDir struct {
	path string
	info os.FileInfo
}

// protectedDirs stats home and each of its ancestors up to the filesystem
// root, following symlinks in home first.
func protectedDirs(home string) ([]protectedDir, error) {
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return nil, fmt.Errorf("resolve home directory: %w", err)
	}
	var out []protectedDir
	for p := home; ; p = filepath.Dir(p) {
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", p, err)
		}
		out = append(out, protectedDir{path: p, info: info})
		if filepath.Dir(p) == p {
			break
		}
	}
	return out, nil
}

// isFilesystemRoot reports whether dir resolves to a filesystem root.
func isFilesystemRoot(dir string) bool {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return false
	}
	if filepath.Dir(resolved) == resolved {
		return true
	}
	rootPath := filepath.VolumeName(resolved) + string(filepath.Separator)
	a, errA := os.Stat(resolved)
	b, errB := os.Stat(rootPath)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// validateClearArgs rejects module arguments that are not valid module
// names. They become path segments under the cache, so this runs before any
// filesystem access.
func validateClearArgs(args []string) error {
	for _, arg := range args {
		if err := coord.ValidateModuleName(arg); err != nil {
			return fmt.Errorf("refusing to clear %q: %w", arg, err)
		}
	}
	return nil
}

// targetsSize returns the total size of the named module directories,
// refusing any name that does not resolve strictly inside modulesDir.
func targetsSize(modulesDir string, names []string) (int64, error) {
	var total int64
	for _, name := range names {
		moduleDir, err := coord.Join(modulesDir, name)
		if err != nil {
			return 0, fmt.Errorf("refusing to clear %q: %w", name, err)
		}
		total += calculateDirSize(moduleDir)
	}
	return total, nil
}

// confirmClear prompts for confirmation. A read error (for example, stdin
// closed) is treated as the user declining.
func confirmClear(out io.Writer, in io.Reader, count int, size int64) bool {
	fmt.Fprintf(out, "This will clear %d module(s) (%s) from the cache.\n", count, formatSize(size))
	fmt.Fprint(out, "Continue? [y/N] ")

	response, err := bufio.NewReader(in).ReadString('\n')
	if err != nil {
		return false
	}
	response = strings.TrimSpace(strings.ToLower(response))
	if response != "y" && response != "yes" {
		fmt.Fprintln(out, "Aborted.")
		return false
	}
	return true
}

// calculateDirSize calculates the total size of a directory.
func calculateDirSize(dir string) int64 {
	var size int64
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // skip inaccessible entries during size calculation
		}
		if !d.IsDir() {
			info, err := d.Info()
			if err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size
}

func printClearJSON(w io.Writer, result clearResult) error {
	if result.Modules == nil {
		result.Modules = []string{}
	}
	return cmdutil.WriteJSON(w, result)
}
