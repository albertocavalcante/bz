// Package envutil provides shared environment parsing helpers.
package envutil

import (
	"fmt"
	"strings"
)

// ParseBool parses a boolean environment value.
//
// Accepted values (case-insensitive, surrounding spaces ignored):
//   - true: "1", "true", "yes", "on"
//   - false: "", "0", "false", "no", "off"
//
// Any other value is an error, so a typo such as BZ_OFFLINE=ture is reported
// instead of being read as false.
func ParseBool(value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true, nil
	case "", "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean %q (use 1, true, yes, on or 0, false, no, off)", value)
	}
}
