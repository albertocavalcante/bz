// Package resolve resolves a MODULE.bazel with go-bzlmod the way bz's
// commands share: registry selection (a file registry, or bz's cache in
// offline mode), the registry HTTP client, the Bazel release whose
// MODULE.tools take part, and diagnostics that name what is missing without
// leaking registry credentials.
package resolve

import (
	"context"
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

	gobzlmod "github.com/albertocavalcante/go-bzlmod"
	"github.com/albertocavalcante/go-bzlmod/bazeltools"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cachepath"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/httpclient"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

// Options says what Run resolves and from where.
type Options struct {
	// Command names the command in offline-mode errors.
	Command string
	// RegistryURL is the registry the caller chose, and ExplicitRegistry
	// whether the user named it: offline mode then refuses it instead of
	// reading bz's cache, whose entries do not record their registry.
	RegistryURL      string
	ExplicitRegistry bool
	// RedirectHelp is the help line for a refused registry redirect, naming
	// where the caller's registry URL is set.
	RedirectHelp string
	IncludeDev   bool
	// BazelVersion is the --bazel-version flag; empty falls back to
	// USE_BAZEL_VERSION, then .bazelversion.
	BazelVersion string
}

// Result is a resolved module graph.
type Result struct {
	*gobzlmod.ResolutionList
	// FromCache reports that bz's cache stood in for the default registry.
	FromCache bool
	// Notes are messages for stderr: an approximated or unknown Bazel release
	// and git or archive overrides bz does not fetch.
	Notes string
}

// Run resolves the MODULE.bazel at f.Path.
func Run(ctx context.Context, f *module.File, opts Options) (*Result, error) {
	reg, err := registry.New(opts.RegistryURL)
	if err != nil {
		return nil, fmt.Errorf("invalid registry: %w", err)
	}
	resolverURL, cacheDir, err := resolverRegistry(opts.Command, opts.ExplicitRegistry, reg, opts.RegistryURL)
	if err != nil {
		return nil, err
	}

	client := registry.NewHTTPClient(opts.RedirectHelp)
	resolveOpts := []gobzlmod.Option{
		gobzlmod.WithHTTPClient(client),
		gobzlmod.WithTimeout(client.Timeout),
		gobzlmod.WithRegistries(resolverURL),
		gobzlmod.WithRegistryTrace(),
		gobzlmod.WithUnfetchedSourceOverrides(),
	}
	if opts.IncludeDev {
		resolveOpts = append(resolveOpts, gobzlmod.WithDevDeps())
	}
	version, bazelNote, err := bazelVersion(opts.BazelVersion, filepath.Dir(f.Path))
	if err != nil {
		return nil, err
	}
	if version != "" {
		resolveOpts = append(resolveOpts, gobzlmod.WithBazelVersion(version))
		if missing := uncachedToolModules(f, cacheDir, version); len(missing) > 0 {
			return nil, fmt.Errorf("offline mode reads the bz cache at %s, which lacks %d of the modules Bazel %s's bazel_tools requires: %s\n"+
				"help: run `bz cache download %s` while online, then retry",
				cacheDir, len(missing), version, strings.Join(missing, ", "), strings.Join(missing, " "))
		}
	}
	// With these options the resolver's only warnings are about unfetched
	// overrides, which unfetchedOverridesNote reports from UnfetchedOverrides.
	list, err := gobzlmod.Resolve(ctx, gobzlmod.FileSource(f.Path), resolveOpts...)
	if err != nil {
		return nil, resolveError(err, f.Path, opts.RegistryURL, resolverURL, cacheDir)
	}
	return &Result{
		ResolutionList: list,
		FromCache:      cacheDir != "",
		Notes:          bazelNote + unfetchedOverridesNote(list.UnfetchedOverrides),
	}, nil
}

// bazelVersion picks the Bazel release whose MODULE.tools dependencies
// (those of the built-in bazel_tools module) take part in selection, in
// the order Bazelisk gives them: --bazel-version, USE_BAZEL_VERSION, then the
// first line of .bazelversion in the workspace (not .bazeliskrc). Without one they are left out; a
// version bz has no MODULE.tools data for gives a note, or an error for the
// flag.
func bazelVersion(flag, workspace string) (version, note string, err error) {
	version, source := flag, "--bazel-version"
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

// resolverRegistry returns the registry URL for the resolver and, when
// the resolver reads bz's cache instead, the cache directory. A file registry
// needs a file:// URL. In offline mode the implicit default registry is
// served from the cache; an explicit remote registry is refused, because
// cache entries do not record which registry they came from.
func resolverRegistry(command string, explicit bool, reg registry.Registry, registryURL string) (resolverURL, cacheDir string, err error) {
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
	if explicit {
		return "", "", cmdutil.CheckRegistryNetwork(command, reg)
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

// resolveError explains a resolution failure. A registry or cache that
// lacks a file names the module and the file; a module file the resolver
// cannot read statically says so; anything else is the resolver's error with
// the registry's credentials and query removed.
func resolveError(err error, modulePath, registryURL, resolverURL, cacheDir string) error {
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

// withoutPath drops the file name from err; the caller names the path.
func withoutPath(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}
