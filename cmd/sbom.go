package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/depgraph"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/sbom"
)

var (
	sbomFormat            string
	sbomOutput            string
	sbomIncludeTransitive bool
)

const (
	sbomFormatSPDX      = "spdx"
	sbomFormatCycloneDX = "cyclonedx"
)

var sbomCmd = &cobra.Command{
	Use:   "sbom",
	Short: "Generate Software Bill of Materials",
	Long: `Generate a Software Bill of Materials (SBOM) for your Bazel module.

This command parses your MODULE.bazel and generates an SBOM in standard formats
containing all direct and transitive dependencies.

Supported formats:
  - spdx (default): SPDX 2.3 JSON format
  - cyclonedx: CycloneDX 1.4 JSON format

Examples:
  bz sbom
  bz sbom --format=cyclonedx
  bz sbom --output=sbom.json
  bz sbom --include-transitive=false`,
	RunE:          runSBOM,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func configureSBOMCmd() {
	sbomCmd.Flags().StringVar(&sbomFormat, "format", sbomFormatSPDX, "Output format (spdx, cyclonedx)")
	sbomCmd.Flags().StringVar(&sbomOutput, "output", "", "Output file path (default: stdout)")
	sbomCmd.Flags().BoolVar(&sbomIncludeTransitive, "include-transitive", true, "Include transitive dependencies")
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

	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}

	ctx := cmdutil.CommandContext(cmd)

	registryURL := resolvedSBOMRegistryURL()
	reg, err := registry.New(registryURL)
	if err != nil {
		return fmt.Errorf("invalid registry: %w", err)
	}

	// Collect dependencies
	deps := make(map[string]*sbom.Dependency)

	if sbomIncludeTransitive && len(f.Deps) > 0 {
		if err := cmdutil.CheckRegistryNetwork("sbom", reg); err != nil {
			return err
		}
		// Collect all transitive dependencies
		visited := make(map[string]bool)
		for _, dep := range f.Deps {
			name := dep.Name.String()
			ver := dep.Version.String()
			collectTransitiveDeps(ctx, reg, registryURL, name, ver, deps, visited)
		}
	} else {
		// Only direct dependencies
		for _, dep := range f.Deps {
			name := dep.Name.String()
			ver := dep.Version.String()
			key := name + "@" + ver
			deps[key] = &sbom.Dependency{
				Name:             name,
				Version:          ver,
				DownloadLocation: sbom.DownloadLocation(registryURL, name, ver),
			}
		}
	}

	// Determine output writer
	var out io.Writer
	if sbomOutput != "" {
		file, err := os.Create(sbomOutput)
		if err != nil {
			return fmt.Errorf("failed to create output file: %w", err)
		}
		defer file.Close()
		out = file
	} else {
		out = cmd.OutOrStdout()
	}

	root := sbom.Module{Name: f.Name(), Version: f.Version()}
	list := make([]sbom.Dependency, 0, len(deps))
	for _, dep := range deps {
		list = append(list, *dep)
	}
	meta := sbom.Meta{Created: time.Now(), UUID: uuid.New().String()}

	switch format {
	case sbomFormatSPDX:
		meta.ToolVersion = buildInfo().Version
		return cmdutil.WriteJSON(out, sbom.SPDX(root, list, meta))
	case sbomFormatCycloneDX:
		meta.ToolVersion = version
		return cmdutil.WriteJSON(out, sbom.CycloneDX(root, list, meta))
	default:
		return fmt.Errorf("unknown format: %s", format)
	}
}

// collectTransitiveDeps recursively collects all transitive dependencies.
func collectTransitiveDeps(
	ctx context.Context,
	reg registry.Registry,
	registryURL, name, ver string,
	deps map[string]*sbom.Dependency,
	visited map[string]bool,
) {
	key := name + "@" + ver
	if visited[key] {
		return
	}
	visited[key] = true

	dep := &sbom.Dependency{
		Name:             name,
		Version:          ver,
		DownloadLocation: sbom.DownloadLocation(registryURL, name, ver),
	}
	deps[key] = dep

	depRefs, err := depgraph.FetchDeps(ctx, reg, depgraph.ModuleRef{Name: name, Version: ver})
	if err != nil {
		return
	}

	// Record direct deps of this module
	for _, depRef := range depRefs {
		depName := depRef.Name
		depVer := depRef.Version
		dep.DirectDeps = append(dep.DirectDeps, depName+"@"+depVer)
		collectTransitiveDeps(ctx, reg, registryURL, depName, depVer, deps, visited)
	}
}
