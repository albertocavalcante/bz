package resolve

import (
	"cmp"
	"fmt"
	"os"
	"strings"

	gobzlmod "github.com/albertocavalcante/go-bzlmod"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/display"
)

// AllowYankedEnv is the environment variable Bazel reads for yanked versions
// to allow, besides its --allow_yanked_versions flag.
const AllowYankedEnv = "BZLMOD_ALLOW_YANKED_VERSIONS"

// AllowedYankedVersions reads the yanked versions to allow from
// BZLMOD_ALLOW_YANKED_VERSIONS and then from flags, the values of the
// command's flagName; see ParseAllowedYankedVersions.
func AllowedYankedVersions(flags []string, flagName string) ([]string, error) {
	return ParseAllowedYankedVersions(os.Getenv(AllowYankedEnv), flags, flagName)
}

// ParseAllowedYankedVersions reads the yanked versions to allow, as Bazel's
// YankedVersionsUtil.parseAllowedYankedVersions does (Bazel 9.3.3): the
// environment value first, then each flag value, every one a comma-separated
// list of <module name>@<version> or "all", which allows every version.
// Its errors are modeled on Bazel's, naming the command's flag, flagName, in
// place of --allow_yanked_versions.
func ParseAllowedYankedVersions(env string, flags []string, flagName string) ([]string, error) {
	var allowed []string
	inputs := make([]struct{ value, context string }, 0, len(flags)+1)
	if env != "" {
		inputs = append(inputs, struct{ value, context string }{env, "environment variable " + AllowYankedEnv + "=" + env})
	}
	for _, f := range flags {
		inputs = append(inputs, struct{ value, context string }{f, "command line flag " + flagName + "=" + f})
	}
	for _, in := range inputs {
		for entry := range strings.SplitSeq(in.value, ",") {
			switch entry {
			case "all":
				return []string{"all"}, nil
			case "":
				continue
			}
			name, version, ok := strings.Cut(entry, "@")
			switch {
			case !ok:
				return nil, fmt.Errorf("parsing %s failed, module versions must be of the form '<module name>@<version>'", in.context)
			case coord.ValidateModuleName(name) != nil:
				return nil, fmt.Errorf("parsing %s failed, invalid module name '%s': valid names must 1) only contain "+
					"lowercase letters (a-z), digits (0-9), dots (.), hyphens (-), and underscores (_); 2) begin with a "+
					"lowercase letter; 3) end with a lowercase letter or digit", in.context, name)
			case version != "" && coord.ValidateVersion(version) != nil:
				return nil, fmt.Errorf("parsing %s failed, invalid version specified for module: %s", in.context, version)
			}
			allowed = append(allowed, entry)
		}
	}
	return allowed, nil
}

// yankedError is Bazel's message for a selected yanked version that is not
// allowed (BazelModuleResolutionFunction.checkNoYankedVersions, Bazel 9.3.3),
// naming the command's flag, for the first such module by name; a note lists
// any others. The registry's reason is remote text, so it is escaped.
func yankedError(err *gobzlmod.YankedVersionsError, flagName string) error {
	m := err.Modules[0]
	msg := fmt.Sprintf("Yanked version detected in your resolved dependency graph: %s@%s, for the reason: %s.\n"+
		"Yanked versions may contain serious vulnerabilities and should not be used. To fix this, use a bazel_dep on a "+
		"newer version of this module. To continue using this version, allow it using the %s flag or the %s env variable.",
		m.Name, m.Version, display.Escape(m.YankReason), flagName, AllowYankedEnv)
	if rest := err.Modules[1:]; len(rest) > 0 {
		others := make([]string, len(rest))
		for i := range rest {
			others[i] = rest[i].Name + "@" + rest[i].Version
		}
		msg += fmt.Sprintf("\nnote: %s %s yanked: %s", selectedVersions(len(rest), "more "), isAre(len(rest)), strings.Join(others, ", "))
	}
	return fmt.Errorf("%s", msg)
}

// YankedNote is a message for stderr naming the selected versions their
// registry yanked that were not allowed, on which a Bazel build fails, and
// those whose metadata.json could not be read, whose yanked status is
// unknown; empty when there is nothing to say. Registry text is escaped.
func (r *Result) YankedNote() string {
	var yanked, unknown []string
	for i := range r.Modules {
		m := &r.Modules[i]
		switch {
		case m.Yanked && !m.YankAllowed:
			yanked = append(yanked, fmt.Sprintf("  %s@%s: %s\n", m.Name, m.Version, display.Escape(cmp.Or(m.YankReason, "no reason given"))))
		case m.MetadataError != "":
			unknown = append(unknown, fmt.Sprintf("  %s@%s: %s\n", m.Name, m.Version, display.Escape(m.MetadataError)))
		}
	}
	var b strings.Builder
	if len(yanked) > 0 {
		fmt.Fprintf(&b, "note: %s %s yanked, so a Bazel build fails:\n%s", selectedVersions(len(yanked), ""), isAre(len(yanked)), strings.Join(yanked, ""))
		fmt.Fprintf(&b, "  help: depend on a newer version, or allow yanked versions with %s or Bazel's --allow_yanked_versions\n", AllowYankedEnv)
	}
	if len(unknown) > 0 {
		fmt.Fprintf(&b, "note: yanked status unknown for %s, whose metadata.json could not be read:\n%s",
			selectedVersions(len(unknown), ""), strings.Join(unknown, ""))
	}
	return b.String()
}

// selectedVersions counts n selected versions, as "1 more selected version"
// when more is "more ".
func selectedVersions(n int, more string) string {
	if n == 1 {
		return "1 " + more + "selected version"
	}
	return fmt.Sprintf("%d %sselected versions", n, more)
}

// isAre is the verb for n things.
func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}
