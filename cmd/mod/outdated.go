package mod

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/version"
)

var (
	outdatedFormat string
)

var outdatedCmd = &cobra.Command{
	Use:   "outdated",
	Short: "Show dependencies with newer versions available",
	Long: `Check all dependencies in MODULE.bazel for newer versions.

Uses Bazel version order to choose the highest non-yanked stable version.
If none is available, considers the highest non-yanked prerelease.

Examples:
  bz mod outdated
  bz mod outdated --format=json
  bz mod outdated --registry=https://my-registry.example.com`,
	Args: cmdutil.NoArgs,
	RunE: runOutdated,
}

func configureOutdatedCmd() {
	cmdutil.AddFormatFlag(outdatedCmd, &outdatedFormat)
	Cmd.AddCommand(outdatedCmd)
}

// OutdatedDep represents a dependency with version comparison info.
type OutdatedDep struct {
	Name       string             `json:"name"`
	Current    string             `json:"current"`
	Latest     string             `json:"latest"`
	UpdateType version.UpdateType `json:"update_type"`
	Error      string             `json:"error,omitempty"`
	// Override is the kind of override (single_version, single_version_registry,
	// multiple_version, git, archive or local_path) that stops the registry from deciding this
	// module's version. The registry is not asked, so Latest is empty and
	// UpdateType is Unknown.
	Override string `json:"override,omitempty"`

	// Offline marks an Error that came from offline mode, where the registry
	// is never asked.
	Offline bool `json:"offline,omitempty"`
}

func runOutdated(cmd *cobra.Command, args []string) error {
	// Check if command is disabled
	if err := cli.CheckCommandAllowed("outdated"); err != nil {
		return err
	}

	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}

	if len(f.Deps) == 0 {
		if outdatedFormat == cmdutil.FormatJSON {
			return printOutdatedJSON(cmd.OutOrStdout(), []OutdatedDep{})
		}
		fmt.Fprintln(cmd.OutOrStdout(), "No dependencies found in MODULE.bazel")
		return nil
	}

	ctx := cmdutil.CommandContext(cmd)

	// Create network-aware registry
	reg, err := createNetworkAwareRegistry()
	if err != nil {
		return err
	}

	// Check each dependency with spinner
	var deps []OutdatedDep
	checkErr := cli.WithSpinner("Checking for updates...", func() error {
		for _, dep := range f.Deps {
			name := dep.Name.String()
			current := dep.VersionArg.Value

			od := OutdatedDep{Name: name, Current: current, Latest: current}
			if ov, ok := f.VersionOverride(name); ok {
				od.Override = ov.Kind()
				od.Latest = ""
				od.UpdateType = version.Unknown
			} else if current != "" {
				meta, err := reg.GetMetadata(ctx, name)
				if err == nil {
					od.Latest, od.UpdateType, err = version.RegistryUpgrade(current, meta.Versions, meta.YankedVersions)
				}
				if err != nil {
					od.Error, od.Offline = lookupError(err)
				}
			}
			deps = append(deps, od)
		}
		return nil
	})
	if checkErr != nil {
		return checkErr
	}

	out := cmd.OutOrStdout()

	var printErr error
	if outdatedFormat == cmdutil.FormatJSON {
		printErr = printOutdatedJSON(out, deps)
	} else {
		printErr = printOutdatedTable(out, deps)
	}
	if printErr != nil {
		return printErr
	}

	if failed := lookupFailures(deps); len(failed) > 0 {
		fmt.Fprint(cmd.ErrOrStderr(), lookupFailureReport(failed, len(deps), outdatedFormat == cmdutil.FormatJSON, offlineSetting(deps)))
		return cmdutil.AlreadyReported(fmt.Errorf("could not check %d of %d dependencies", len(failed), len(deps)))
	}
	return nil
}

// lookupError renders a failed lookup for the table and the JSON. An offline
// error is its operation sentence, without the registry URL and cause the
// error's own text repeats.
func lookupError(err error) (text string, offline bool) {
	var netErr *registry.NetworkError
	if errors.As(err, &netErr) {
		return netErr.Operation, true
	}
	return err.Error(), false
}

// allOffline reports whether every failed lookup was refused by offline mode.
func allOffline(deps []OutdatedDep) bool {
	found := false
	for _, dep := range deps {
		if dep.Error == "" {
			continue
		}
		if !dep.Offline {
			return false
		}
		found = true
	}
	return found
}

func lookupFailures(deps []OutdatedDep) []string {
	var names []string
	for _, dep := range deps {
		if dep.Error != "" {
			names = append(names, dep.Name)
		}
	}
	return names
}

// offlineSetting is the layer that selected offline mode and the user config
// path, when every failed lookup was refused by it; nil otherwise.
func offlineSetting(deps []OutdatedDep) *offlineSource {
	if !allOffline(deps) {
		return nil
	}
	src := &offlineSource{userConfig: cli.UserConfigPath()}
	if cfg, err := cli.Effective(); err == nil {
		src.source = cfg.Source(bzconfig.KeyMode)
	}
	return src
}

type offlineSource struct {
	source     bzconfig.Source
	userConfig string
}

func lookupFailureReport(failed []string, total int, asJSON bool, offline *offlineSource) string {
	noun := "dependencies"
	if total == 1 {
		noun = "dependency"
	}
	where := "the table above shows each error"
	if asJSON {
		where = `each failed entry has an "error" field`
	}
	if offline != nil {
		note := "offline mode never asks the registry, so " + pluralThey(len(failed)) + " may be outdated"
		if set := cli.OfflineSourceNote(offline.source); set != "" {
			note = set + ", and it never asks the registry, so " + pluralThey(len(failed)) + " may be outdated"
		}
		return fmt.Sprintf("Error: could not check %d of %d %s: %s\nnote: %s\nhelp: %s (%s)\n",
			len(failed), total, noun, strings.Join(failed, ", "), note,
			cli.OfflineHelp(offline.source, offline.userConfig), where)
	}
	return fmt.Sprintf("Error: could not check %d of %d %s: %s\n"+
		"note: the registry lookup failed, so %s may be outdated\n"+
		"help: check --registry and your network connection, then retry (%s)\n",
		len(failed), total, noun, strings.Join(failed, ", "), pluralThey(len(failed)), where)
}

func pluralThey(n int) string {
	if n == 1 {
		return "it"
	}
	return "they"
}

func printOutdatedTable(w io.Writer, deps []OutdatedDep) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)

	// Header
	fmt.Fprintln(tw, "Module\tCurrent\tLatest\tUpdate")
	fmt.Fprintln(tw, "------\t-------\t------\t------")

	var hasUpdates, incomplete bool
	failed := len(lookupFailures(deps))
	for _, dep := range deps {
		if dep.Error != "" {
			incomplete = true
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", dep.Name, dep.Current, cli.Error("error"), dep.Error)
			continue
		}

		if dep.Override != "" {
			incomplete = true
			fmt.Fprintf(tw, "%s\t%s\t-\toverridden (%s)\n", dep.Name, dep.Current, dep.Override)
			continue
		}

		updateStr := colorizeUpdateType(dep.UpdateType)
		hasUpdates = hasUpdates || dep.UpdateType.IsUpgrade()
		incomplete = incomplete || dep.UpdateType == version.Unknown

		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", dep.Name, dep.Current, dep.Latest, updateStr)
	}

	if err := tw.Flush(); err != nil {
		return err
	}

	if !hasUpdates && failed == 0 {
		if incomplete {
			fmt.Fprintln(w, "\nNo verified dependency updates found.")
		} else {
			fmt.Fprintln(w, "\n"+cli.Success("All dependencies are up to date!"))
		}
	}

	return nil
}

// colorizeUpdateType returns the update type string with appropriate color.
func colorizeUpdateType(ut version.UpdateType) string {
	switch ut {
	case version.Major:
		return cli.Error(ut.String()) // Red for breaking changes
	case version.Minor:
		return cli.Warning(ut.String()) // Yellow for new features
	case version.Patch:
		return cli.Success(ut.String()) // Green for bug fixes
	default:
		return ut.String()
	}
}

func printOutdatedJSON(w io.Writer, deps []OutdatedDep) error {
	var outdated int
	for _, dep := range deps {
		if dep.UpdateType.IsUpgrade() {
			outdated++
		}
	}

	output := struct {
		Total    int           `json:"total"`
		Outdated int           `json:"outdated"`
		Failed   int           `json:"failed"`
		Deps     []OutdatedDep `json:"dependencies"`
	}{
		Total:    len(deps),
		Outdated: outdated,
		Failed:   len(lookupFailures(deps)),
		Deps:     deps,
	}

	return cmdutil.WriteJSON(w, output)
}
