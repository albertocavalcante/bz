package mod

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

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
	searchDetails bool
	searchFormat  string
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
  bz mod search protobuf --details --registry=/path   # Show latest versions and homepages
  bz mod search grpc -n 5 --registry=/path     # Limit to 5 results
  bz mod search grpc --format=json --registry=/path

The default registry, the Bazel Central Registry, cannot be searched: it
serves no module listing. Use bz mod info <module> for a known name.`,
	Args: cmdutil.ExactlyOne("query", "bz mod search rules"),
	RunE: runSearch,
}

func configureSearchCmd() {
	searchCmd.Flags().IntVarP(&searchLimit, "limit", "n", 20, "Maximum number of results")
	searchCmd.Flags().BoolVar(&searchDetails, "details", false, "Show each result's latest version and homepage (one registry request per result)")
	cmdutil.AddFormatFlag(searchCmd, &searchFormat)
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

	total := len(results)
	if searchLimit > 0 && len(results) > searchLimit {
		results = results[:searchLimit]
	}
	if searchFormat == cmdutil.FormatJSON {
		return writeSearchJSON(ctx, cmd.OutOrStdout(), reg, query, results, total)
	}
	if total == 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "No modules found matching %q\n", query)
		return nil
	}

	fmt.Fprintf(cmd.OutOrStdout(), "Found %d module(s) matching %q:\n\n", total, query)

	for _, r := range results {
		if searchDetails {
			// Fetch metadata for the latest version and homepage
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

	if !searchDetails && len(results) > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "\nUse --details for versions and homepages, or 'bz mod info <module>'.\n")
	}

	if total > len(results) {
		fmt.Fprintf(cmd.OutOrStdout(), "\nShowing %d of %d results. Use -n to see more.\n", len(results), total)
	}

	return nil
}

// searchOutput is the --format=json document. Each result names a module;
// with --details it adds the latest version and homepage, or the error that
// prevented reading them.
type searchOutput struct {
	Query     string         `json:"query"`
	Total     int            `json:"total"`
	Truncated bool           `json:"truncated"`
	Results   []searchResult `json:"results"`
}

type searchResult struct {
	Name          string `json:"name"`
	LatestVersion string `json:"latest_version,omitempty"`
	Homepage      string `json:"homepage,omitempty"`
	Error         string `json:"error,omitempty"`
}

func writeSearchJSON(ctx context.Context, out io.Writer, reg registry.Registry, query string, results []registry.SearchResult, total int) error {
	doc := searchOutput{Query: query, Total: total, Truncated: total > len(results), Results: make([]searchResult, 0, len(results))}
	for _, r := range results {
		item := searchResult{Name: r.Name}
		if searchDetails {
			if meta, err := reg.GetMetadata(ctx, r.Name); err != nil {
				item.Error = "fetch metadata: " + err.Error()
			} else {
				item.LatestVersion = bzversion.Latest(meta.Versions, meta.YankedVersions)
				item.Homepage = meta.Homepage
			}
		}
		doc.Results = append(doc.Results, item)
	}
	// Names, homepages and errors come from the registry, so escape the
	// characters encoding/json leaves raw.
	var buf bytes.Buffer
	if err := cmdutil.WriteJSON(&buf, doc); err != nil {
		return err
	}
	_, err := out.Write(display.EscapeJSON(buf.Bytes()))
	return err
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
