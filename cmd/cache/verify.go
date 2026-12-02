package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/depgraph"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

var (
	verifyFormat   string
	verifyCacheDir string
)

var verifyCmd = &cobra.Command{
	Use:   "verify",
	Args:  cmdutil.NoArgs,
	Short: "Verify cached MODULE.bazel dependency closure",
	Long: `Checks that cached MODULE.bazel files are readable and parseable
across exact declared versions, including development dependencies, from the
current MODULE.bazel file. Each module's metadata.json and any source.json
must also be valid JSON.
Bazel resolution and source archive availability require separate checks.

Examples:
  bz cache verify
  bz cache verify --format=json
  bz cache verify --cache-dir=/path/to/cache`,
	RunE:          runVerify,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configureVerifyCmd() {
	cmdutil.AddFormatFlag(verifyCmd, &verifyFormat)
	verifyCmd.Flags().StringVar(&verifyCacheDir, "cache-dir", "", "Cache directory (default: ~/.cache/bz)")
	Cmd.AddCommand(verifyCmd)
}

// verifyResult holds the result of a verify operation for JSON output.
type verifyResult struct {
	Complete       bool     `json:"complete"`
	Cached         int      `json:"cached"`
	Missing        int      `json:"missing"`
	Skipped        int      `json:"skipped"`
	CachedModules  []string `json:"cached_modules"`
	MissingModules []string `json:"missing_modules"`
	// IncompleteModules says why a module listed in missing_modules has a
	// readable MODULE.bazel but is still not complete.
	IncompleteModules []incompleteModule `json:"incomplete_modules,omitempty"`
	SkippedModules    []string           `json:"skipped_modules"`
}

type incompleteModule struct {
	Module string `json:"module"`
	Reason string `json:"reason"`
}

// moduleStatus represents the cache status of a single module.
type moduleStatus struct {
	name    string
	version string
	cached  bool
	// problem says why a version whose MODULE.bazel parses is still not
	// complete: a missing or invalid metadata.json or source.json.
	problem string
	// skipped marks a root dependency with no registry version whose override
	// (local_path_override, git_override, ...) supplies the module instead.
	skipped bool
}

func runVerify(cmd *cobra.Command, args []string) error {
	out := cmd.OutOrStdout()

	cacheDir, err := resolveCacheDir(verifyCacheDir)
	if err != nil {
		return err
	}

	// Load MODULE.bazel
	f, err := module.FindAndLoad()
	if err != nil {
		return fmt.Errorf("failed to load MODULE.bazel: %w", err)
	}

	if len(f.Deps) == 0 {
		if verifyFormat == cmdutil.FormatJSON {
			return printVerifyJSON(out, verifyResult{Complete: true})
		}
		fmt.Fprintln(out, "No dependencies found in MODULE.bazel")
		fmt.Fprintln(out, "\nCache is COMPLETE for declared MODULE.bazel closure.")
		return nil
	}

	if verifyFormat != cmdutil.FormatJSON {
		fmt.Fprintln(out, "Verifying cache for MODULE.bazel dependencies...")
		fmt.Fprintln(out)
	}

	statuses := verifyCachedClosure(cacheDir, f)

	// Build result
	result := verifyResult{}
	for _, s := range statuses {
		if s.skipped {
			result.Skipped++
			result.SkippedModules = append(result.SkippedModules, s.name)
			continue
		}
		modVer := s.name
		if s.version != "" {
			modVer += "@" + s.version
		}
		if s.cached {
			result.Cached++
			result.CachedModules = append(result.CachedModules, modVer)
		} else {
			result.Missing++
			result.MissingModules = append(result.MissingModules, modVer)
			if s.problem != "" {
				result.IncompleteModules = append(result.IncompleteModules, incompleteModule{Module: modVer, Reason: s.problem})
			}
		}
	}
	result.Complete = result.Missing == 0

	if verifyFormat == cmdutil.FormatJSON {
		if err := printVerifyJSON(out, result); err != nil {
			return err
		}
	} else {
		printVerifyText(out, statuses)
		if result.Skipped > 0 {
			fmt.Fprintf(out, "\nnote: %d module(s) skipped: an override replaces their registry version, so the cache cannot hold them and their own dependencies were not checked\n", result.Skipped)
		}

		fmt.Fprintln(out)
		switch {
		case result.Complete && result.Cached == 0:
			fmt.Fprintln(out, "Nothing to verify: every declared dependency is overridden, so none comes from the registry cache.")
		case result.Complete:
			fmt.Fprintln(out, cli.Success("Cache is COMPLETE for declared MODULE.bazel closure."))
		default:
			fmt.Fprintf(out, cli.Error("Cache is INCOMPLETE for declared MODULE.bazel closure.")+" Run '%s' to fix.\n", "bz cache download")
		}
	}

	if !result.Complete {
		return fmt.Errorf("cache incomplete: %d module(s) missing", result.Missing)
	}

	return nil
}

// verifyCachedClosure walks the same declared dependency closure that cache
// download follows. A module is cached only when its MODULE.bazel can be read
// safely and parsed, because otherwise its children cannot be determined.
// Root dependencies follow module.File.RootFetch, the rule cache download uses:
// a root dependency is checked at the version download fetches, and skipped
// when download skips it. Bazel ignores overrides in non-root modules, so the
// rule applies only to roots, and the skip is keyed on the root's own name and
// version: a transitive dependency on the same module at another version is
// still checked against the cache, and one with no version is reported missing.
func verifyCachedClosure(cacheDir string, root *module.File) []moduleStatus {
	declared := depgraph.FromModuleFileDeps(root)
	initial := make([]depgraph.ModuleRef, 0, len(declared))
	overridden := make(map[string]bool)
	for _, ref := range declared {
		version, fetch, _, _ := root.RootFetch(ref.Name, ref.Version)
		if !fetch {
			overridden[ref.Key()] = true
			initial = append(initial, ref)
			continue
		}
		initial = append(initial, depgraph.ModuleRef{Name: ref.Name, Version: version})
	}
	seen := make(map[string]bool)
	queue := append([]depgraph.ModuleRef(nil), initial...)
	statuses := make([]moduleStatus, 0, len(initial))
	cache := registry.NewCacheRegistry(cacheDir)

	for len(queue) > 0 {
		ref := queue[0]
		queue = queue[1:]
		if seen[ref.Key()] {
			continue
		}
		seen[ref.Key()] = true

		if overridden[ref.Key()] {
			statuses = append(statuses, moduleStatus{name: ref.Name, skipped: true})
			continue
		}

		content, err := cache.GetModuleBazel(context.Background(), ref.Name, ref.Version)
		if err != nil {
			statuses = append(statuses, moduleStatus{name: ref.Name, version: ref.Version})
			continue
		}
		parsed, err := module.LoadContent(ref.Name, content)
		if err != nil {
			statuses = append(statuses, moduleStatus{name: ref.Name, version: ref.Version})
			continue
		}

		problem := versionProblem(cache, ref)
		statuses = append(statuses, moduleStatus{name: ref.Name, version: ref.Version, cached: problem == "", problem: problem})
		queue = append(queue, depgraph.FromModuleFileDeps(parsed)...)
	}

	return statuses
}

// versionProblem reports what is wrong with the files next to a cached
// MODULE.bazel: download writes metadata.json for the module and, when the
// registry has one, source.json for the version, and both must be valid JSON.
func versionProblem(cache *registry.FileRegistry, ref depgraph.ModuleRef) string {
	ctx := context.Background()
	if _, err := cache.GetMetadata(ctx, ref.Name); err != nil {
		var syntax *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		switch {
		case errors.Is(err, registry.ErrModuleNotFound):
			return "metadata.json is missing"
		case errors.As(err, &syntax), errors.As(err, &typeErr):
			return "metadata.json is not valid JSON"
		}
		return "metadata.json is unreadable"
	}
	source, err := cache.GetSource(ctx, ref.Name, ref.Version)
	switch {
	case err == nil && !json.Valid(source):
		return "source.json is not valid JSON"
	case err != nil && !errors.Is(err, registry.ErrVersionNotFound):
		return "source.json is unreadable"
	}
	return ""
}

func printVerifyText(w io.Writer, statuses []moduleStatus) {
	for _, s := range statuses {
		label := (moduleVersion{name: s.name, version: s.version}).label()
		if s.skipped {
			fmt.Fprintf(w, "  - %s %s\n", label, cli.Muted("(skipped: overridden, no registry version)"))
		} else if s.problem != "" {
			fmt.Fprintf(w, "  %s %s %s\n", cli.ErrorIcon(), label, cli.Muted("(incomplete: "+s.problem+")"))
		} else if s.cached {
			fmt.Fprintf(w, "  %s %s\n", cli.SuccessIcon(), label)
		} else if s.version == "" {
			fmt.Fprintf(w, "  %s %s %s\n", cli.ErrorIcon(), label, cli.Muted("(missing: no version, and no override supplies one)"))
		} else {
			fmt.Fprintf(w, "  %s %s %s\n", cli.ErrorIcon(), label, cli.Muted("(missing)"))
		}
	}
}

func printVerifyJSON(w io.Writer, result verifyResult) error {
	// Ensure slices are not nil for cleaner JSON output
	if result.CachedModules == nil {
		result.CachedModules = []string{}
	}
	if result.MissingModules == nil {
		result.MissingModules = []string{}
	}
	if result.SkippedModules == nil {
		result.SkippedModules = []string{}
	}

	return cmdutil.WriteJSON(w, result)
}
