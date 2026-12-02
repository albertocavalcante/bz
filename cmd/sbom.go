package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	gobzlmod "github.com/albertocavalcante/go-bzlmod"
	"github.com/spf13/cobra"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/cmdutil"
	"github.com/albertocavalcante/bz/internal/display"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/resolve"
	"github.com/albertocavalcante/bz/internal/sbom"
)

var (
	sbomFormat            string
	sbomOutput            string
	sbomIncludeTransitive bool
	sbomDevDeps           string
	sbomBazelVersion      string
	sbomAllowYanked       []string
)

const (
	sbomFormatSPDX      = "spdx"
	sbomFormatCycloneDX = "cyclonedx"
)

var sbomCmd = &cobra.Command{
	Use:   "sbom",
	Args:  cmdutil.NoArgs,
	Short: "Generate Software Bill of Materials",
	Long: `Generate a Software Bill of Materials (SBOM) for your Bazel module.

The SBOM lists the module versions selected for your MODULE.bazel by minimal
version selection over the registry, with each module's dependency edges and
its download location from the registry's source.json. Resolution is static:
module extensions are not evaluated. The modules Bazel's built-in bazel_tools
requires take part only when bz knows the Bazel release (--bazel-version,
USE_BAZEL_VERSION, .bazeliskrc or .bazelversion); without it, some modules may be listed at
lower versions than Bazel selects. Your module's dev_dependency modules are
left out unless --dev-dependencies=include is set; a plain bazel build
resolves them too.
Licenses and copyright are NOASSERTION: bz does not read them yet.

A selected version its registry has yanked fails the command, as it fails a
Bazel build, unless --allow-yanked-versions or BZLMOD_ALLOW_YANKED_VERSIONS
allows it; an allowed one is marked in the SBOM and named on stderr.

bz does not fetch git_override or archive_override sources, so their
dependencies are missing; a note on stderr names those modules. In offline
mode the default registry is read from bz's cache (fill it with
bz cache download while online).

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
  bz sbom --include-transitive=false
  bz sbom --dev-dependencies=include
  bz sbom --bazel-version=8.4.0
  bz sbom --allow-yanked-versions=foo@1.0.0,bar@2.1`,
	RunE:          runSBOM,
	SilenceUsage:  true,
	SilenceErrors: true,
}

// allowYankedFlag mirrors Bazel's --allow_yanked_versions.
const allowYankedFlag = "allow-yanked-versions"

func configureSBOMCmd() {
	format := cmdutil.NewEnum(&sbomFormat, sbomFormatSPDX, sbomFormatSPDX, sbomFormatCycloneDX).
		WithHints(map[string]string{cmdutil.FormatJSON: "both formats are JSON documents"})
	cobra.CheckErr(cmdutil.AddEnum(sbomCmd, sbomCmd.Flags(), format, "format", "",
		"SBOM format: spdx (SPDX 2.3 JSON) or cyclonedx (CycloneDX 1.4 JSON)"))
	sbomCmd.Flags().StringVar(&sbomOutput, "output", "", "Output file path (default: stdout)")
	sbomCmd.Flags().BoolVar(&sbomIncludeTransitive, "include-transitive", true, "Include transitive dependencies")
	cmdutil.AddDevDependenciesFlag(sbomCmd, &sbomDevDeps, cmdutil.DevDependenciesExclude,
		"Whether your module's dev_dependency modules are listed (an SBOM lists what ships; a plain bazel build resolves them too). "+
			"Listed dev modules are not marked as such")
	sbomCmd.Flags().StringVar(&sbomBazelVersion, "bazel-version", "",
		"Bazel release whose built-in module dependencies take part in resolution (default: the release Bazelisk selects: USE_BAZEL_VERSION, then the nearest .bazeliskrc or ~/.bazeliskrc, then .bazelversion)")
	sbomCmd.Flags().StringArrayVar(&sbomAllowYanked, allowYankedFlag, nil,
		"Yanked versions to allow, as comma-separated <module name>@<version> or all; repeatable. "+
			"Maps to Bazel's --allow_yanked_versions; BZLMOD_ALLOW_YANKED_VERSIONS is read too (default: none)")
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

	created, fixedTime, err := sbom.ParseSourceDateEpoch(os.Getenv("SOURCE_DATE_EPOCH"))
	if err != nil {
		return err
	}

	f, err := module.FindAndLoad()
	if err != nil {
		return err
	}

	allowedYanked, err := resolve.AllowedYankedVersions(sbomAllowYanked, "--"+allowYankedFlag)
	if err != nil {
		return err
	}
	registryURL := resolvedSBOMRegistryURL()
	result, err := resolve.Run(cmdutil.CommandContext(cmd), f, resolve.Options{
		Command:          "sbom",
		RegistryURL:      registryURL,
		ExplicitRegistry: cli.GetRegistry() != "",
		RedirectHelp: "change the registry URL to the redirect target if you trust it: " +
			"--registry, BZ_REGISTRY, or the registry attribute of the override in MODULE.bazel",
		IncludeDev:            sbomDevDeps == cmdutil.DevDependenciesInclude,
		BazelVersion:          sbomBazelVersion,
		BazelVersionFlag:      "--bazel-version",
		Yanked:                resolve.YankedFail,
		AllowedYankedVersions: allowedYanked,
		AllowYankedFlag:       "--" + allowYankedFlag,
	})
	if err != nil {
		return err
	}
	graph := sbomGraph(f, result.ResolutionList, registryURL, result.FromCache)
	meta := sbom.Meta{Created: created, ToolVersion: buildInfo().Version}

	var doc any
	switch sbomFormat {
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
	fmt.Fprint(cmd.ErrOrStderr(), result.BazelNote+unfetchedOverridesNote(result.UnfetchedOverrides)+allowedYankedNote(graph)+result.YankedNote())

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

// allowedYankedNote names the yanked versions the user allowed, which the
// document marks; the registry's reasons are escaped, since they are remote
// text.
func allowedYankedNote(g sbom.Graph) string {
	var b strings.Builder
	for _, m := range g.Deps {
		if m.Yanked {
			fmt.Fprintf(&b, "  %s@%s: %s\n", m.Name, m.Version, display.Escape(sbom.YankReason(m)))
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "note: yanked versions are allowed and marked in this SBOM:\n" + b.String()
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

// sbomGraph turns the resolved module set into the document graph. Without
// --include-transitive only the root's direct dependencies are listed.
func sbomGraph(f *module.File, result *gobzlmod.ResolutionList, registryURL string, fromCache bool) sbom.Graph {
	g := sbom.Graph{Root: sbom.Module{Name: f.Name(), Version: f.Version()}, Transitive: sbomIncludeTransitive}
	for i := range result.Modules {
		m := &result.Modules[i]
		dep := sbom.Module{
			Name:        m.Name,
			Version:     m.Version,
			Registry:    m.Registry,
			DirectDeps:  m.DependencyKeys,
			DepsUnknown: m.DependenciesUnknown,
		}
		if fromCache && dep.Registry != "" {
			dep.Registry = registryURL // the cache stands in for the default registry
		}
		if s := m.Source; s != nil {
			dep.Source = &sbom.Source{Type: s.Type, URL: s.URL, Remote: s.Remote, Commit: s.Commit, Tag: s.Tag, Branch: s.Branch}
		}
		if m.Yanked && m.YankAllowed {
			dep.Yanked, dep.YankReason = true, m.YankReason
		}
		if m.Depth == 1 {
			g.Root.DirectDeps = append(g.Root.DirectDeps, dep.Key())
		}
		if m.Depth == 1 || sbomIncludeTransitive {
			g.Deps = append(g.Deps, dep)
		}
	}
	return g
}
