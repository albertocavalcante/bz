// Package modulearg parses common CLI module argument forms.
package modulearg

import (
	"errors"
	"fmt"
	"strings"

	"github.com/albertocavalcante/bz/internal/coord"
)

// Parse splits "<module>@<version>" into name and version.
//
// Scoped module names like "@scope/pkg@1.2.3" are handled correctly.
// If no version is present, version is empty.
func Parse(arg string) (name, version string) {
	lastAt := strings.LastIndex(arg, "@")
	if lastAt == -1 || lastAt == 0 {
		return arg, ""
	}

	// "@scope/pkg" has exactly one '@' and no version.
	if arg[0] == '@' && strings.Count(arg, "@") == 1 {
		return arg, ""
	}

	return arg[:lastAt], arg[lastAt+1:]
}

const parseHelp = "help: write <module> or <module>@<version>, for example rules_go@0.50.1"

// ParseStrict splits "<module>[@<version>]" and validates both parts with
// the coordinate rules of [coord]. Surrounding whitespace is trimmed. The
// version is empty when the argument has no "@". Errors carry a help line.
func ParseStrict(arg string) (name, version string, err error) {
	arg = strings.TrimSpace(arg)
	name, version, hasVersion := strings.Cut(arg, "@")
	switch {
	case name == "" && hasVersion:
		err = errors.New("module name is missing before '@'")
	case name == "":
		err = errors.New("module argument is empty")
	case strings.Contains(version, "@"):
		err = errors.New("more than one '@'")
	case hasVersion && version == "":
		err = errors.New("version is missing after '@'")
	}
	if err == nil {
		err = coord.ValidateModuleName(name)
	}
	if err == nil && hasVersion {
		err = coord.ValidateVersion(version)
	}
	if err != nil {
		return "", "", fmt.Errorf("invalid module argument %q: %w\n%s", arg, err, parseHelp)
	}
	return name, version, nil
}
