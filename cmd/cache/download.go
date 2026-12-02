package cache

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/go-bzlmod/graph"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/modulearg"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/resolve"
	bzversion "github.com/albertocavalcante/bz/internal/version"
)

var (
	downloadAll      bool
	downloadFormat   string
	downloadRegistry string
	downloadCacheDir string
)

var downloadCmd = &cobra.Command{
	Use:   "download [modules...]",
	Args:  cmdutil.Names("module"),
	Short: "Download modules to local cache",
	Long: `Downloads modules and their transitive dependencies to the local cache.

If no modules are specified, resolves MODULE.bazel in the current directory
(or a parent) as bz mod graph does and downloads every module file that
resolution reads from the registry: what offline graph, why and sbom read.
Your module's dev_dependency modules are included, and so are the modules
Bazel's built-in bazel_tools requires when bz knows the Bazel release
(USE_BAZEL_VERSION or .bazelversion). A module an override takes from
elsewhere is skipped.

Each named module is resolved as a project that depends on it alone would
resolve it, and every module file that reads from the registry is
downloaded; its own overrides and dev dependencies do not apply, as in Bazel.
A module named without a version is taken at its newest version that is not
yanked.

Use --all to download ALL modules from the registry (warning: this can be very large).

Examples:
  bz cache download                    # Cache all deps from MODULE.bazel
  bz cache download rules_go gazelle   # Cache specific modules
  bz cache download rules_go@0.50.1    # Cache specific version
  bz cache download --all              # Cache ALL modules from registry (large!)`,
	RunE:          runDownload,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configureDownloadCmd() {
	downloadCmd.Flags().BoolVar(&downloadAll, "all", false, "Download ALL modules from registry (warning: large)")
	cmdutil.AddFormatFlag(downloadCmd, &downloadFormat)
	downloadCmd.Flags().StringVar(&downloadRegistry, "registry", "", "Registry URL to download from")
	downloadCmd.Flags().StringVar(&downloadCacheDir, "cache-dir", "", "Cache directory (default: ~/.cache/bz)")
	Cmd.AddCommand(downloadCmd)
}

// downloadResult holds the result of a download operation for JSON output.
type downloadResult struct {
	Downloaded int      `json:"downloaded"`
	Failed     int      `json:"failed"`
	Modules    []string `json:"modules"`
	Errors     []string `json:"errors,omitempty"`
	CacheDir   string   `json:"cache_dir"`
	// Overridden lists, as "name (kind)", the resolved modules that an
	// override takes from somewhere other than the registry downloaded from.
	// They are neither downloaded nor counted as failures.
	Overridden []string `json:"overridden,omitempty"`
}

//nolint:gocyclo // CLI handler coordinates registry resolution, dependency expansion, and download reporting.
func runDownload(cmd *cobra.Command, args []string) error {
	if err := cli.CheckCommandAllowed("download"); err != nil {
		return err
	}

	if downloadAll && len(args) > 0 {
		quoted := make([]string, len(args))
		for i, a := range args {
			quoted[i] = fmt.Sprintf("%q", a)
		}
		return fmt.Errorf("--all downloads every module in the registry, so it takes no module arguments (got %s)\nhelp: drop --all to download only these modules", strings.Join(quoted, ", "))
	}

	ctx := cmdutil.CommandContext(cmd)

	out := cmd.OutOrStdout()

	cacheDir, err := resolveCacheDir(downloadCacheDir)
	if err != nil {
		return err
	}

	registryURL := downloadRegistry
	if cmd.Flags().Changed("registry") {
		normalized, err := bzconfig.NormalizeRegistry("flag --registry", registryURL)
		if err != nil {
			return err
		}
		registryURL = normalized
	}
	if registryURL == "" {
		registryURL = cli.GetRegistry()
	}
	if registryURL == "" {
		registryURL = registry.DefaultBCR
	}

	// Create registry client
	reg, err := registry.New(registryURL)
	if err != nil {
		return err
	}

	// Determine what modules to download
	var modulesToDownload []moduleVersion
	var overridden []string

	if downloadAll {
		if err := cmdutil.CheckRegistryNetwork("cache download", reg); err != nil {
			return err
		}
		// Download all modules from registry
		modules, err := reg.ListModules(ctx)
		if err != nil {
			return fmt.Errorf("failed to list modules from registry: %w", err)
		}

		if downloadFormat != cmdutil.FormatJSON {
			fmt.Fprintf(out, "Downloading ALL %d modules from registry (this may take a while)...\n\n", len(modules))
		}

		for _, name := range modules {
			// Listed names are registry data; report invalid ones as failures
			// instead of skipping them silently.
			if err := coord.ValidateModuleName(name); err != nil {
				modulesToDownload = append(modulesToDownload, moduleVersion{name: name, err: err})
				continue
			}
			meta, err := reg.GetMetadata(ctx, name)
			if err != nil {
				modulesToDownload = append(modulesToDownload, moduleVersion{name: name, err: fmt.Errorf("get metadata: %w", err)})
				continue
			}
			// Download all versions
			for _, version := range meta.Versions {
				modulesToDownload = append(modulesToDownload, moduleVersion{name: name, version: version})
			}
		}
	} else if len(args) > 0 {
		// What a project that depends on these modules reads from the
		// registry.
		var requested []graph.ModuleKey
		for _, arg := range args {
			name, version, err := modulearg.ParseStrict(arg, false)
			if err != nil {
				return err
			}
			if version == "" {
				if err := cmdutil.CheckRegistryNetwork("cache download", reg); err != nil {
					return err
				}
				// No version specified, get latest
				meta, err := reg.GetMetadata(ctx, name)
				if err != nil {
					return fmt.Errorf("failed to get metadata for %s: %w", name, err)
				}
				version = bzversion.Latest(meta.Versions, meta.YankedVersions)
				if version == "" {
					return fmt.Errorf("no available versions for %s", name)
				}
			}
			// Bazel reads a version from the registry by its normalized form.
			requested = append(requested, graph.ModuleKey{Name: name, Version: registry.NormalizeVersion(version)})
		}
		if err := cmdutil.CheckRegistryNetwork("cache download", reg); err != nil {
			return err
		}
		// Each module resolves on its own, as in a project that depends on
		// it alone, so two that need different compatibility levels of a
		// module are both cached; every resolution runs before any download.
		var keys []graph.ModuleKey
		for _, m := range requested {
			resolved, err := resolve.RunModule(ctx, m, downloadResolveOptions(cmd, registryURL))
			if err != nil {
				return err
			}
			keys = append(keys, resolved.RegistryModules()...)
		}
		slices.SortFunc(keys, func(a, b graph.ModuleKey) int {
			return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Version, b.Version))
		})
		for _, key := range slices.Compact(keys) {
			modulesToDownload = append(modulesToDownload, moduleVersion{name: key.Name, version: key.Version})
		}
	} else {
		// No args: every module file an offline resolution of MODULE.bazel
		// reads from this registry.
		f, err := module.FindAndLoad()
		if err != nil {
			return fmt.Errorf("failed to load MODULE.bazel: %w", err)
		}
		if err := cmdutil.CheckRegistryNetwork("cache download", reg); err != nil {
			return err
		}
		opts := downloadResolveOptions(cmd, registryURL)
		opts.IncludeDev = true
		resolved, err := resolve.Run(ctx, f, opts)
		if err != nil {
			return err
		}
		fmt.Fprint(cmd.ErrOrStderr(), resolved.BazelNote)
		for _, key := range resolved.RegistryModules() {
			modulesToDownload = append(modulesToDownload, moduleVersion{name: key.Name, version: key.Version})
		}
		seen := make(map[string]bool)
		for i := range resolved.Modules {
			name := resolved.Modules[i].Name
			ov, ok := f.VersionOverride(name)
			if !ok || ov.FromDefaultRegistry() || seen[name] {
				continue
			}
			seen[name] = true
			overridden = append(overridden, fmt.Sprintf("%s (%s)", name, ov.Kind()))
			if downloadFormat != cmdutil.FormatJSON {
				fmt.Fprintf(out, "Skipping %s: overridden (%s) at %s; %s\n", name, ov.Kind(), ov.Location(filepath.Base(f.Path)), downloadSkipReason(ov))
			}
		}

		if len(modulesToDownload) == 0 {
			if downloadFormat == cmdutil.FormatJSON {
				return printDownloadJSON(out, downloadResult{Modules: []string{}, CacheDir: cacheDir, Overridden: overridden})
			}
			if len(overridden) > 0 {
				what := fmt.Sprintf("all %d modules are", len(overridden))
				if len(overridden) == 1 {
					what = "the only module is"
				}
				fmt.Fprintf(out, "Nothing to download: %s overridden\n", what)
				return nil
			}
			fmt.Fprintln(out, "No dependencies found in MODULE.bazel")
			return nil
		}
	}

	// Download modules
	result := downloadResult{
		Modules:    []string{},
		CacheDir:   cacheDir,
		Overridden: overridden,
	}

	for _, mv := range modulesToDownload {
		err := mv.err
		if err == nil {
			err = downloadModule(ctx, reg, cacheDir, mv.name, mv.version)
		}
		if err != nil {
			result.Failed++
			label := mv.label()
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", label, err))
			if downloadFormat != cmdutil.FormatJSON {
				fmt.Fprintf(out, "  %s %s: %v\n", errorIcon(), label, err)
			}
		} else {
			result.Downloaded++
			result.Modules = append(result.Modules, fmt.Sprintf("%s@%s", mv.name, mv.version))
			if downloadFormat != cmdutil.FormatJSON {
				fmt.Fprintf(out, "  %s Downloaded %s@%s\n", successIcon(), mv.name, mv.version)
			}
		}
	}

	if downloadFormat == cmdutil.FormatJSON {
		if err := printDownloadJSON(out, result); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(out, "\nDownloaded %d module(s) to %s\n", result.Downloaded, cacheDir)
	}
	if result.Failed > 0 {
		err := fmt.Errorf("%d of %d module(s) failed to download", result.Failed, len(modulesToDownload))
		fmt.Fprintln(cmd.ErrOrStderr(), err)
		return cmdutil.AlreadyReported(err)
	}

	return nil
}

// downloadSkipReason says why the cache does not get a module with this
// override.
func downloadSkipReason(ov module.Override) string {
	if ov.Registry != "" {
		return "the override names another registry, and the cache holds only the modules of the one it downloads from"
	}
	return "its source does not come from a registry"
}

// moduleVersion represents a module name and version pair.
type moduleVersion struct {
	name    string
	version string
	err     error // set when the coordinate was rejected before download
}

// label renders the coordinate for messages. Invalid coordinates are quoted
// so registry-supplied text cannot inject control characters.
func (mv moduleVersion) label() string {
	if mv.version == "" && coord.ValidateModuleName(mv.name) == nil {
		return mv.name
	}
	if coord.Validate(mv.name, mv.version) == nil {
		return mv.name + "@" + mv.version
	}
	return fmt.Sprintf("%q@%q", mv.name, mv.version)
}

// downloadResolveOptions says where download resolves from.
func downloadResolveOptions(cmd *cobra.Command, registryURL string) resolve.Options {
	return resolve.Options{
		Command:          "cache download",
		RegistryURL:      registryURL,
		ExplicitRegistry: cmd.Flags().Changed("registry") || cli.GetRegistry() != "",
		RedirectHelp: "change the registry URL to the redirect target if you trust it: " +
			"--registry, BZ_REGISTRY, or the registry attribute of the override in MODULE.bazel",
	}
}

// downloadModule downloads a single module version to the cache. Name and
// version may come from the registry or a MODULE.bazel, so they are validated
// before any filesystem access, and every write goes through an os.Root opened
// on the cache's modules directory. All files are fetched and checked before
// the first write, so a module that cannot be fetched leaves nothing behind.
func downloadModule(ctx context.Context, reg registry.Registry, cacheDir, name, version string) error {
	if err := coord.Validate(name, version); err != nil {
		return err
	}
	// The registry and the cache are laid out by the normalized version.
	version = registry.NormalizeVersion(version)

	var files moduleFiles
	meta, err := reg.GetMetadata(ctx, name)
	if err != nil {
		return fmt.Errorf("get metadata: %w", err)
	}
	if files.metadata, err = json.MarshalIndent(meta, "", "  "); err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}
	if files.moduleBazel, err = reg.GetModuleBazel(ctx, name, version); err != nil {
		return fmt.Errorf("get MODULE.bazel: %w", err)
	}

	// source.json is optional: only "not found" may be skipped.
	if sourceReg, ok := reg.(registry.SourceGetter); ok {
		sourceJSON, err := sourceReg.GetSource(ctx, name, version)
		switch {
		case err == nil:
			if !json.Valid(sourceJSON) {
				return errors.New("get source.json: the registry returned invalid JSON")
			}
			files.source = sourceJSON
		case errors.Is(err, registry.ErrVersionNotFound), errors.Is(err, registry.ErrModuleNotFound):
		default:
			return fmt.Errorf("get source.json: %w", err)
		}
	}

	modulesDir := filepath.Join(cacheDir, "modules")
	if err := os.MkdirAll(modulesDir, 0o755); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}
	root, err := os.OpenRoot(modulesDir)
	if err != nil {
		return fmt.Errorf("open cache directory: %w", err)
	}
	defer root.Close()
	return publishModule(root, name, version, files, writeFileAtomic)
}

func printDownloadJSON(w io.Writer, result downloadResult) error {
	return cmdutil.WriteJSON(w, result)
}

// successIcon returns a checkmark character.
func successIcon() string {
	return "\u2713"
}

// errorIcon returns an X character.
func errorIcon() string {
	return "\u2717"
}
