package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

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
containing all direct and transitive dependencies. The document describes your
module and its dependency edges. Download locations, licenses and copyright are
NOASSERTION: bz does not read them yet.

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

	created, fixedTime, err := sbom.ParseSourceDateEpoch(os.Getenv("SOURCE_DATE_EPOCH"))
	if err != nil {
		return err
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

	deps := make(map[string]*sbom.Module)

	if sbomIncludeTransitive && len(f.Deps) > 0 {
		if err := cmdutil.CheckRegistryNetwork("sbom", reg); err != nil {
			return err
		}
		// Collect all transitive dependencies
		visited := make(map[string]bool)
		for _, dep := range f.Deps {
			name := dep.Name.String()
			ver := dep.Version.String()
			collectTransitiveDeps(ctx, reg, f, registryURL, name, ver, deps, visited)
		}
	} else {
		for _, dep := range f.Deps {
			m := sbomModule(f, registryURL, dep.Name.String(), dep.Version.String())
			deps[m.Key()] = m
		}
	}

	graph := sbom.Graph{
		Root:       sbom.Module{Name: f.Name(), Version: f.Version()},
		Transitive: sbomIncludeTransitive,
	}
	for _, dep := range f.Deps {
		graph.Root.DirectDeps = append(graph.Root.DirectDeps, sbomModule(f, registryURL, dep.Name.String(), dep.Version.String()).Key())
	}
	for _, dep := range deps {
		graph.Deps = append(graph.Deps, *dep)
	}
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

// collectTransitiveDeps recursively collects all transitive dependencies.
func collectTransitiveDeps(
	ctx context.Context,
	reg registry.Registry,
	f *module.File,
	registryURL, name, ver string,
	deps map[string]*sbom.Module,
	visited map[string]bool,
) {
	dep := sbomModule(f, registryURL, name, ver)
	if visited[dep.Key()] || name == f.Name() {
		return
	}
	visited[dep.Key()] = true
	deps[dep.Key()] = dep
	if dep.DepsUnknown {
		return
	}

	depRefs, err := depgraph.FetchDeps(ctx, reg, depgraph.ModuleRef{Name: name, Version: ver})
	if err != nil {
		dep.DepsUnknown = true
		return
	}

	// Record direct deps of this module
	for _, depRef := range depRefs {
		depName := depRef.Name
		depVer := depRef.Version
		dep.DirectDeps = append(dep.DirectDeps, sbomModule(f, registryURL, depName, depVer).Key())
		collectTransitiveDeps(ctx, reg, f, registryURL, depName, depVer, deps, visited)
	}
}

// sbomModule describes a dependency. A module with a git, archive or
// local_path override does not come from the registry: Bazel gives it an
// empty version, and bz does not read its MODULE.bazel.
func sbomModule(f *module.File, registryURL, name, ver string) *sbom.Module {
	for _, o := range f.OverridesFor(name) {
		switch o.Type {
		case "git", "archive", "local_path":
			return &sbom.Module{Name: name, DepsUnknown: true}
		}
	}
	return &sbom.Module{Name: name, Version: ver, Registry: registryURL}
}
