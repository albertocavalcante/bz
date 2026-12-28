// Package resolve resolves a MODULE.bazel with go-bzlmod the way bz's
// commands share: registry selection (a file registry, or bz's cache in
// offline mode), the registry HTTP client, the Bazel release whose
// MODULE.tools take part, and diagnostics that name what is missing without
// leaking registry credentials.
package resolve

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	gobzlmod "github.com/albertocavalcante/go-bzlmod"
	"github.com/albertocavalcante/go-bzlmod/bazeltools"
	"github.com/albertocavalcante/go-bzlmod/graph"

	"github.com/albertocavalcante/bz/internal/bazelpin"
	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/httpclient"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
)

// Options says what Run resolves and from where.
type Options struct {
	// Command names the command in offline-mode errors.
	Command string
	// RegistryURL is the registry the caller chose and RegistrySource the
	// layer that set it. ExplicitRegistry says whether the user named it:
	// offline mode then refuses it instead of reading bz's cache, whose
	// entries do not record their registry.
	RegistryURL      string
	RegistrySource   bzconfig.Source
	ExplicitRegistry bool
	// RedirectHelp is the help line for a refused registry redirect, naming
	// where the caller's registry URL is set.
	RedirectHelp string
	IncludeDev   bool
	// Cache resolves against bz's cache whatever the network mode, the way
	// offline mode serves the default registry, and does not refuse an
	// explicit registry: bz cache verify checks the cache itself, whose
	// entries do not record their registry. A cache directory that does not
	// exist yet is an empty cache. It never reads the network: an override
	// that names a remote registry is refused, online too, because offline
	// mode cannot read that registry and the cache does not hold it.
	Cache bool
	// BazelVersion is the value of the command's BazelVersionFlag; empty
	// falls back to the version Bazelisk selects (USE_BAZEL_VERSION, then
	// .bazeliskrc, then .bazelversion). BazelVersionFlag
	// names that flag in notes and errors, and is empty for a command
	// without one.
	BazelVersion     string
	BazelVersionFlag string
	// Yanked says what to do about a selected version its registry yanked
	// that AllowedYankedVersions (see ParseAllowedYankedVersions) does not
	// allow; an allowed one is marked YankAllowed in the result.
	// AllowYankedFlag names the command's flag in the YankedFail error.
	Yanked                YankedPolicy
	AllowedYankedVersions []string
	AllowYankedFlag       string
}

// YankedPolicy is what Run does about selected yanked versions.
type YankedPolicy int

const (
	// YankedUnchecked reads no registry metadata.
	YankedUnchecked YankedPolicy = iota
	// YankedNoted reads it and leaves the versions to Result.YankedNote.
	YankedNoted
	// YankedFail fails resolution on them, as Bazel does.
	YankedFail
)

// Result is a resolved module graph.
type Result struct {
	*gobzlmod.ResolutionList
	// FromCache reports that bz's cache stood in for the default registry.
	FromCache bool
	// BazelNote is a message for stderr about an approximated or unknown
	// Bazel release; empty when there is nothing to say.
	BazelNote string
	// resolverURL is the registry URL the resolver read from.
	resolverURL string
}

// RegistryModules lists, by name and version, the modules whose MODULE.bazel
// the resolver read from the registry it was given: every version discovery
// visited, not only the selected ones, so what an offline resolution of the
// same MODULE.bazel reads from bz's cache. Files read from a registry an
// override names are left out.
func (r *Result) RegistryModules() []graph.ModuleKey {
	prefix := strings.TrimSuffix(r.resolverURL, "/") + "/" + registry.ModulesDir + "/"
	var keys []graph.ModuleKey
	for traced, hash := range r.RegistryFileHashes {
		rest, ok := strings.CutPrefix(traced, prefix)
		if !ok || hash == nil {
			continue
		}
		name, rest, _ := strings.Cut(rest, "/")
		version, file, _ := strings.Cut(rest, "/")
		if file == registry.ModuleBazelFile {
			keys = append(keys, graph.ModuleKey{Name: name, Version: version})
		}
	}
	slices.SortFunc(keys, func(a, b graph.ModuleKey) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Version, b.Version))
	})
	return keys
}

// CacheMissError reports module files that bz's cache lacks: the resolver
// stops at the first one it needs, and the tool modules of a Bazel release
// are checked all at once.
type CacheMissError struct {
	// Modules are the modules, by name and the version the cache is laid out
	// by, whose File the cache lacks.
	Modules []graph.ModuleKey
	// File is the registry file that is missing, such as MODULE.bazel.
	File string
	msg  string
}

func (e *CacheMissError) Error() string { return e.msg }

// Run resolves the MODULE.bazel at f.Path.
func Run(ctx context.Context, f *module.File, opts Options) (*Result, error) {
	resolverURL, cacheDir, resolveOpts, err := baseOptions(opts)
	if err != nil {
		return nil, err
	}
	if err := offlineOverrideRegistry(opts, f); err != nil {
		return nil, err
	}
	if opts.IncludeDev {
		resolveOpts = append(resolveOpts, gobzlmod.WithDevDeps())
	}
	if opts.Yanked != YankedUnchecked {
		behavior := gobzlmod.YankedVersionAllow
		if opts.Yanked == YankedFail {
			behavior = gobzlmod.YankedVersionError
		}
		resolveOpts = append(resolveOpts, gobzlmod.WithYankedCheck(true), gobzlmod.WithYankedBehavior(behavior),
			gobzlmod.WithAllowedYankedVersions(opts.AllowedYankedVersions...))
	}
	if err := versionlessDep(f, opts.IncludeDev); err != nil {
		return nil, err
	}
	version, bazelNote, err := bazelVersion(opts.BazelVersion, opts.BazelVersionFlag, filepath.Dir(f.Path))
	if err != nil {
		return nil, err
	}
	if version != "" {
		resolveOpts = append(resolveOpts, gobzlmod.WithBazelVersion(version))
		if missing := uncachedToolModules(f, cacheDir, version); len(missing) > 0 {
			coords := make([]string, len(missing))
			for i, m := range missing {
				coords[i] = m.Name + "@" + m.Version
			}
			return nil, &CacheMissError{Modules: missing, File: registry.ModuleBazelFile, msg: fmt.Sprintf(
				"%s the bz cache at %s, which lacks %d of the modules Bazel %s's bazel_tools requires: %s\n"+
					"help: run `bz cache download %s` while online, then retry",
				cacheReader(opts), cacheDir, len(missing), version, strings.Join(coords, ", "), strings.Join(coords, " "))}
		}
	}
	// With these options the resolver's warnings are about unfetched
	// overrides and unreadable metadata, which callers report from
	// UnfetchedOverrides and YankedNote.
	list, err := gobzlmod.Resolve(ctx, gobzlmod.FileSource(f.Path), resolveOpts...)
	if err != nil {
		if yanked := (*gobzlmod.YankedVersionsError)(nil); errors.As(err, &yanked) {
			return nil, yankedError(yanked, opts.AllowYankedFlag)
		}
		return nil, resolveError(err, f, f.Path, opts, resolverURL, cacheDir)
	}
	return &Result{
		ResolutionList: list,
		FromCache:      cacheDir != "",
		BazelNote:      bazelNote,
		resolverURL:    resolverURL,
	}, nil
}

// RunModule resolves a module, given as name and version, as the only
// dependency of a module that declares nothing else: the way a project that
// depends on it resolves, so its own overrides and dev dependencies do not
// apply, as Bazel ignores them in non-root modules. No Bazel release takes
// part. Of opts, only the registry fields are used.
func RunModule(ctx context.Context, m graph.ModuleKey, opts Options) (*Result, error) {
	resolverURL, cacheDir, resolveOpts, err := baseOptions(opts)
	if err != nil {
		return nil, err
	}
	root := fmt.Sprintf("module(name = \"bz_requested_module\")\nbazel_dep(name = %q, version = %q)\n", m.Name, m.Version)
	list, err := gobzlmod.Resolve(ctx, gobzlmod.ContentSource(root), resolveOpts...)
	if err != nil {
		return nil, resolveError(err, nil, "the requested module "+m.Name+"@"+m.Version, opts, resolverURL, cacheDir)
	}
	return &Result{ResolutionList: list, FromCache: cacheDir != "", resolverURL: resolverURL}, nil
}

// RegistryOptions returns the options for command that name the effective
// registry, its source and the redirect help; the caller sets the rest.
func RegistryOptions(command string) (Options, error) {
	url, src, err := cli.Registry()
	if err != nil {
		return Options{}, err
	}
	return Options{
		Command:          command,
		RegistryURL:      url,
		RegistrySource:   src,
		ExplicitRegistry: cli.ExplicitRegistry(url, src),
		RedirectHelp:     cli.RedirectHelp(src),
	}, nil
}

// baseOptions picks the registry the resolver reads, which in offline mode
// can be bz's cache, and the go-bzlmod options every resolution shares.
func baseOptions(opts Options) (resolverURL, cacheDir string, resolveOpts []gobzlmod.Option, err error) {
	reg, err := registry.New(opts.RegistryURL)
	if err != nil {
		return "", "", nil, fmt.Errorf("invalid registry: %w", err)
	}
	resolverURL, cacheDir, err = resolverRegistry(opts, reg)
	if err != nil {
		return "", "", nil, err
	}
	client := registry.NewHTTPClient(opts.RedirectHelp)
	return resolverURL, cacheDir, []gobzlmod.Option{
		gobzlmod.WithHTTPClient(client),
		gobzlmod.WithTimeout(client.Timeout),
		gobzlmod.WithRegistries(resolverURL),
		gobzlmod.WithRegistryTrace(),
		gobzlmod.WithUnfetchedSourceOverrides(),
	}, nil
}

// bazelVersion picks the Bazel release whose MODULE.tools dependencies
// (those of the built-in bazel_tools module) take part in selection: the
// caller's flag (flag, named flagName), else the version Bazelisk selects in
// the workspace (bazelpin.Read), which unlike earlier releases includes
// .bazeliskrc files. Without one they are left out; a version bz
// has no MODULE.tools data for gives a note, or an error for the flag.
func bazelVersion(flag, flagName, workspace string) (version, note string, err error) {
	version, source := flag, flagName
	if version == "" {
		pin, err := bazelpin.Read(workspace)
		if err != nil {
			return "", "", fmt.Errorf("read the Bazel version: %w", err)
		}
		if pin.Version == "" {
			return "", "", nil
		}
		version, source = pin.Version, pin.Source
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
	latest := known[len(known)-1]
	problem := fmt.Sprintf("%s names Bazel %q, for which bz has no MODULE.tools data (it has %s to %s)",
		source, version, known[0], latest)
	if flag != "" {
		return "", "", fmt.Errorf("%s\nhelp: pass a release such as %s", problem, latest)
	}
	help := "set USE_BAZEL_VERSION, the one in .bazeliskrc, or .bazelversion to a release such as " + latest
	if flagName != "" {
		help = "pass " + flagName + " with a release such as " + latest
	}
	return "", "note: " + problem + "\n" +
		"  bazel_tools' dependencies are left out, so some modules may be listed at lower versions than Bazel selects\n" +
		"  help: " + help + "\n", nil
}

// versionlessDep refuses a root bazel_dep without a version that would be
// looked up in a registry. Only a git, archive or local_path override, or a
// single_version_override that sets a version, gives such a dependency one
// (Discovery.applyOverrides, Bazel 9.3.3); otherwise Bazel asks the registry
// for an empty version and fails. A computed version, on the bazel_dep or
// its single_version_override, is left to the resolver, which says it
// cannot read it. A dependency on the root module's own name is the root,
// and a dev dependency counts only when dev dependencies are resolved.
func versionlessDep(f *module.File, includeDev bool) error {
	for _, dep := range f.UniqueDeps() {
		name := dep.Name.String()
		if dep.VersionArg.Value != "" || f.ComputedVersion(dep) || f.ComputedOverrideVersion(name) ||
			name == f.Name() || (dep.DevDependency && !includeDev) {
			continue
		}
		versioned := false
		for _, ov := range f.OverridesFor(name) {
			if ov.Type != module.OverrideMultipleVersion && (ov.Type != module.OverrideSingleVersion || ov.Pins) {
				versioned = true
			}
		}
		if versioned {
			continue
		}
		// Bazel's own wording (ModuleFileFunction.getModuleFile, Bazel 9.3.3).
		at := f.OriginOf(dep)
		return fmt.Errorf("%s:%d:%d: bad bazel_dep on module '%s' with no version. "+
			"Did you forget to specify a version, or a non-registry override?\n"+
			"help: add a version, or override the module with git_override, archive_override, local_path_override "+
			"or a single_version_override that sets version", at.File, at.Pos.Start.Line, at.Pos.Start.Column, name)
	}
	return nil
}

// uncachedToolModules lists the MODULE.tools dependencies of a Bazel release
// that the offline cache lacks, so one error can name them all; it is empty
// when the cache is not in use. A dependency the root module overrides is
// left to the resolver, which knows the version used.
func uncachedToolModules(f *module.File, cacheDir, bazelVersion string) []graph.ModuleKey {
	if cacheDir == "" {
		return nil
	}
	var missing []graph.ModuleKey
	for _, dep := range bazeltools.LookupDeps(bazelVersion) {
		if len(f.OverridesFor(dep.Name)) > 0 {
			continue
		}
		file := filepath.Join(cacheDir, filepath.FromSlash(registry.ModuleBazelPath(dep.Name, dep.Version)))
		if _, err := os.Stat(file); err != nil {
			missing = append(missing, graph.ModuleKey{Name: dep.Name, Version: registry.NormalizeVersion(dep.Version)})
		}
	}
	slices.SortFunc(missing, func(a, b graph.ModuleKey) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Version, b.Version))
	})
	return missing
}

// cacheReader names what reads bz's cache, for messages: offline mode, or
// a command that checks the cache itself.
func cacheReader(opts Options) string {
	if opts.Cache {
		return "bz " + opts.Command + " reads"
	}
	return "offline mode reads"
}

// resolverRegistry returns the registry URL for the resolver and, when
// the resolver reads bz's cache instead, the cache directory. A file registry
// needs a file:// URL. In offline mode the implicit default registry is
// served from the cache; an explicit remote registry is refused, because
// cache entries do not record which registry they came from.
func resolverRegistry(opts Options, reg registry.Registry) (resolverURL, cacheDir string, err error) {
	registryURL := opts.RegistryURL
	if opts.Cache {
		return cacheRegistry(opts)
	}
	if file, ok := reg.(*registry.FileRegistry); ok {
		// registry.New parsed the URL: localhost, percent-escapes and, on
		// Windows, a UNC host are already resolved to a path.
		path := file.Root()
		if _, err := os.Stat(path); err != nil {
			return "", "", fmt.Errorf("registry %s: %w", httpclient.DisplayURL(registryURL), withoutPath(err))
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
	if opts.ExplicitRegistry {
		err := cli.CheckOfflineAllowed(opts.Command)
		if offline := (*cli.OfflineModeError)(nil); errors.As(err, &offline) {
			offline.RegistryNote = fmt.Sprintf("the registry %s is set by %s, and the bz cache does not record which registry its entries came from",
				httpclient.DisplayURL(registryURL), opts.RegistrySource)
		}
		return "", "", err
	}
	return cacheRegistry(opts)
}

// cacheRegistry returns the resolver URL of bz's cache and its directory.
// Offline mode needs the directory to exist; opts.Cache takes a missing one
// as an empty cache, so the first module the resolver needs is reported
// missing.
func cacheRegistry(opts Options) (resolverURL, cacheDir string, err error) {
	dir, _, err := cli.CacheDir()
	if err != nil {
		return "", "", err
	}
	if _, err := os.Stat(dir); err != nil && (!opts.Cache || !errors.Is(err, fs.ErrNotExist)) {
		what := "instead of " + httpclient.DisplayURL(opts.RegistryURL)
		if opts.Cache {
			what = "to check it"
		}
		return "", "", fmt.Errorf("%s the bz cache at %s %s, but it cannot be read: %w\n"+
			"help: run `bz cache download` while online, then retry", cacheReader(opts), dir, what, withoutPath(err))
	}
	return fileURL(dir), dir, nil
}

// offlineOverrideRegistry refuses, in offline mode or with opts.Cache, an
// override that names a remote registry: bz's cache stands in only for the
// default registry, so resolving would read the override's registry over the
// network. A file registry is read as usual.
func offlineOverrideRegistry(opts Options, f *module.File) error {
	if opts.Cache {
		ov, ok := remoteOverrideRegistry(f)
		if !ok {
			return nil
		}
		return fmt.Errorf("the %s_override at %s takes module %q from %s, which the bz cache does not hold, "+
			"so offline commands cannot resolve %s\n"+
			"help: drop the override's registry to take the module from the default registry, or name a file:// registry that is available offline",
			ov.Type, ov.Location(filepath.Base(f.Path)), ov.Module, httpclient.DisplayURL(ov.Registry), filepath.Base(f.Path))
	}
	if offline, err := cli.EffectivelyOffline(); err != nil || !offline {
		return err
	}
	ov, ok := remoteOverrideRegistry(f)
	if !ok {
		return nil
	}
	err := cli.CheckOfflineAllowed(opts.Command)
	if offline := (*cli.OfflineModeError)(nil); errors.As(err, &offline) {
		offline.Description = fmt.Sprintf("to read module %q from %s, which the %s_override at %s names,",
			ov.Module, httpclient.DisplayURL(ov.Registry), ov.Type, ov.Location(filepath.Base(f.Path)))
		if strings.TrimSuffix(ov.Registry, "/") == registry.DefaultBCR {
			offline.Description += " since bz's cache serves the default registry only when no override names it,"
		}
	}
	return err
}

// remoteOverrideRegistry returns the first override in f that names a remote
// registry; requested modules (f nil) have none.
func remoteOverrideRegistry(f *module.File) (module.Override, bool) {
	if f == nil {
		return module.Override{}, false
	}
	for _, ov := range f.ToSummary().Overrides {
		if ov.Registry == "" {
			continue
		}
		if reg, err := registry.New(ov.Registry); err == nil && reg.Type() != registry.TypeFile {
			return ov, true
		}
	}
	return module.Override{}, false
}

// fileURL is the file:// URL the resolver reads path from. A UNC path
// \\server\share\dir, which registry.New makes only on Windows, becomes
// file://server/share/dir, the form go-bzlmod and Bazel read as a share.
func fileURL(path string) string {
	if unc, ok := strings.CutPrefix(path, `\\`); ok {
		host, rest, _ := strings.Cut(strings.ReplaceAll(unc, `\`, "/"), "/")
		return (&url.URL{Scheme: "file", Host: host, Path: "/" + rest}).String()
	}
	return (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}).String()
}

// resolveError explains a resolution failure. A registry or cache that
// lacks a file names the module and the file; a module file the resolver
// cannot read statically says so; a registry URL it refuses is located;
// anything else is the resolver's error, which shows registry URLs without
// credentials, query or fragment. modulePath names what was resolved: the
// MODULE.bazel at f.Path, or requested modules when f is nil.
func resolveError(err error, f *module.File, modulePath string, opts Options, resolverURL, cacheDir string) error {
	shown := httpclient.DisplayURL(opts.RegistryURL)
	var regErr *gobzlmod.RegistryError
	if errors.As(err, &regErr) && regErr.ModuleName != "" {
		coordinate := regErr.ModuleName + "@" + regErr.Version
		file := path.Base(regErr.URL)
		// An override can name another registry; report the one that answered.
		if base, _, found := strings.Cut(regErr.URL, "/"+registry.ModulesDir+"/"); found && base != resolverURL && !inCache(regErr.URL, cacheDir) {
			shown = httpclient.DisplayURL(base)
		}
		switch {
		case regErr.StatusCode == http.StatusNotFound && inCache(regErr.URL, cacheDir):
			where := "which offline mode reads instead of " + shown
			if opts.Cache {
				where = "which bz " + opts.Command + " checks"
			}
			return &CacheMissError{
				Modules: []graph.ModuleKey{{Name: regErr.ModuleName, Version: registry.NormalizeVersion(regErr.Version)}},
				File:    file,
				msg: fmt.Sprintf("%s of module %q is not in the bz cache at %s, %s\n"+
					"help: run `bz cache download %s` while online, then retry", file, coordinate, cacheDir, where, coordinate),
			}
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
	cause := err.Error()
	if urlErr := (*gobzlmod.RegistryURLError)(nil); errors.As(err, &urlErr) {
		return fmt.Errorf("cannot resolve the dependencies in %s: %s\nhelp: %s", modulePath, cause, registryURLHelp(f, urlErr.URL, opts.RegistrySource))
	}
	if refused := (*httpclient.RefusedRedirect)(nil); errors.As(err, &refused) {
		// A refused redirect explains itself.
		return fmt.Errorf("cannot resolve the dependencies in %s: %s", modulePath, cause)
	}
	// A module file Bazel rejects, such as a registry module calling
	// include(), is a dependency's: bz reads the root module itself.
	if bad := (*gobzlmod.BadModuleError)(nil); errors.As(err, &bad) {
		return fmt.Errorf("cannot resolve the dependencies in %s: %s\n"+
			"help: Bazel rejects this module file too; report it to the module's maintainers or to the registry",
			modulePath, cause)
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return fmt.Errorf("cannot resolve the dependencies in %s: %s\n"+
			"help: bz reads module files without evaluating Starlark; write the arguments of module(), bazel_dep() "+
			"and override calls as literals, in calls at the top level of the file", modulePath, cause)
	}
	help := "check that the registry is reachable; offline, bz reads its cache instead (--offline)"
	if ov, ok := remoteOverrideRegistry(f); ok {
		// Offline mode refuses an override's registry, so it is no way out.
		help = fmt.Sprintf("check that the registries are reachable, including %s, which the %s_override at %s names",
			httpclient.DisplayURL(ov.Registry), ov.Type, ov.Location(filepath.Base(f.Path)))
	}
	switch {
	case cacheDir != "" && strings.Contains(cause, filepath.Join(cacheDir, registry.ModulesDir)+string(filepath.Separator)):
		// The resolver names the cached file it could not read or parse.
		help = fmt.Sprintf("a file in the bz cache at %s may be damaged; run `bz cache download` while online to replace it", cacheDir)
	case opts.Cache:
		// Reading the cache uses no network, so reachability is no help.
		return fmt.Errorf("cannot resolve the dependencies in %s: %s", modulePath, cause)
	}
	return fmt.Errorf("cannot resolve the dependencies in %s: %s\nhelp: %s", modulePath, cause, help)
}

// inCache reports whether the file:// URL fileURL names a file inside the
// cache directory cacheDir, comparing cleaned filesystem paths: a file
// registry an override names can also answer 404, and that is not a file
// bz cache download would fetch. go-bzlmod writes a local file's URL as
// "file://" and the raw path, without percent-encoding, so that form is tried
// first; a decoded URL, as registry.New reads one, also matches.
func inCache(fileURL, cacheDir string) bool {
	if cacheDir == "" {
		return false
	}
	if raw, ok := rawFileURLPath(fileURL); ok && within(raw, cacheDir) {
		return true
	}
	reg, err := registry.New(fileURL)
	if err != nil {
		return false
	}
	file, ok := reg.(*registry.FileRegistry)
	return ok && within(file.Root(), cacheDir)
}

// rawFileURLPath undoes go-bzlmod's pathToFileURL: "file://" and the path
// with forward slashes, a leading slash before a Windows drive letter, and
// "file://server/share/..." for a UNC path. Nothing is percent-decoded.
func rawFileURLPath(fileURL string) (string, bool) {
	rest, ok := strings.CutPrefix(fileURL, "file://")
	if !ok {
		return "", false
	}
	if !strings.HasPrefix(rest, "/") {
		// A host after "file://" names a UNC share, as pathToFileURL writes one.
		return `\\` + filepath.FromSlash(rest), true
	}
	if len(rest) >= 3 && rest[2] == ':' && (rest[1] >= 'A' && rest[1] <= 'Z' || rest[1] >= 'a' && rest[1] <= 'z') {
		rest = rest[1:]
	}
	return filepath.FromSlash(rest), true
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// registryURLHelp says where to fix a registry URL the resolver refuses:
// the override in MODULE.bazel that names it, or else bz's own registry
// setting, which bz checks less strictly.
func registryURLHelp(f *module.File, url string, src bzconfig.Source) string {
	if f != nil {
		for _, ov := range f.ToSummary().Overrides {
			if ov.Registry == url {
				return fmt.Sprintf("fix the registry attribute of the %s_override at %s", ov.Type, ov.Location(filepath.Base(f.Path)))
			}
		}
	}
	return "fix the registry URL set by " + src.String()
}

// withoutPath drops the file name from err; the caller names the path.
func withoutPath(err error) error {
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		return pathErr.Err
	}
	return err
}
