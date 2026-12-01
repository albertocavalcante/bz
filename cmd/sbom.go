package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	gobzlmod "github.com/albertocavalcante/go-bzlmod"
	"github.com/albertocavalcante/go-bzlmod/bazeltools"
	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cachepath"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/httpclient"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/sbom"
)

var (
	sbomFormat            string
	sbomOutput            string
	sbomIncludeTransitive bool
	sbomIncludeDev        bool
	sbomBazelVersion      string
)

const (
	sbomFormatSPDX      = "spdx"
	sbomFormatCycloneDX = "cyclonedx"
)

var sbomCmd = &cobra.Command{
	Use:   "sbom",
	Short: "Generate Software Bill of Materials",
	Long: `Generate a Software Bill of Materials (SBOM) for your Bazel module.

The SBOM lists the module versions selected for your MODULE.bazel by minimal
version selection over the registry, with each module's dependency edges and
its download location from the registry's source.json. Resolution is static:
module extensions are not evaluated. The modules Bazel's built-in bazel_tools
requires take part only when bz knows the Bazel release (--bazel-version,
USE_BAZEL_VERSION or .bazelversion); without it, some modules may be listed at
lower versions than Bazel selects. Your module's dev_dependency modules are
left out unless --include-dev is set; a plain bazel build resolves them too.
Licenses and copyright are NOASSERTION: bz does not read them yet.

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
  bz sbom --include-dev
  bz sbom --bazel-version=8.4.0`,
	RunE:          runSBOM,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configureSBOMCmd() {
	sbomCmd.Flags().StringVar(&sbomFormat, "format", sbomFormatSPDX, "Output format (spdx, cyclonedx)")
	sbomCmd.Flags().StringVar(&sbomOutput, "output", "", "Output file path (default: stdout)")
	sbomCmd.Flags().BoolVar(&sbomIncludeTransitive, "include-transitive", true, "Include transitive dependencies")
	sbomCmd.Flags().BoolVar(&sbomIncludeDev, "include-dev", false, "Include the root module's dev_dependency modules")
	sbomCmd.Flags().StringVar(&sbomBazelVersion, "bazel-version", "",
		"Bazel release whose built-in module dependencies take part in resolution (default: USE_BAZEL_VERSION, then .bazelversion)")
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

	client := registry.NewHTTPClient("change the registry URL to the redirect target if you trust it: " +
		"--registry, BZ_REGISTRY, or the registry attribute of the override in MODULE.bazel")
	opts := []gobzlmod.Option{
		gobzlmod.WithHTTPClient(client),
		gobzlmod.WithTimeout(client.Timeout),
		gobzlmod.WithRegistries(resolverURL),
		gobzlmod.WithRegistryTrace(),
		gobzlmod.WithUnfetchedSourceOverrides(),
	}
	if sbomIncludeDev {
		opts = append(opts, gobzlmod.WithDevDeps())
	}
	bazelVersion, bazelNote, err := resolveBazelVersion(filepath.Dir(f.Path))
	if err != nil {
		return err
	}
	if bazelVersion != "" {
		opts = append(opts, gobzlmod.WithBazelVersion(bazelVersion))
		if missing := uncachedToolModules(f, cacheDir, bazelVersion); len(missing) > 0 {
			return fmt.Errorf("offline mode reads the bz cache at %s, which lacks %d of the modules Bazel %s's bazel_tools requires: %s\n"+
				"help: run `bz cache download %s` while online, then retry",
				cacheDir, len(missing), bazelVersion, strings.Join(missing, ", "), strings.Join(missing, " "))
		}
	}
	// With these options the resolver's only warnings are about unfetched
	// overrides, which unfetchedOverridesNote reports from UnfetchedOverrides.
	result, err := gobzlmod.Resolve(cmdutil.CommandContext(cmd), gobzlmod.FileSource(f.Path), opts...)
	if err != nil {
		return sbomResolveError(err, f.Path, registryURL, resolverURL, cacheDir)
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
	fmt.Fprint(cmd.ErrOrStderr(), bazelNote+unfetchedOverridesNote(result.UnfetchedOverrides))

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

// resolveBazelVersion picks the Bazel release whose MODULE.tools dependencies
// (those of the built-in bazel_tools module) take part in selection, in
// the order Bazelisk gives them: --bazel-version, USE_BAZEL_VERSION, then the
// first line of .bazelversion in the workspace (not .bazeliskrc). Without one they are left out; a
// version bz has no MODULE.tools data for gives a note, or an error for the
// flag.
func resolveBazelVersion(workspace string) (version, note string, err error) {
	version, source := sbomBazelVersion, "--bazel-version"
	if version == "" {
		version, source = os.Getenv("USE_BAZEL_VERSION"), "USE_BAZEL_VERSION"
	}
	if version == "" {
		data, err := os.ReadFile(filepath.Join(workspace, ".bazelversion"))
		if errors.Is(err, fs.ErrNotExist) {
			return "", "", nil
		}
		if err != nil {
			return "", "", fmt.Errorf("read .bazelversion: %w", err)
		}
		line, _, _ := strings.Cut(string(data), "\n")
		version, source = strings.TrimSpace(line), ".bazelversion"
		if version == "" {
			return "", "", nil
		}
	}
	switch closest := bazeltools.ClosestVersion(version); closest {
	case version:
		return version, "", nil
	case "":
	default:
		return version, fmt.Sprintf("note: %s names Bazel %q; bz has no MODULE.tools data for it and uses the data for %s, "+
			"so bazel_tools' dependencies may differ from what Bazel selects\n", source, version, closest), nil
	}
	known := bazeltools.SupportedVersions()
	problem := fmt.Sprintf("%s names Bazel %q, for which bz has no MODULE.tools data (it has %s to %s)",
		source, version, known[0], known[len(known)-1])
	if source == "--bazel-version" {
		return "", "", fmt.Errorf("%s\nhelp: pass a release such as %s", problem, known[len(known)-1])
	}
	return "", "note: " + problem + "\n" +
		"  bazel_tools' dependencies are left out, so some modules may be listed at lower versions than Bazel selects\n" +
		"  help: pass --bazel-version with a release such as " + known[len(known)-1] + "\n", nil
}

// uncachedToolModules lists, as name@version, the MODULE.tools dependencies
// of a Bazel release that the offline cache lacks, so one error can name
// them all; it is empty when the cache is not in use. A dependency the root
// module overrides is left to the resolver, which knows the version used.
func uncachedToolModules(f *module.File, cacheDir, bazelVersion string) []string {
	if cacheDir == "" {
		return nil
	}
	var missing []string
	for _, dep := range bazeltools.LookupDeps(bazelVersion) {
		if len(f.OverridesFor(dep.Name)) > 0 {
			continue
		}
		file := filepath.Join(cacheDir, filepath.FromSlash(registry.ModuleBazelPath(dep.Name, dep.Version)))
		if _, err := os.Stat(file); err != nil {
			missing = append(missing, dep.Name+"@"+dep.Version)
		}
	}
	return missing
}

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

// sbomResolveError explains a resolution failure. A registry or cache that
// lacks a file names the module and the file; a module file the resolver
// cannot read statically says so; anything else is the resolver's error with
// the registry's credentials and query removed.
func sbomResolveError(err error, modulePath, registryURL, resolverURL, cacheDir string) error {
	shown := displayURL(registryURL)
	var regErr *gobzlmod.RegistryError
	if errors.As(err, &regErr) && regErr.ModuleName != "" {
		coordinate := regErr.ModuleName + "@" + regErr.Version
		file := path.Base(regErr.URL)
		// An override can name another registry; report the one that answered.
		if base, _, found := strings.Cut(regErr.URL, "/"+registry.ModulesDir+"/"); found && base != resolverURL && cacheDir == "" {
			shown = displayURL(base)
		}
		switch {
		case regErr.StatusCode == http.StatusNotFound && cacheDir != "":
			return fmt.Errorf("%s of module %q is not in the bz cache at %s, which offline mode reads instead of %s\n"+
				"help: run `bz cache download %s` while online, then retry", file, coordinate, cacheDir, shown, coordinate)
		case regErr.StatusCode == http.StatusNotFound && file == registry.SourceFile:
			return fmt.Errorf("registry %s has no %s for module %q, so its download location is unknown\n"+
				"help: use a registry with complete entries, or report the missing file to the registry's maintainers",
				shown, file, coordinate)
		case regErr.StatusCode == http.StatusNotFound:
			return fmt.Errorf("module %q is not in registry %s\n"+
				"help: check its version in %s, or in the module that requires it", coordinate, shown, modulePath)
		default:
			return fmt.Errorf("registry %s answered HTTP %d for %s of module %q\n"+
				"help: check the registry URL and your access to it", shown, regErr.StatusCode, file, coordinate)
		}
	}
	cause := resolverCause(err, registryURL)
	if refused := (*httpclient.RefusedRedirect)(nil); errors.As(err, &refused) {
		// A refused redirect explains itself.
		return fmt.Errorf("cannot resolve the dependencies in %s: %s", modulePath, cause)
	}
	// bz follows include() in the root module and in local_path_override
	// targets, so an unsupported include() is in a registry module's file,
	// where Bazel rejects it too (ModuleFileFunction.compute, Bazel 9.3.3).
	if unsupported := (*gobzlmod.UnsupportedInputError)(nil); errors.As(err, &unsupported) && unsupported.Directive == "include" {
		return fmt.Errorf("cannot resolve the dependencies in %s: %s\n"+
			"help: a module from a registry cannot use include(); report it to the module's maintainers or to the registry",
			modulePath, cause)
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return fmt.Errorf("cannot resolve the dependencies in %s: %s\n"+
			"help: bz reads module files without evaluating Starlark; write the arguments of module(), bazel_dep() "+
			"and override calls as literals, in calls at the top level of the file", modulePath, cause)
	}
	return fmt.Errorf("cannot resolve the dependencies in %s: %s\n"+
		"help: check that the registry is reachable; offline, bz reads its cache instead (--offline)",
		modulePath, cause)
}

// resolverCause is the resolver's error text with every URL in display
// form, without credentials, query or fragment, which can carry tokens, and
// without the resolver's repeated "fetch m@v: fetch m@v from <url>" wording.
// httpclient.RedactError would clean only the *url.Error, but the resolver
// also writes request URLs into its own messages. The registry URL is
// replaced exactly first, so its request paths stay readable.
func resolverCause(err error, registryURL string) string {
	cause := strings.ReplaceAll(err.Error(), registryURL, displayURL(registryURL))
	cause = urlInText.ReplaceAllStringFunc(cause, func(match string) string {
		u := strings.TrimRight(match, ":,.;)")
		return displayURL(u) + match[len(u):]
	})
	return repeatedFetch.ReplaceAllString(cause, "fetch $1 from ")
}

var (
	// urlInText runs to whitespace or a quote, '@' included, so url.Parse
	// splits userinfo at the last '@' as it does for requests.
	urlInText     = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s"]+`)
	repeatedFetch = regexp.MustCompile(`fetch (?:source for )?(\S+): fetch \S+ from `)
)

// displayURL returns a URL without credentials, query or fragment. A local
// path or a string that does not parse loses everything from the first '?'
// or '#' and any credentials.
func displayURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		if i := strings.IndexAny(raw, "?#"); i >= 0 {
			raw = raw[:i]
		}
		return bzconfig.RedactURL(raw)
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return u.String()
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
	return fmt.Sprintf("note: %s git_override or archive_override, which bz does not fetch: %s\n"+
		"  their dependencies are missing from this SBOM, and other modules may be listed at lower versions than Bazel selects\n",
		count, strings.Join(names, ", "))
}
