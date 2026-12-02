package mod

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/bzconfig"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/display"
	"github.com/albertocavalcante/bz/internal/httpclient"
	"github.com/albertocavalcante/bz/internal/registry"
	bzversion "github.com/albertocavalcante/bz/internal/version"
)

var (
	searchLimit   int
	searchVerbose bool
)

var searchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search for modules in the registry",
	Long: `Search a Bazel module registry for available modules.

The search performs fuzzy matching on module names. Results are sorted
by relevance (exact match first, then prefix matches, then alphabetical).

Supports any BCR-compatible registry:
  - HTTP/HTTPS registries (with directory listing or index.json)
  - Local filesystem registries
  - Custom registries (Artifactory, etc.)

Examples:
  bz mod search rules_go --registry=https://mirror.example.com
  bz mod search python --registry=/path/to/registry
  bz mod search protobuf -v --registry=/path   # Show version info
  bz mod search grpc -n 5 --registry=/path     # Limit to 5 results

The default registry, the Bazel Central Registry, cannot be searched: it
serves no module listing. Use bz mod info <module> for a known name.`,
	Args: cobra.ExactArgs(1),
	RunE: runSearch,
}

func configureSearchCmd() {
	searchCmd.Flags().IntVarP(&searchLimit, "limit", "n", 20, "Maximum number of results")
	searchCmd.Flags().BoolVarP(&searchVerbose, "verbose", "v", false, "Show version info for each result")
	Cmd.AddCommand(searchCmd)
}

func runSearch(cmd *cobra.Command, args []string) error {
	// Check if command is disabled
	if err := cli.CheckCommandAllowed("search"); err != nil {
		return err
	}

	query := args[0]
	ctx := cmdutil.CommandContext(cmd)

	// Create network-aware registry
	reg, err := createNetworkAwareRegistry()
	if err != nil {
		return err
	}

	// Search
	results, err := registry.Search(ctx, reg, query)
	if err != nil {
		var netErr *registry.NetworkError
		if !errors.As(err, &netErr) && errors.Is(err, registry.ErrListingNotSupported) {
			return listingNotSupported(reg)
		}
		return fmt.Errorf("search failed: %w", err)
	}

	if len(results) == 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "No modules found matching %q\n", query)
		return nil
	}

	// Apply limit
	total := len(results)
	if searchLimit > 0 && len(results) > searchLimit {
		results = results[:searchLimit]
	}

	fmt.Fprintf(cmd.OutOrStdout(), "Found %d module(s) matching %q:\n\n", total, query)

	for _, r := range results {
		if searchVerbose {
			// Fetch metadata for version info
			meta, err := reg.GetMetadata(ctx, r.Name)
			if err != nil {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s (error fetching metadata)\n", r.Name)
				continue
			}

			latest := bzversion.Latest(meta.Versions, meta.YankedVersions)
			info := latest
			if meta.Homepage != "" {
				info = fmt.Sprintf("%s  %s", latest, display.Escape(truncateRunes(meta.Homepage, 50)))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "  %-30s %s\n", r.Name, info)
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", r.Name)
		}
	}

	if !searchVerbose && len(results) > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "\nUse -v for version info, or 'bz mod info <module>' for details.\n")
	}

	if total > len(results) {
		fmt.Fprintf(cmd.OutOrStdout(), "\nShowing %d of %d results. Use -n to see more.\n", len(results), total)
	}

	return nil
}

// truncateRunes shortens s to at most limit runes, ending in "..." when cut.
func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-3]) + "..."
}

// listingNotSupported explains why a registry cannot be searched. The Bazel
// Central Registry serves neither of the listings bz can read.
func listingNotSupported(reg registry.Registry) error {
	if reg.Type() == registry.TypeFile {
		// A local path is not a URL: '#' and '?' belong to it.
		return fmt.Errorf("cannot search %s: it has no modules directory\n"+
			"help: point --registry at a registry root, the directory that contains %s/", bzconfig.DisplayPath(reg.String()), registry.ModulesDir)
	}
	shown := httpclient.DisplayURL(reg.String())
	help := "use `bz mod info <module>` if you know the module name, or search a registry or mirror that provides modules/index.json"
	if shown == registry.DefaultBCR {
		help = "browse https://registry.bazel.build to find a module, then use `bz mod info <module>`; or search a mirror that provides modules/index.json"
	}
	return fmt.Errorf("cannot search %s: it does not support module listing\n"+
		"note: bz searches by listing a registry's modules, which needs %s or a web server directory listing (Apache or nginx autoindex)\n"+
		"help: %s", shown, registry.ModulesIndexPath(), help)
}
