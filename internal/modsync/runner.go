package modsync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"

	"github.com/albertocavalcante/go-bzlmod-ast/bazelversion"

	"github.com/albertocavalcante/bz/internal/config"
	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/publisher"
	"github.com/albertocavalcante/bz/internal/registry"
	bzversion "github.com/albertocavalcante/bz/internal/version"
)

// runner executes a single workflow.
type runner struct {
	workflow *config.Workflow
	source   registry.Registry
	dest     publisher.Publisher
	local    localRegistry // dest, when bz keeps its registry layout and metadata
	opts     Options
	planned  map[string]bool // successfully planned module/version references

	metadataChanged bool // a metadata.json was written
}

// localRegistry is a destination that holds the registry layout where bz can
// read it back: a file registry or the clone of a git registry. bz keeps its
// metadata.json and the patches and overlays its versions reference.
type localRegistry interface {
	versionReader
	Put(ctx context.Context, path string, content []byte) error
	Replace(path string, content []byte) error
}

// registryLocker serializes cooperating writers of a shared destination.
type registryLocker interface {
	LockRegistry(ctx context.Context) (func(), error)
}

var (
	_ localRegistry  = (*publisher.FilePublisher)(nil)
	_ localRegistry  = (*publisher.GitPublisher)(nil)
	_ registryLocker = (*publisher.FilePublisher)(nil)
)

// newRunner creates a runner for a workflow.
func newRunner(ctx context.Context, workflow *config.Workflow, opts Options) (*runner, error) {
	// Create source registry
	source, err := registryFromConfig(workflow.Origin)
	if err != nil {
		return nil, fmt.Errorf("creating source registry: %w", err)
	}

	// Local mirrors must never publish files that their own reader cannot read.
	if workflow.Destination != nil && workflow.Destination.Type == registry.TypeFile && workflow.Origin != nil && workflow.Origin.Type == registry.TypeFile {
		source = registry.NewCacheRegistry(workflow.Origin.URL)
	}

	// Create destination publisher
	dest, err := publisherFromConfig(ctx, workflow.Destination, opts.DryRun)
	if err != nil {
		return nil, fmt.Errorf("creating destination publisher: %w", err)
	}

	local, _ := dest.(localRegistry)
	return &runner{
		workflow: workflow,
		source:   source,
		dest:     dest,
		local:    local,
		opts:     opts,
	}, nil
}

// close releases resources.
func (r *runner) close() {
	if r.dest != nil {
		_ = r.dest.Close()
	}
}

// run executes the workflow.
func (r *runner) run(ctx context.Context) *Result {
	// A mirror copies the source registry as it is: entries keep their own
	// directory names, build metadata included.
	ctx = registry.WithLiteralVersions(ctx)
	result := &Result{}

	// Get list of modules to sync (from override or workflow)
	modules := r.opts.Modules
	if len(modules) == 0 {
		modules = r.workflow.Modules
	}

	if len(modules) == 0 {
		return result
	}

	// Process each module
	for _, moduleName := range modules {
		select {
		case <-ctx.Done():
			result.Errors = append(result.Errors, ctx.Err())
			return result
		default:
		}

		err := r.syncModule(ctx, moduleName, result)
		if err != nil {
			result.Errors = append(result.Errors, &Failure{Subject: "module " + moduleName, Err: err})
			// Continue with other modules
		}
	}

	// Finalize destination (for git: commit & push). A run that only
	// updated metadata.json, for example a newly yanked version, finalizes too.
	if !r.opts.DryRun && (result.ModulesWritten > 0 || r.metadataChanged) {
		message := fmt.Sprintf("Sync %d modules from %s", result.ModulesWritten, r.workflow.Name)
		if result.ModulesWritten == 0 {
			message = "Update module metadata from " + r.workflow.Name
		}
		if err := r.dest.Finalize(ctx, message); err != nil {
			result.Errors = append(result.Errors, &Failure{Subject: "finalize", Err: err})
		}
	}

	return result
}

// syncModule syncs a single module.
func (r *runner) syncModule(ctx context.Context, moduleName string, result *Result) error {
	result.ModulesProcessed++

	// Module names come from --modules or the workflow file and become path
	// segments in the destination; refuse invalid ones before any I/O.
	if err := coord.ValidateModuleName(moduleName); err != nil {
		return err
	}

	// A git clone is private to this run; its push is the serialization point.
	if locker, ok := r.dest.(registryLocker); ok && !r.opts.DryRun {
		release, err := locker.LockRegistry(ctx)
		if err != nil {
			return fmt.Errorf("lock destination: %w", err)
		}
		defer release()
	}

	// Get metadata from source
	meta, err := r.source.GetMetadata(ctx, moduleName)
	if err != nil {
		return fmt.Errorf("get metadata: %w", err)
	}

	// Filter versions based on workflow.Versions
	versions, err := r.selectVersions(moduleName, meta)
	if err != nil {
		return err
	}
	if len(versions) == 0 && r.opts.Verbose {
		slog.Info("no versions match selector", "module", moduleName)
	}

	// Check if we should skip yanked versions
	skipYanked := r.hasTransform(config.Transform{Type: "skip_yanked"})

	var metadata *localMetadata
	if r.local != nil && !r.opts.DryRun {
		metadata, err = readLocalMetadata(r.local, moduleName)
		if err != nil {
			return fmt.Errorf("read destination metadata: %w", err)
		}
	}

	// Process each version
	var available []string
	for _, version := range versions {
		// Versions come from untrusted source metadata; an invalid one fails
		// only that version and nothing is written for it.
		if err := bzversion.Check(version); err != nil {
			// The error quotes the version; do not echo it unquoted.
			result.Errors = append(result.Errors, &Failure{Subject: moduleName, Err: err})
			continue
		}

		// Skip yanked versions if transform is set
		if skipYanked {
			if _, yanked := yankReason(meta.YankedVersions, version); yanked {
				if r.opts.Verbose {
					slog.Info("skipped yanked version", "module", moduleName, "version", version)
				}
				continue
			}
		}

		changed, err := r.planOrSyncVersion(ctx, moduleName, version)
		if err != nil {
			result.Errors = append(result.Errors, &Failure{Subject: moduleName + "@" + version, Err: err})
			continue
		}

		if metadata != nil {
			available = append(available, version)
		}
		result.recordVersion(changed, r.opts.DryRun)
	}

	if metadata != nil && (len(available) > 0 || metadata.fields != nil) {
		changed, err := metadata.write(r.local, moduleName, meta, available)
		if err != nil {
			return fmt.Errorf("write destination metadata: %w", err)
		}
		r.metadataChanged = r.metadataChanged || changed
	}
	return nil
}

// planOrSyncVersion avoids counting a planned change twice when the workflow
// or origin repeats a reference. Failed inspections remain eligible for retry.
func (r *runner) planOrSyncVersion(ctx context.Context, module, version string) (bool, error) {
	key := module + "/" + version
	if r.opts.DryRun && r.planned[key] {
		return false, nil
	}
	changed, err := r.syncVersion(ctx, module, version)
	if r.opts.DryRun && changed && err == nil {
		if r.planned == nil {
			r.planned = make(map[string]bool)
		}
		r.planned[key] = true
	}
	return changed, err
}

// syncVersion reports whether a version was changed or, in a dry run, needs a change.
func (r *runner) syncVersion(ctx context.Context, moduleName, version string) (changed bool, err error) {
	// Check if already exists in destination
	moduleBazelPath := path.Join(moduleName, version, registry.ModuleBazelFile)
	sourceJSONPath := path.Join(moduleName, version, registry.SourceFile)
	var state mirrorVersionState
	if reader, ok := r.dest.(versionReader); ok {
		state, err = readMirrorVersion(reader, moduleName, version)
	} else {
		state.hasModule, err = r.dest.Exists(ctx, moduleBazelPath)
		if err == nil && state.hasModule {
			// Without MODULE.bazel, which is written last, the version is
			// rewritten in full. Earlier releases wrote it first, so a
			// version they left without source.json is completed here.
			// HTTP destinations are not read back, so only existence counts.
			state.hasSource, err = r.dest.Exists(ctx, sourceJSONPath)
		}
	}
	if err != nil {
		return false, fmt.Errorf("inspect destination: %w", err)
	}
	hasModule, hasSource := state.hasModule, state.hasSource
	completeCore := hasModule && hasSource
	var missing []versionAttachment
	if r.local != nil {
		completeCore, missing, err = state.completeness(r.local, moduleName, version)
		if err != nil {
			return false, err
		}
	}

	if completeCore && len(missing) == 0 {
		if r.opts.Verbose {
			slog.Info("skipped existing version", "module", moduleName, "version", version)
		}
		return false, nil
	}

	if !completeCore && r.opts.Verbose {
		slog.Info("syncing version", "module", moduleName, "version", version)
	}

	if r.opts.DryRun {
		if !completeCore {
			slog.Info("would sync version (dry-run)", "module", moduleName, "version", version)
		}
		return true, nil
	}
	if completeCore {
		if written, err := r.publishMirrorAttachments(ctx, moduleName, version, state.attachments, missing); err != nil {
			return false, r.revertWritten(err, written)
		}
		return true, nil
	}

	moduleBazel, sourceJSON, err := r.fetchVersion(ctx, moduleName, version, hasModule, hasSource)
	if err != nil {
		return false, err
	}

	// Publish attachments before the descriptor and the local version marker.
	var attached []string
	if r.local != nil {
		attached, err = r.prepareMirrorAttachments(ctx, moduleName, version, sourceJSON, state)
		if err != nil {
			return false, r.revertWritten(err, attached)
		}
	}
	// MODULE.bazel goes last: a destination holding it has the whole version.
	var files []versionFile
	if !hasSource && sourceJSON != nil {
		files = append(files, versionFile{sourceJSONPath, sourceJSON})
	}
	if !hasModule {
		files = append(files, versionFile{moduleBazelPath, moduleBazel})
	}
	if err := r.writeVersion(ctx, files, attached); err != nil {
		return false, err
	}
	return true, nil
}

type versionFile struct {
	path    string
	content []byte
}

// writeVersion writes files in order. When one fails, a publisher that can
// revert drops the earlier ones and the version's attachments written before
// them, so a git commit never holds part of a version.
func (r *runner) writeVersion(ctx context.Context, files []versionFile, attached []string) error {
	written := slices.Clone(attached)
	for _, f := range files {
		// A failed write can leave its own file partial, so it is reverted too.
		written = append(written, f.path)
		if err := r.dest.Put(ctx, f.path, f.content); err != nil {
			return r.revertWritten(fmt.Errorf("write %s: %w", path.Base(f.path), err), written)
		}
	}
	return nil
}

// revertWritten drops the files written for a version that failed, when the
// destination can revert them, and returns the failure.
func (r *runner) revertWritten(err error, written []string) error {
	reverter, ok := r.dest.(publisher.Reverter)
	if !ok || len(written) == 0 {
		return err
	}
	if rerr := reverter.Revert(written...); rerr != nil {
		err = errors.Join(err, rerr)
	}
	return err
}

// prepareMirrorAttachments publishes the attachments a version is missing and
// returns the paths it wrote, also when it fails.
func (r *runner) prepareMirrorAttachments(ctx context.Context, module, version string, source []byte, state mirrorVersionState) ([]string, error) {
	attachments := state.attachments
	var err error
	if !state.hasSource {
		attachments, err = inspectMirrorSource(module, version, source)
		if err != nil {
			return nil, err
		}
	}
	missing, err := missingMirrorAttachments(r.local, module, version, attachments)
	if err != nil {
		return nil, err
	}
	return r.publishMirrorAttachments(ctx, module, version, attachments, missing)
}

func (r *runner) fetchVersion(ctx context.Context, moduleName, version string, hasModule, hasSource bool) ([]byte, []byte, error) {
	var err error
	var moduleBazel []byte
	if !hasModule {
		moduleBazel, err = r.source.GetModuleBazel(ctx, moduleName, version)
		if err != nil {
			return nil, nil, fmt.Errorf("get MODULE.bazel: %w", err)
		}
	}

	var sourceJSON []byte
	if !hasSource {
		sourceJSON, err = r.getSourceJSON(ctx, moduleName, version)
		if err != nil {
			return nil, nil, fmt.Errorf("get source.json: %w", err)
		}
		if len(r.workflow.Transformations) > 0 && sourceJSON != nil {
			sourceJSON, err = applyTransforms(r.workflow.Transformations, sourceJSON)
			if err != nil {
				return nil, nil, fmt.Errorf("apply transforms: %w", err)
			}
		}
	}

	// A destination that is read back must not receive files its own check
	// rejects, or the version would be rewritten on every sync.
	if _, checked := r.dest.(versionReader); checked {
		if !hasModule && !validModule(moduleBazel, moduleName, version) {
			return nil, nil, fmt.Errorf("MODULE.bazel is empty or invalid")
		}
		if !hasSource {
			if _, err := inspectMirrorSource(moduleName, version, sourceJSON); err != nil {
				return nil, nil, err
			}
		}
	}

	return moduleBazel, sourceJSON, nil
}

// getSourceJSON fetches source.json from the registry.
// This is a helper that handles the fact that the registry interface
// doesn't have a direct GetSource method.
func (r *runner) getSourceJSON(ctx context.Context, moduleName, version string) ([]byte, error) {
	if sourceReg, ok := r.source.(registry.SourceGetter); ok {
		return sourceReg.GetSource(ctx, moduleName, version)
	}

	// source.json is optional and not supported by every registry backend.
	return nil, nil
}

// filterVersions applies the workflow's version selector. "Latest" follows
// Bazel's version ordering (compareTo in
// src/main/java/com/google/devtools/build/lib/bazel/bzlmod/Version.java), not
// list order, and prefers stable releases as RegistryUpgrade does. Listed
// versions that cannot be ranked stay in the selection so the caller reports
// them, as it does for sync.all. sync.latest skips yanked versions only with
// the skip_yanked transform, before the count is applied.
func (r *runner) filterVersions(meta *registry.Metadata) []string {
	isYanked := func(version string) bool {
		_, yanked := yankReason(meta.YankedVersions, version)
		return yanked
	}
	latest := func(count int, skip func(string) bool) []string {
		selected, rejected := bzversion.LatestVersions(meta.Versions, count, skip)
		return append(rejected, selected...)
	}

	switch r.workflow.Versions.Type {
	case "latest":
		count := r.workflow.Versions.Count
		if count <= 0 {
			count = 1
		}
		if r.hasTransform(config.Transform{Type: "skip_yanked"}) {
			return latest(count, isYanked)
		}
		return latest(count, nil)

	case "all":
		return meta.Versions

	case "since":
		return nil // rejected by selectVersions; never select everything

	case "range":
		return filterRange(meta.Versions, r.workflow.Versions.MinVer, r.workflow.Versions.MaxVer)

	default:
		return latest(1, isYanked)
	}
}

// hasTransform checks if a transform type is in the workflow.
func (r *runner) hasTransform(t config.Transform) bool {
	for _, wt := range r.workflow.Transformations {
		if wt.Type == t.Type {
			return true
		}
	}
	return false
}

// errSinceUnsupported is returned for workflows that use sync.since.
func errSinceUnsupported(workflow string) error {
	return fmt.Errorf("workflow %q: sync.since is not supported yet: release dates are not available from the registry; use sync.latest, sync.range or sync.all", workflow)
}

// checkRangeBounds rejects sync.range bounds that are not Bazel versions, so
// they cannot silently match nothing.
func checkRangeBounds(workflow *config.Workflow) error {
	sel := workflow.Versions
	if sel.Type != "range" {
		return nil
	}
	for _, bound := range []struct{ key, value string }{{"min", sel.MinVer}, {"max", sel.MaxVer}} {
		if bound.value == "" {
			continue
		}
		if err := bzversion.Check(bound.value); err != nil {
			return fmt.Errorf("workflow %q: sync.range %s %q is not a valid Bazel version: %w", workflow.Name, bound.key, bound.value, err)
		}
	}
	return nil
}

// selectVersions applies the workflow's version selector, failing for
// selectors that cannot be honored instead of silently selecting nothing.
func (r *runner) selectVersions(moduleName string, meta *registry.Metadata) ([]string, error) {
	if r.workflow.Versions.Type == "since" {
		return nil, errSinceUnsupported(r.workflow.Name)
	}
	if sel := r.workflow.Versions; sel.Type == "range" {
		if err := checkTagStyleBounds(moduleName, sel, meta.Versions); err != nil {
			return nil, err
		}
	}
	return r.filterVersions(meta), nil
}

// checkTagStyleBounds rejects a numeric-looking tag bound such as "v1.2"
// against a catalog without v-prefixed versions: Bazel orders "v1" after every
// numeric release, so the range would silently match nothing.
func checkTagStyleBounds(moduleName string, sel *config.VersionSelector, versions []string) error {
	if slices.ContainsFunc(versions, func(v string) bool { return strings.HasPrefix(v, "v") }) {
		return nil
	}
	for _, bound := range []struct{ key, value string }{{"min", sel.MinVer}, {"max", sel.MaxVer}} {
		v := bound.value
		if len(v) > 1 && v[0] == 'v' && v[1] >= '0' && v[1] <= '9' {
			return fmt.Errorf("sync.range %s %q: Bazel orders v-prefixed versions after numeric ones, and the versions of %s are numeric\nhelp: did you mean %q?", bound.key, v, moduleName, v[1:])
		}
	}
	return nil
}

// filterRange keeps versions between the inclusive bounds in Bazel order.
// Entries that fail Check always pass so the per-version loop reports them,
// as for sync.all. The bounds must already satisfy Check.
func filterRange(versions []string, minVer, maxVer string) []string {
	var filtered []string
	for _, v := range versions {
		if bzversion.Check(v) != nil {
			filtered = append(filtered, v)
			continue
		}
		if minVer != "" && bazelversion.CompareStrings(v, minVer) < 0 {
			continue
		}
		if maxVer != "" && bazelversion.CompareStrings(v, maxVer) > 0 {
			continue
		}
		filtered = append(filtered, v)
	}
	return filtered
}

// registryFromConfig creates a registry from config.
func registryFromConfig(cfg *config.Registry) (registry.Registry, error) {
	if cfg == nil {
		return nil, fmt.Errorf("registry configuration is required")
	}

	switch cfg.Type {
	case "http", "https":
		return registry.NewHTTPRegistry(cfg.URL), nil
	case "file":
		return registry.NewFileRegistry(cfg.URL), nil
	default:
		// Try to create from URL
		return registry.New(cfg.URL)
	}
}

// publisherFromConfig creates a publisher from config.
func publisherFromConfig(ctx context.Context, cfg *config.Registry, dryRun bool) (publisher.Publisher, error) {
	if cfg == nil {
		return nil, fmt.Errorf("registry configuration is required")
	}

	switch cfg.Type {
	case "file":
		if dryRun {
			return publisher.OpenFileRegistryPublisher(cfg.URL)
		}
		return publisher.NewFileRegistryPublisher(cfg.URL)

	case "git":
		return publisher.NewGitPublisher(ctx, cfg.URL, cfg.Branch)

	case "http_put":
		var auth *publisher.Auth
		if cfg.Auth != nil {
			auth = &publisher.Auth{
				Type:        cfg.Auth.Type,
				Username:    cfg.Auth.Username,
				Password:    cfg.Auth.Password,
				TokenValue:  cfg.Auth.TokenValue,
				EnvVar:      cfg.Auth.EnvVar,
				HeaderName:  cfg.Auth.HeaderName,
				HeaderValue: cfg.Auth.HeaderValue,
			}
		}
		return publisher.NewHTTPPublisher(cfg.URL, auth)

	default:
		return nil, fmt.Errorf("unsupported destination type for publishing: %s", cfg.Type)
	}
}
