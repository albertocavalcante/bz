package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/go-bzlmod/graph"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/resolve"
)

var (
	verifyFormat string
)

var verifyCmd = &cobra.Command{
	Use:   "verify",
	Args:  cmdutil.NoArgs,
	Short: "Verify cached MODULE.bazel dependency closure",
	Long: `Checks that the cache holds what an offline resolution of the current
MODULE.bazel reads, the module set bz cache download fills. MODULE.bazel is
resolved against the cache, with your module's development dependencies, its
overrides applied to the whole graph, and the modules Bazel's built-in
bazel_tools requires when bz knows the Bazel release. The cache is read
whatever the network mode and registry setting, and an empty or absent cache
is checked like any other. Each module the resolution reads must have a
parseable MODULE.bazel and a valid metadata.json, and each version it selects
a valid source.json. A module an override takes from a local path, a
repository, an archive or another file:// registry is listed as skipped. Verify never uses the
network: an override that names a remote registry fails it, because offline
commands cannot read that registry.

When the cache lacks a module file, resolution stops there, so verify names
that module and others may be missing too; bz cache download fetches them all.
With --format=json the report then has "partial": true and lists no cached
modules, since none was checked. A resolution failure is reported in "error".
Source archive availability requires a separate check.

Examples:
  bz cache verify
  bz cache verify --format=json`,
	RunE:          runVerify,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configureVerifyCmd() {
	cmdutil.AddFormatFlag(verifyCmd, &verifyFormat)
	Cmd.AddCommand(verifyCmd)
}

// verifyResult holds the result of a verify operation for JSON output.
type verifyResult struct {
	Complete bool `json:"complete"`
	Cached   int  `json:"cached"`
	Missing  int  `json:"missing"`
	Skipped  int  `json:"skipped"`
	// Partial says resolution stopped at a module file the cache lacks:
	// missing_modules names the ones it stopped at, others may be missing,
	// and cached_modules is empty because no module was checked.
	Partial        bool     `json:"partial,omitempty"`
	CachedModules  []string `json:"cached_modules"`
	MissingModules []string `json:"missing_modules"`
	// IncompleteModules says why a module listed in missing_modules is not
	// complete when the reason is not a missing MODULE.bazel: one that does
	// not parse, or a missing or invalid metadata.json or source.json.
	IncompleteModules []incompleteModule `json:"incomplete_modules,omitempty"`
	SkippedModules    []string           `json:"skipped_modules"`
	// Error is why MODULE.bazel could not be resolved against the cache,
	// such as a damaged cached file; nothing else was checked.
	Error string `json:"error,omitempty"`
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
	// problem says why a version is not complete: a MODULE.bazel that does
	// not parse, or a missing or invalid metadata.json or source.json.
	problem string
	// skipped marks a module that an override (local_path_override,
	// git_override, a registry of its own, ...) takes from somewhere the
	// cache does not hold; kind is the override's kind.
	skipped bool
	kind    string
}

func runVerify(cmd *cobra.Command, args []string) error {
	out := cmd.OutOrStdout()

	cacheDir, _, err := cli.CacheDir()
	if err != nil {
		return err
	}

	// Load MODULE.bazel
	f, err := module.FindAndLoad()
	if err != nil {
		return fmt.Errorf("failed to load MODULE.bazel: %w", err)
	}

	statuses, partial, err := verifyResolvedModules(cmdutil.CommandContext(cmd), cmd.ErrOrStderr(), cacheDir, f)
	if err != nil {
		if verifyFormat == cmdutil.FormatJSON {
			if jsonErr := printVerifyJSON(out, verifyResult{Error: err.Error()}); jsonErr != nil {
				return jsonErr
			}
		}
		return err
	}
	if verifyFormat != cmdutil.FormatJSON {
		fmt.Fprintln(out, "Verifying cache for MODULE.bazel dependencies...")
		fmt.Fprintln(out)
	}

	// Build result
	result := verifyResult{Partial: partial}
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
			fmt.Fprintf(out, "\nnote: %d module(s) skipped: an override takes them from outside the registry the cache holds, so the cache cannot hold them\n", result.Skipped)
		}
		if partial {
			fmt.Fprintln(out, "\nnote: resolution stops at the first module file the cache lacks, so other modules may be missing too")
		}

		if len(statuses) > 0 {
			fmt.Fprintln(out)
		}
		switch {
		case result.Complete && result.Cached == 0 && result.Skipped == 0:
			fmt.Fprintln(out, "No dependencies found in MODULE.bazel")
			fmt.Fprintln(out, "\n"+cli.Success("Cache is COMPLETE for declared MODULE.bazel closure."))
		case result.Complete && result.Cached == 0:
			fmt.Fprintln(out, "Nothing to verify: every dependency is overridden, so none comes from the registry cache.")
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

// verifyResolvedModules checks the module set cache download fills for root:
// it resolves root against the cache, as offline mode does, and checks every
// module file the resolution read from it. A module an override takes from
// elsewhere is skipped, as download skips it; resolve refuses an override
// that names a remote registry, which offline mode cannot read. When the cache lacks a file the
// resolution needs, the modules missing it are returned with partial set,
// since resolution stopped there; any other resolution failure is err. Bazel
// release notes go to stderr, as download prints them.
func verifyResolvedModules(ctx context.Context, stderr io.Writer, cacheDir string, root *module.File) (statuses []moduleStatus, partial bool, err error) {
	opts, err := resolve.RegistryOptions("cache verify")
	if err != nil {
		return nil, false, err
	}
	opts.Cache = true
	opts.IncludeDev = true
	resolved, err := resolve.Run(ctx, root, opts)
	if miss := (*resolve.CacheMissError)(nil); errors.As(err, &miss) {
		for _, m := range miss.Modules {
			s := moduleStatus{name: m.Name, version: m.Version}
			if miss.File != registry.ModuleBazelFile {
				s.problem = miss.File + " is missing"
			}
			statuses = append(statuses, s)
		}
		return statuses, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	fmt.Fprint(stderr, resolved.BazelNote)

	cache := registry.NewCacheRegistry(cacheDir)
	for _, key := range resolved.RegistryModules() {
		s := moduleStatus{name: key.Name, version: key.Version}
		if content, err := cache.GetModuleBazel(ctx, key.Name, key.Version); err == nil {
			if _, err := module.LoadContent(key.Name, content); err != nil {
				s.problem = "MODULE.bazel does not parse"
			} else {
				s.problem = versionProblem(ctx, cache, key)
				s.cached = s.problem == ""
			}
		}
		statuses = append(statuses, s)
	}
	seen := make(map[string]bool)
	for i := range resolved.Modules {
		name := resolved.Modules[i].Name
		ov, ok := root.VersionOverride(name)
		if !ok || ov.FromDefaultRegistry() || seen[name] {
			continue
		}
		seen[name] = true
		statuses = append(statuses, moduleStatus{name: name, skipped: true, kind: ov.Kind()})
	}
	return statuses, false, nil
}

// versionProblem reports what is wrong with the files next to a cached
// MODULE.bazel: download writes metadata.json for the module and, when the
// registry has one, source.json for the version, and both must be valid JSON.
func versionProblem(ctx context.Context, cache *registry.FileRegistry, key graph.ModuleKey) string {
	if _, err := cache.GetMetadata(ctx, key.Name); err != nil {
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
	source, err := cache.GetSource(ctx, key.Name, key.Version)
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
			fmt.Fprintf(w, "  - %s %s\n", label, cli.Muted("(skipped: "+s.kind+" override)"))
		} else if s.problem != "" {
			fmt.Fprintf(w, "  %s %s %s\n", cli.ErrorIcon(), label, cli.Muted("(incomplete: "+s.problem+")"))
		} else if s.cached {
			fmt.Fprintf(w, "  %s %s\n", cli.SuccessIcon(), label)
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
