package resolve

import (
	"fmt"
	"strings"

	gobzlmod "github.com/albertocavalcante/go-bzlmod"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/display"
)

// AllowYankedEnv is the environment variable Bazel reads for yanked versions
// to allow, besides its --allow_yanked_versions flag.
const AllowYankedEnv = "BZLMOD_ALLOW_YANKED_VERSIONS"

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
		msg += fmt.Sprintf("\nnote: %s yanked: %s", moreSelected(len(rest)), strings.Join(others, ", "))
	}
	return fmt.Errorf("%s", msg)
}

// moreSelected counts n more selected versions, with its verb.
func moreSelected(n int) string {
	if n == 1 {
		return "1 more selected version is"
	}
	return fmt.Sprintf("%d more selected versions are", n)
}
