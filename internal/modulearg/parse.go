// Package modulearg parses common CLI module argument forms.
package modulearg

import (
	"errors"
	"fmt"
	"strings"

	"github.com/albertocavalcante/bz/internal/coord"
)

// ParseStrict splits "<module>[@<version>]" and validates both parts with
// the coordinate rules of [coord]. Surrounding whitespace is trimmed. The
// version is empty when the argument has no "@", unless versionRequired is
// set, which makes that an error. Errors carry a help line.
func ParseStrict(arg string, versionRequired bool) (name, version string, err error) {
	help := "help: write <module> or <module>@<version>, for example rules_go@0.50.1"
	if versionRequired {
		help = "help: write <module>@<version>, for example rules_go@0.50.1"
	}
	arg = strings.TrimSpace(arg)
	name, version, hasVersion := strings.Cut(arg, "@")
	switch {
	case name == "" && hasVersion:
		err = errors.New("module name is missing before '@'")
	case name == "":
		err = errors.New("module argument is empty")
	case strings.Contains(version, "@"):
		err = errors.New("more than one '@'")
	case hasVersion && version == "", !hasVersion && versionRequired:
		err = errors.New("version is missing")
	}
	if err == nil {
		err = coord.ValidateModuleName(name)
	}
	if err == nil && hasVersion {
		err = coord.ValidateVersion(version)
	}
	if err != nil {
		return "", "", fmt.Errorf("invalid module argument %q: %w\n%s", arg, err, help)
	}
	return name, version, nil
}
