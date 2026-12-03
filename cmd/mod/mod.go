// Package mod provides subcommands for managing Bazel module dependencies.
package mod

import (
	"sync"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/registry"
)

// addResolutionFlags registers the flags graph, why and stats share, so one
// resolution can be reproduced across them: --dev-dependencies and
// --bazel-version.
func addResolutionFlags(cmd *cobra.Command, devDependencies, bazelVersion *string) {
	cmdutil.AddDevDependenciesFlag(cmd, devDependencies, cmdutil.DevDependenciesInclude,
		"Whether your module's dev_dependency modules take part in resolution; exclude is Bazel's --ignore_dev_dependency")
	cmd.Flags().StringVar(bazelVersion, "bazel-version", "",
		"Bazel release whose built-in module dependencies take part in resolution (default: the release Bazelisk selects: USE_BAZEL_VERSION, then the nearest .bazeliskrc or ~/.bazeliskrc, then .bazelversion)")
}

var configureOnce sync.Once

// createNetworkAwareRegistry creates a registry that respects offline mode settings.
// It returns the registry and any error encountered.
func createNetworkAwareRegistry() (registry.Registry, error) {
	return createRegistry(false)
}

func createRegistry(useOfflineCache bool) (registry.Registry, error) {
	registryURL, src, err := cli.Registry()
	if err != nil {
		return nil, err
	}
	mode, err := cli.EffectiveNetworkMode()
	if err != nil {
		return nil, err
	}
	offline := mode == bzconfig.NetworkModeOffline
	explicitRegistry := cli.ExplicitRegistry(registryURL, src)

	// Create the inner registry
	inner, err := registry.New(registryURL)
	if err != nil {
		return nil, err
	}
	if inner.Type() == registry.TypeFile {
		return inner, nil
	}

	// Wrap with network-aware registry that respects CLI options
	// Cache entries have no origin metadata. Only use them for the implicit
	// default registry in strict offline mode, never for an explicit registry.
	var cache registry.Registry
	if useOfflineCache && offline && !explicitRegistry {
		dir, _, err := cli.CacheDir()
		if err != nil {
			return nil, err
		}
		cache = registry.NewCacheRegistry(dir)
	}
	reg := registry.NewNetworkAware(inner, cache, offline)
	if explicitRegistry {
		reg.WithSource(src.String())
	}
	return reg, nil
}

// Cmd is the root command for module operations
var Cmd = &cobra.Command{
	Use:   "mod",
	Short: "Manage Bazel module dependencies",
	Long: `Manage Bazel module dependencies in MODULE.bazel.

Commands for adding, removing, listing, and updating bazel_dep entries.`,
	// Enable typo suggestions with minimum edit distance of 2
	SuggestionsMinimumDistance: 2,
	// Require a subcommand
	RunE: cmdutil.RequireSubcommand,
}

// Configure wires all `mod` subcommands once.
func Configure() {
	configureOnce.Do(func() {
		configureAddCmd()
		configureGraphCmd()
		configureInfoCmd()
		configureLicensesCmd()
		configureListCmd()
		configureOutdatedCmd()
		configureRmCmd()
		configureSearchCmd()
		configureStatsCmd()
		configureSyncCmd()
		configureUpdateCmd()
		configureWhyCmd()

		cmdutil.ApplyErrorSilence(Cmd)
	})
}
