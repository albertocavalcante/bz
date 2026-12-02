// Package cli provides global CLI options and utilities.
package cli

import (
	"fmt"
	"os"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// Options holds global CLI options that affect output behavior.
type Options struct {
	// Color is --color: "auto", "always" or "never" ("" means auto).
	Color string

	// Offline enables strict offline mode - no network access, use cache only.
	// Useful for air-gapped environments.
	Offline bool

	// PreferOffline prefers cached data but falls back to network if needed.
	// This is a cache-first strategy.
	PreferOffline bool

	// Registry overrides the default registry URL.
	Registry string
}

// Global holds the current CLI options.
// This is set by the root command's PersistentPreRun.
var Global Options

// The values of --color.
const (
	colorAuto   = "auto"
	colorAlways = "always"
	colorNever  = "never"
)

// ColorMode resolves how output is colored from --color and NO_COLOR
// (https://no-color.org/): the flag wins; otherwise a non-empty NO_COLOR means
// colorNever; an empty NO_COLOR counts as unset. colorAuto leaves the decision to
// terminal detection.
func ColorMode(flag, noColor string) string {
	switch {
	case flag == colorAlways || flag == colorNever:
		return flag
	case noColor != "":
		return colorNever
	default:
		return colorAuto
	}
}

// IsColorEnabled returns false when output must not be colored.
func IsColorEnabled() bool {
	return ColorMode(Global.Color, os.Getenv("NO_COLOR")) != colorNever
}

// ConfigureLipgloss sets up lipgloss based on color settings. Call it after
// parsing flags. colorAlways colors even when output is not a terminal, so it is
// for a human piping to a pager, not for machine output (which never uses styles).
// In auto mode the profile comes from terminal detection alone (is stdout a
// terminal, what TERM and COLORTERM say). CLICOLOR and CLICOLOR_FORCE are not
// read: NO_COLOR and --color are the only color switches.
func ConfigureLipgloss() {
	configureLipgloss(termenv.NewOutput(os.Stdout))
}

func configureLipgloss(out *termenv.Output) {
	switch ColorMode(Global.Color, os.Getenv("NO_COLOR")) {
	case colorNever:
		lipgloss.SetColorProfile(termenv.Ascii)
	case colorAlways:
		lipgloss.SetColorProfile(termenv.ANSI256)
	default:
		lipgloss.SetColorProfile(out.ColorProfile())
	}
}

// GetRegistry returns the registry URL if overridden, empty string otherwise.
// This also respects the BZ_REGISTRY environment variable.
func GetRegistry() string {
	if Global.Registry != "" {
		return Global.Registry
	}
	// Also respect BZ_REGISTRY environment variable
	if val, ok := os.LookupEnv("BZ_REGISTRY"); ok && val != "" {
		return val
	}
	return ""
}

// ValidateOfflineFlags checks that --offline and --prefer-offline are not both set.
// Returns an error if both flags are set simultaneously.
func ValidateOfflineFlags() error {
	if Global.Offline && Global.PreferOffline {
		return fmt.Errorf("--offline and --prefer-offline are mutually exclusive")
	}
	return nil
}
