package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/depgraph"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/modulearg"
	"github.com/albertocavalcante/bz/internal/registry"
	bzversion "github.com/albertocavalcante/bz/internal/version"
)

var (
	downloadAll      bool
	downloadJSON     bool
	downloadRegistry string
	downloadCacheDir string
)

var downloadCmd = &cobra.Command{
	Use:   "download [modules...]",
	Short: "Download modules to local cache",
	Long: `Downloads modules and their transitive dependencies to the local cache.

If no modules are specified, downloads all dependencies from MODULE.bazel
in the current directory (or parent directories).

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
	downloadCmd.Flags().BoolVar(&downloadJSON, "json", false, "Output as JSON")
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
	// Overridden lists root dependencies that an override takes from
	// somewhere other than the registry, as "name (kind)". They are neither
	// downloaded nor counted as failures.
	Overridden []string `json:"overridden,omitempty"`
}

//nolint:gocyclo // CLI handler coordinates registry resolution, dependency expansion, and download reporting.
func runDownload(cmd *cobra.Command, args []string) error {
	if err := cli.CheckCommandAllowed("download"); err != nil {
		return err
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

		if !downloadJSON {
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
		// Download specified modules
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
			modulesToDownload = append(modulesToDownload, moduleVersion{name: name, version: version})
		}
	} else {
		// No args - read from MODULE.bazel
		f, err := module.FindAndLoad()
		if err != nil {
			return fmt.Errorf("failed to load MODULE.bazel: %w", err)
		}

		for _, dep := range f.Deps {
			name := dep.Name.String()
			version := dep.Version.String()
			ov, hasOverride := f.VersionOverride(name)
			if !hasOverride && version == "" {
				if all := f.OverridesFor(name); len(all) > 0 {
					ov, hasOverride = all[0], true
				}
			}
			if hasOverride {
				if skip := downloadSkipReason(ov, version); skip != "" {
					overridden = append(overridden, fmt.Sprintf("%s (%s)", name, ov.Kind()))
					if !downloadJSON {
						fmt.Fprintf(out, "Skipping %s: overridden (%s) at %s; %s\n", name, ov.Kind(), ov.Location(filepath.Base(f.Path)), skip)
					}
					continue
				}
				version = ov.ResolvedVersion(version)
			}
			modulesToDownload = append(modulesToDownload, moduleVersion{name: name, version: version})
		}

		if len(modulesToDownload) == 0 {
			if downloadJSON {
				return printDownloadJSON(out, downloadResult{Modules: []string{}, CacheDir: cacheDir, Overridden: overridden})
			}
			if len(overridden) > 0 {
				what := fmt.Sprintf("all %d dependencies are", len(overridden))
				if len(overridden) == 1 {
					what = "the only dependency is"
				}
				fmt.Fprintf(out, "Nothing to download: %s overridden\n", what)
				return nil
			}
			fmt.Fprintln(out, "No dependencies found in MODULE.bazel")
			return nil
		}
	}

	if !downloadAll {
		if err := cmdutil.CheckRegistryNetwork("cache download", reg); err != nil {
			return err
		}
		modulesToDownload = resolveTransitiveDeps(ctx, reg, modulesToDownload)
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
			if !downloadJSON {
				fmt.Fprintf(out, "  %s %s: %v\n", errorIcon(), label, err)
			}
		} else {
			result.Downloaded++
			result.Modules = append(result.Modules, fmt.Sprintf("%s@%s", mv.name, mv.version))
			if !downloadJSON {
				fmt.Fprintf(out, "  %s Downloaded %s@%s\n", successIcon(), mv.name, mv.version)
			}
		}
	}

	if downloadJSON {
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

// downloadSkipReason returns why a root dependency with an override is not
// downloaded, or "" when it is. A dependency without a version has nothing to
// fetch. One whose override names its own registry cannot be fetched from bz's
// registry. Otherwise it is downloaded at the version Bazel selects, which is
// what cache verify checks too.
func downloadSkipReason(ov module.Override, version string) string {
	switch {
	case version == "":
		return "it has no bazel_dep version and the override supplies the module"
	case ov.Registry != "":
		return "the override names its own registry, which bz does not query"
	}
	return ""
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

// resolveTransitiveDeps resolves all transitive dependencies for the given modules.
func resolveTransitiveDeps(ctx context.Context, reg registry.Registry, initial []moduleVersion) []moduleVersion {
	refs := make([]depgraph.ModuleRef, 0, len(initial))
	for _, mv := range initial {
		refs = append(refs, depgraph.ModuleRef{Name: mv.name, Version: mv.version})
	}

	resolved := depgraph.ResolveTransitive(ctx, reg, refs)
	result := make([]moduleVersion, 0, len(resolved))
	for _, ref := range resolved {
		result = append(result, moduleVersion{name: ref.Name, version: ref.Version})
	}

	return result
}

// downloadModule downloads a single module to the cache.
// Name and version may come from the registry or a MODULE.bazel, so they are
// validated before any filesystem access, and every write goes through an
// os.Root opened on the cache's modules directory.
func downloadModule(ctx context.Context, reg registry.Registry, cacheDir, name, version string) error {
	if err := coord.Validate(name, version); err != nil {
		return err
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

	// Create module directory structure (paths relative to modulesDir)
	moduleDir := name
	versionDir := filepath.Join(name, version)
	if err := root.MkdirAll(versionDir, 0o755); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}

	// Download metadata.json
	meta, err := reg.GetMetadata(ctx, name)
	if err != nil {
		return fmt.Errorf("get metadata: %w", err)
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}
	if err := root.WriteFile(filepath.Join(moduleDir, "metadata.json"), metaBytes, 0o644); err != nil {
		return fmt.Errorf("write metadata: %w", err)
	}

	// Download MODULE.bazel
	moduleBazel, err := reg.GetModuleBazel(ctx, name, version)
	if err != nil {
		return fmt.Errorf("get MODULE.bazel: %w", err)
	}
	if err := root.WriteFile(filepath.Join(versionDir, "MODULE.bazel"), moduleBazel, 0o644); err != nil {
		return fmt.Errorf("write MODULE.bazel: %w", err)
	}

	// source.json is optional: only "not found" may be skipped.
	if sourceReg, ok := reg.(registry.SourceGetter); ok {
		sourceJSON, err := sourceReg.GetSource(ctx, name, version)
		switch {
		case err == nil:
			if err := root.WriteFile(filepath.Join(versionDir, "source.json"), sourceJSON, 0o644); err != nil {
				return fmt.Errorf("write source.json: %w", err)
			}
		case errors.Is(err, registry.ErrVersionNotFound), errors.Is(err, registry.ErrModuleNotFound):
		default:
			return fmt.Errorf("get source.json: %w", err)
		}
	}

	return nil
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
