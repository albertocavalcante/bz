// Package envutil provides shared environment parsing helpers.
package envutil

import (
	"fmt"
	"strings"
)

// ParseOptionalBool parses a boolean environment value that may be absent.
//
// Accepted values (case-insensitive, surrounding spaces ignored):
//   - true: "1", "true", "yes", "on"
//   - false: "0", "false", "no", "off"
//   - not set: "" or only spaces, which return set = false
//
// Any other value is an error, so a typo such as BZ_OFFLINE=ture is reported
// instead of being read as false.
func ParseOptionalBool(value string) (v, set bool, err error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true, true, nil
	case "0", "false", "no", "off":
		return false, true, nil
	case "":
		return false, false, nil
	default:
		return false, false, fmt.Errorf("invalid boolean %q (use 1, true, yes, on or 0, false, no, off)", value)
	}
}
