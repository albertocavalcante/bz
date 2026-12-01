package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	gobzlmod "github.com/albertocavalcante/go-bzlmod"
	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cachepath"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/sbom"
)

var (
	sbomFormat            string
	sbomOutput            string
	sbomIncludeTransitive bool
	sbomIncludeDev        bool
)

const (
	sbomFormatSPDX      = "spdx"
	sbomFormatCycloneDX = "cyclonedx"
)

var sbomCmd = &cobra.Command{
	Use:   "sbom",
	Short: "Generate Software Bill of Materials",
	Long: `Generate a Software Bill of Materials (SBOM) for your Bazel module.

The SBOM lists the module versions Bazel's module resolution selects for your
MODULE.bazel (minimal version selection over the registry), with each module's
dependency edges and its download location from the registry's source.json.
Resolution is static: module extensions are not evaluated. Your module's
dev_dependency modules are left out unless --include-dev is set; a plain
bazel build resolves them too. Licenses and copyright are NOASSERTION: bz does
not read them yet.

bz does not fetch git_override or archive_override sources, so their
dependencies are missing; a note on stderr names those modules. In offline
mode the default registry is read from bz's cache (fill it with
bz cache download while online).

Supported formats:
  - spdx (default): SPDX 2.3 JSON format
  - cyclonedx: CycloneDX 1.4 JSON format

Output is sorted and has no random identifiers, so the same bz version,
MODULE.bazel and registry contents give the same bytes. SPDX requires a
creation time: it is SOURCE_DATE_EPOCH when set, otherwise the current time.
CycloneDX output has a timestamp only when SOURCE_DATE_EPOCH is set. --output
replaces a regular file atomically when its directory is writable and writes
other targets, such as /dev/null or a FIFO, in place.

Examples:
  bz sbom
  bz sbom --format=cyclonedx
  bz sbom --output=sbom.json
  SOURCE_DATE_EPOCH=$(git log -1 --format=%ct) bz sbom
  bz sbom --include-transitive=false
  bz sbom --include-dev`,
	RunE:          runSBOM,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configureSBOMCmd() {
	sbomCmd.Flags().StringVar(&sbomFormat, "format", sbomFormatSPDX, "Output format (spdx, cyclonedx)")
	sbomCmd.Flags().StringVar(&sbomOutput, "output", "", "Output file path (default: stdout)")
	sbomCmd.Flags().BoolVar(&sbomIncludeTransitive, "include-transitive", true, "Include transitive dependencies")
	sbomCmd.Flags().BoolVar(&sbomIncludeDev, "include-dev", false, "Include the root module's dev_dependency modules")
	rootCmd.AddCommand(sbomCmd)
}

// resolvedSBOMRegistryURL returns the effective registry URL, respecting
// the global --registry flag / BZ_REGISTRY env var, with a fallback to the
// default Bazel Central Registry.
func resolvedSBOMRegistryURL() string {
	if global := cli.GetRegistry(); global != "" {
		return global
	}
	return registry.DefaultBCR
}

func runSBOM(cmd *cobra.Command, args []string) error {
	if err := cli.CheckCommandAllowed("sbom"); err != nil {
		return err
	}

	// Validate format
	format := strings.ToLower(sbomFormat)
	if format != sbomFormatSPDX && format != sbomFormatCycloneDX {
		return fmt.Errorf("unknown format: %s (valid formats: spdx, cyclonedx)", sbomFormat)
	}

	created, fixedTime, err := sbom.ParseSourceDateEpoch(os.Getenv("SOURCE_DATE_EPOCH"))
	if err != nil {
		return err
	}

	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}

	registryURL := resolvedSBOMRegistryURL()
	reg, err := registry.New(registryURL)
	if err != nil {
		return fmt.Errorf("invalid registry: %w", err)
	}
	resolverURL, cacheDir, err := sbomResolverRegistry(reg, registryURL)
	if err != nil {
		return err
	}

	opts := []gobzlmod.Option{
		gobzlmod.WithRegistries(resolverURL),
		gobzlmod.WithRegistryTrace(),
		gobzlmod.WithUnfetchedSourceOverrides(),
	}
	if sbomIncludeDev {
		opts = append(opts, gobzlmod.WithDevDeps())
	}
	// With these options the resolver's only warnings are about unfetched
	// overrides, which unfetchedOverridesNote reports from UnfetchedOverrides.
	result, err := gobzlmod.Resolve(cmdutil.CommandContext(cmd), gobzlmod.FileSource(f.Path), opts...)
	if err != nil {
		return sbomResolveError(err, f.Path, registryURL, cacheDir)
	}
	graph := sbomGraph(f, result, registryURL, cacheDir != "")
	meta := sbom.Meta{Created: created, ToolVersion: buildInfo().Version}

	var doc any
	switch format {
	case sbomFormatSPDX:
		if !fixedTime {
			meta.Created = time.Now() // SPDX 2.3 requires creationInfo.created
		}
		doc, err = sbom.SPDX(graph, meta)
	case sbomFormatCycloneDX:
		doc, err = sbom.CycloneDX(graph, meta)
	}
	if err != nil {
		return err
	}
	if note := unfetchedOverridesNote(result.UnfetchedOverrides); note != "" {
		fmt.Fprint(cmd.ErrOrStderr(), note)
	}

	if sbomOutput == "" {
		return cmdutil.WriteJSON(cmd.OutOrStdout(), doc)
	}
	var buf bytes.Buffer
	if err := cmdutil.WriteJSON(&buf, doc); err != nil {
		return err
	}
	if err := writeSBOMOutput(sbomOutput, buf.Bytes()); err != nil {
		return fmt.Errorf("cannot write --output %s: %w", sbomOutput, err)
	}
	return nil
}

// writeSBOMOutput replaces a regular file atomically. Other targets are
// written in place because renaming over them would replace them or fail:
// /dev/null, a FIFO, a /dev/fd path, a symlink whose target does not exist
// yet (writing creates the target), and a file in a directory the user
// cannot write, where no temporary file can be created.
func writeSBOMOutput(path string, data []byte) error {
	info, err := os.Stat(path)
	if (err == nil && !info.Mode().IsRegular()) || (errors.Is(err, fs.ErrNotExist) && isSymlink(path)) {
		return writeInPlace(path, data)
	}
	err = module.WriteFileAtomic(path, data)
	if errors.Is(err, fs.ErrPermission) {
		return writeInPlace(path, data)
	}
	return withoutPath(err)
}

func isSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}

func writeInPlace(path string, data []byte) error {
	return withoutPath(os.WriteFile(path, data, 0o644))
}

// withoutPath drops the file name from err, which may name a temporary file;
// the caller reports the --output path.
func withoutPath(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		return linkErr.Err
	}
	return err
}

// collectTransitiveDeps recursively collects all transitive dependencies.
// sbomResolverRegistry returns the registry URL for the resolver and, when
// the resolver reads bz's cache instead, the cache directory. A file registry
// needs a file:// URL. In offline mode the implicit default registry is
// served from the cache; an explicit remote registry is refused, because
// cache entries do not record which registry they came from.
func sbomResolverRegistry(reg registry.Registry, registryURL string) (resolverURL, cacheDir string, err error) {
	if reg.Type() == registry.TypeFile {
		path := strings.TrimPrefix(registryURL, "file://")
		if _, err := os.Stat(path); err != nil {
			return "", "", fmt.Errorf("registry %s: %w", registryURL, withoutPath(err))
		}
		return fileURL(path), "", nil
	}
	offline, err := cli.EffectivelyOffline()
	if err != nil {
		return "", "", err
	}
	if !offline {
		return registryURL, "", nil
	}
	if cli.GetRegistry() != "" {
		return "", "", cmdutil.CheckRegistryNetwork("sbom", reg)
	}
	dir, err := cachepath.Resolve("")
	if err != nil {
		return "", "", err
	}
	if _, err := os.Stat(dir); err != nil {
		return "", "", fmt.Errorf("offline mode reads the bz cache at %s instead of %s, but it cannot be read: %w\n"+
			"help: run `bz cache download` while online, then retry", dir, registryURL, withoutPath(err))
	}
	return fileURL(dir), dir, nil
}

func fileURL(path string) string {
	return (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}).String()
}

// sbomResolveError explains a resolution failure, naming a module the
// registry or the offline cache does not have.
func sbomResolveError(err error, modulePath, registryURL, cacheDir string) error {
	var missing *gobzlmod.RegistryError
	if errors.As(err, &missing) && missing.StatusCode == http.StatusNotFound && missing.ModuleName != "" {
		coordinate := strconv.Quote(missing.ModuleName + "@" + missing.Version)
		if cacheDir != "" {
			return fmt.Errorf("module %s is not in the bz cache at %s, which offline mode reads instead of %s\n"+
				"help: run `bz cache download` while online, then retry", coordinate, cacheDir, registryURL)
		}
		return fmt.Errorf("module %s is not in registry %s\n"+
			"help: check its version in %s, or in the module that requires it", coordinate, bzconfig.RedactURL(registryURL), modulePath)
	}
	return fmt.Errorf("cannot resolve the dependencies in %s: %w", modulePath, err)
}

// sbomGraph turns the resolved module set into the document graph. Without
// --include-transitive only the root's direct dependencies are listed.
func sbomGraph(f *module.File, result *gobzlmod.ResolutionList, registryURL string, fromCache bool) sbom.Graph {
	g := sbom.Graph{Root: sbom.Module{Name: f.Name(), Version: f.Version()}, Transitive: sbomIncludeTransitive}
	for i := range result.Modules {
		m := &result.Modules[i]
		dep := sbom.Module{
			Name:        m.Name,
			Version:     m.Version,
			Registry:    m.Registry,
			DirectDeps:  m.DependencyKeys,
			DepsUnknown: m.DependenciesUnknown,
		}
		if fromCache && dep.Registry != "" {
			dep.Registry = registryURL // the cache stands in for the default registry
		}
		if s := m.Source; s != nil {
			dep.Source = &sbom.Source{Type: s.Type, URL: s.URL, Remote: s.Remote, Commit: s.Commit, Tag: s.Tag, Branch: s.Branch}
		}
		if m.Depth == 1 {
			g.Root.DirectDeps = append(g.Root.DirectDeps, dep.Key())
		}
		if m.Depth == 1 || sbomIncludeTransitive {
			g.Deps = append(g.Deps, dep)
		}
	}
	return g
}

// unfetchedOverridesNote names the git_override and archive_override modules
// that bz does not fetch, so their dependencies are missing.
func unfetchedOverridesNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	count := "1 module uses"
	if len(names) > 1 {
		count = fmt.Sprintf("%d modules use", len(names))
	}
	shown := make([]string, len(names))
	for i, name := range names {
		shown[i] = name
		if coord.ValidateModuleName(name) != nil {
			shown[i] = strconv.Quote(name)
		}
	}
	return fmt.Sprintf("note: %s git_override or archive_override, which bz does not fetch: %s\n"+
		"  their dependencies are missing from this SBOM, and other modules may be listed at lower versions than Bazel selects\n",
		count, strings.Join(shown, ", "))
}
