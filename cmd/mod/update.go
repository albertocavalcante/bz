package mod

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	ast "github.com/albertocavalcante/go-bzlmod-ast"
	bazelversion "github.com/albertocavalcante/go-bzlmod/selection/version"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/display"
	"github.com/albertocavalcante/bz/internal/httpclient"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/modulearg"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/version"
)

var (
	updateDryRun bool
)

var updateCmd = &cobra.Command{
	Use:   "update [module[@version]...]",
	Short: "Update dependencies to newer registry versions",
	Long: `Update bazel_dep entries in MODULE.bazel to newer registry versions.

Without arguments, updates all dependencies. With module names specified,
updates only those modules.

Uses Bazel version order to choose the highest non-yanked stable version.
If none is available, considers the highest non-yanked prerelease.
<module>@<version> moves the module to exactly that version instead: it must
be a registry version, not yanked, and newer than the one in MODULE.bazel.

Examples:
  bz mod update                    # update all dependencies
  bz mod update rules_go           # update specific module
  bz mod update rules_go@0.51.0    # update to a chosen version
  bz mod update rules_go gazelle   # update multiple modules
  bz mod update --dry-run          # preview changes without modifying
  bz mod update --registry=https://my-registry.example.com`,
	RunE:              runUpdate,
	ValidArgsFunction: completeInstalledModules,
}

func configureUpdateCmd() {
	updateCmd.Flags().BoolVar(&updateDryRun, "dry-run", false, "Show what would be updated without making changes")
	Cmd.AddCommand(updateCmd)
}

// updateInfo holds information about a dependency update.
type updateInfo struct {
	name       string
	current    string
	latest     string
	updateType version.UpdateType
	err        error
	file       string // workspace-relative file that declares the dependency
}

// inFile names the declaring file for dependencies outside the root file.
func (u updateInfo) inFile(root string) string {
	if u.file == "" || u.file == root {
		return ""
	}
	return " [" + u.file + "]"
}

//nolint:gocyclo // CLI command handler with sequential steps
func runUpdate(cmd *cobra.Command, args []string) error {
	// Check if command is disabled
	if err := cli.CheckCommandAllowed("update"); err != nil {
		return err
	}

	modulePath, err := module.Find()
	if err != nil {
		return err
	}

	ctx := cmdutil.CommandContext(cmd)
	ws, snapshot, err := module.OpenWorkspaceForUpdate(ctx, modulePath)
	if err != nil {
		return err
	}
	defer ws.Close()
	f := ws.File
	deps := f.UniqueDeps()

	// targets maps each named module to the version asked for, "" for the latest.
	targets := make(map[string]string, len(args))
	for _, arg := range args {
		name, want, err := modulearg.ParseStrict(arg, false)
		if err != nil {
			return err
		}
		if _, dup := targets[name]; dup {
			return fmt.Errorf("%s is named more than once in the arguments\nhelp: name each module once, with at most one @version", name)
		}
		targets[name] = want
	}

	// A module declared in several files must not be updated in just one.
	for _, dep := range deps {
		name := dep.Name.String()
		if _, named := targets[name]; len(args) == 0 || named {
			if err := ws.CheckDeclaredOnce(name); err != nil {
				return err
			}
		}
	}

	out := cmd.OutOrStdout()

	if len(deps) == 0 {
		fmt.Fprintln(out, "No dependencies found in MODULE.bazel")
		return nil
	}

	// Create network-aware registry
	reg, err := createNetworkAwareRegistry()
	if err != nil {
		return err
	}

	// Warn about modules that don't exist in MODULE.bazel
	if len(targets) > 0 {
		existingDeps := make(map[string]bool)
		for _, dep := range deps {
			existingDeps[dep.Name.String()] = true
		}
		for name := range targets {
			if !existingDeps[name] {
				fmt.Fprintf(out, "Warning: %s not found in MODULE.bazel\n", name)
			}
		}
	}

	for _, dep := range deps {
		name := dep.Name.String()
		want, named := targets[name]
		if !named || (dep.Version.String() == "" && want == "") {
			continue
		}
		if ov, ok := f.VersionOverride(name); ok {
			return overrideRefusal(name, ov, filepath.Base(modulePath))
		}
		if dep.Version.String() == "" {
			return fmt.Errorf("cannot update %s to %s: its bazel_dep at %s has no version argument to change\nhelp: add version = %q to that bazel_dep by hand", name, want, depLocation(ws, f, dep), want)
		}
	}

	rootFile := filepath.Base(modulePath)
	versionlessReported := make(map[string]bool)
	reportVersionless := func(u updateInfo) {
		if versionlessReported[u.name] {
			return
		}
		versionlessReported[u.name] = true
		fmt.Fprintf(out, "Skipping %s: no version argument in bazel_dep (version is managed elsewhere)%s\n",
			u.name, u.inFile(rootFile))
	}

	// Check each dependency for updates
	var skippedUnverified bool
	var updates []updateInfo
	for _, dep := range deps {
		name := dep.Name.String()
		current := dep.Version.String()

		// Skip if not in target list (when specific modules are requested)
		if _, named := targets[name]; len(targets) > 0 && !named {
			continue
		}

		info := updateInfo{
			name:    name,
			current: current,
			file:    ws.RelPath(f.OriginOf(dep)),
		}
		if current == "" {
			if _, overridden := f.VersionOverride(name); overridden {
				skippedUnverified = true
			}
			reportVersionless(info)
			continue
		}
		if ov, ok := f.VersionOverride(name); ok {
			skippedUnverified = true
			fmt.Fprintf(out, "Skipping %s: overridden (%s) at %s; %s\n", name, ov.Kind(), ov.Location(rootFile), ov.SkipReason())
			continue
		}

		// Fetch metadata from registry
		meta, err := reg.GetMetadata(ctx, name)
		if err != nil {
			info.err = err
			info.latest = current
			info.updateType = version.None
			updates = append(updates, info)
			continue
		}

		if want := targets[name]; want != "" {
			if info.latest, info.updateType, err = chosenUpgrade(name, current, want, depLocation(ws, f, dep), meta); err != nil {
				return err
			}
			updates = append(updates, info)
			continue
		}
		info.latest, info.updateType, err = version.RegistryUpgrade(current, meta.Versions, meta.YankedVersions)
		if err != nil {
			registryURL, resolveErr := resolvedRegistryURL()
			if resolveErr != nil {
				return resolveErr
			}
			return registryUpgradeError(name, registryURL, err)
		}
		updates = append(updates, info)
	}

	// Only versions classified as newer may be previewed or applied.
	var pendingUpdates []updateInfo
	for _, u := range updates {
		if u.err != nil {
			skippedUnverified = true
			fmt.Fprintf(out, "%s: error fetching metadata: %v\n", u.name, u.err)
			continue
		}
		switch {
		case u.updateType.IsUpgrade():
			pendingUpdates = append(pendingUpdates, u)
		case u.updateType == version.Unknown:
			skippedUnverified = true
			fmt.Fprintf(out, "Skipping %s: cannot verify that %s is newer than %s%s\n",
				u.name, u.latest, u.current, u.inFile(rootFile))
		}
	}

	if len(pendingUpdates) == 0 {
		if skippedUnverified {
			fmt.Fprintln(out, "No verified dependency updates found.")
		} else {
			fmt.Fprintln(out, "All dependencies are up to date!")
		}
		return nil
	}

	requests := make([]module.VersionEdit, 0, len(pendingUpdates))
	for _, u := range pendingUpdates {
		requests = append(requests, module.VersionEdit{Rel: u.file, Name: u.name, Current: u.current, Version: u.latest})
	}
	plan, err := module.PlanVersionEdits(snapshot, requests)
	if err != nil {
		return err
	}

	for _, i := range plan.Versionless {
		reportVersionless(pendingUpdates[i])
	}
	if len(plan.Applied) == 0 && skippedUnverified {
		fmt.Fprintln(out, "No verified dependency updates found.")
	}

	action := "Updated"
	if updateDryRun {
		action = "Would update"
		// Preserve declaration order in previews and file order in apply output.
		slices.Sort(plan.Applied)
	} else if len(plan.Files) > 0 {
		if err := ws.VerifyUnchanged(ctx, snapshot); err != nil {
			return err
		}
		if err := ws.WriteAll(plan.Files); err != nil {
			return err
		}
	}

	for _, i := range plan.Applied {
		u := pendingUpdates[i]
		fmt.Fprintf(out, "%s %s: %s -> %s (%s)%s\n",
			action, u.name, u.current, u.latest, u.updateType.String(), u.inFile(rootFile))
	}

	return nil
}

// chosenUpgrade checks a version asked for as <module>@<version>: it must be a
// non-yanked registry version that is newer than current, declared at where,
// in Bazel order.
func chosenUpgrade(name, current, want, where string, meta *registry.Metadata) (string, version.UpdateType, error) {
	refuse := func(why, help string) error {
		registryURL, err := resolvedRegistryURL()
		if err != nil {
			return err
		}
		return fmt.Errorf("cannot update %s to %s: %s\nnote: registry %q\nhelp: %s", name, want, why, httpclient.DisplayURL(registryURL), help)
	}
	if !slices.Contains(meta.Versions, want) {
		return "", version.None, refuse("the registry has no such version", nearestVersions(meta, current, want))
	}
	if reason, yanked := version.YankLookup(meta.YankedVersions)(want); yanked {
		return "", version.None, refuse("the registry yanked it: "+display.Escape(reason), nearestVersions(meta, current, want))
	}
	if _, err := bazelversion.Parse(current); err == nil && bazelversion.Compare(want, current) < 0 {
		return "", version.None, fmt.Errorf("cannot update %s to %s: it is older than %s, declared at %s, and bz mod update does not downgrade\nhelp: set the version at %s by hand", name, want, current, where, where)
	}
	// With want as the only candidate, RegistryUpgrade classifies the bump and
	// checks that bz's MODULE.bazel parser accepts the version.
	latest, kind, err := version.RegistryUpgrade(current, []string{want}, nil)
	if err != nil {
		return "", version.None, fmt.Errorf("cannot update %s to %s: %w", name, want, err)
	}
	return latest, kind, nil
}

// nearestVersions suggests up to two usable registry versions on each side of
// want in Bazel order, among those newer than current: older ones would be
// refused as downgrades.
func nearestVersions(meta *registry.Metadata, current, want string) string {
	yanked := version.YankLookup(meta.YankedVersions)
	var usable []string
	for _, v := range meta.Versions {
		if _, y := yanked(v); !y && version.Check(v) == nil && bazelversion.Compare(v, current) > 0 {
			usable = append(usable, v)
		}
	}
	if len(usable) == 0 {
		return "the registry has no usable version newer than " + current
	}
	slices.SortFunc(usable, bazelversion.Compare)
	i, _ := slices.BinarySearchFunc(usable, want, bazelversion.Compare)
	near := usable[max(0, i-2):min(len(usable), i+2)]
	return "the nearest newer versions it has are " + strings.Join(near, ", ")
}

// depLocation renders where dep is declared as file:line:column.
func depLocation(ws *module.Workspace, f *module.File, dep *ast.BazelDep) string {
	o := f.OriginOf(dep)
	return fmt.Sprintf("%s:%d:%d", ws.RelPath(o), o.Pos.Start.Line, o.Pos.Start.Column)
}

// registryUpgradeError explains why the chosen version cannot be applied.
// The registry location is shown without credentials.
func registryUpgradeError(name, registryURL string, cause error) error {
	source := "registry returned "
	help := fmt.Sprintf("check the registry's metadata for %q, or ", name)
	if errors.Is(cause, version.ErrUnsupportedBazelVersion) {
		source, help = "", ""
	}
	shown := bzconfig.RedactURL(registryURL)
	return fmt.Errorf("cannot update %q: %s%w\n  registry: %q\n"+
		"  note: nothing was written to MODULE.bazel\n"+
		"  help: %supdate the other modules by name: bz mod update <module>",
		name, source, cause, shown, help)
}

// overrideRefusal explains why a named module is not updated, with the edit
// the user has to make by hand. bz does not rewrite overrides: they are
// statements the user wrote for a purpose bz cannot see.
func overrideRefusal(name string, ov module.Override, root string) error {
	detail := bzconfig.DisplayPath(ov.Detail)
	loc := ov.Location(root)

	var meaning, note, help string
	switch {
	case ov.Type == module.OverrideSingleVersion && ov.Pins:
		meaning = fmt.Sprintf("is pinned to %s by single_version_override", detail)
		note = "Bazel ignores the bazel_dep version for a module pinned this way, so a bump would have no effect"
		help = "change `version` in the single_version_override at " + loc
	case ov.Type == module.OverrideSingleVersion:
		meaning = fmt.Sprintf("is fetched from its own registry %s by single_version_override", bzconfig.DisplayPath(bzconfig.RedactURL(ov.Registry)))
		note = "bz queries only its own registry, so it cannot tell what is newer there"
		help = "set the version in bazel_dep by hand"
	case ov.Type == module.OverrideMultipleVersion:
		meaning = fmt.Sprintf("is resolved by multiple_version_override (%s)", detail)
		if ov.Registry != "" {
			meaning += " from registry " + bzconfig.DisplayPath(bzconfig.RedactURL(ov.Registry))
		}
		note = "the module still comes from the registry; dependents move up to the nearest allowed version and a requirement above all of them fails resolution"
		help = "add the new version to `versions` in the multiple_version_override at " + loc + " and set the bazel_dep version yourself"
	default:
		meaning = fmt.Sprintf("is taken from %s_override (%s), not from the registry", ov.Type, detail)
		note = "Bazel ignores the bazel_dep version for an overridden module, so a bump would have no effect"
		help = "update " + overrideField(ov.Type) + " in the " + ov.Type + "_override at " + loc
	}
	return fmt.Errorf("cannot update %s: it %s\nnote: the override is at %s; %s\nhelp: %s; bz does not edit overrides", name, meaning, loc, note, help)
}

func overrideField(kind string) string {
	switch kind {
	case "git":
		return "`commit` (or `tag`, `branch`)"
	case "archive":
		return "`urls` and `integrity`"
	}
	return "`path`"
}
