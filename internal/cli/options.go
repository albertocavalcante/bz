// Package cli provides global CLI options and utilities.
package cli

import (
	"os"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// Options holds global CLI options that affect output behavior.
type Options struct {
	// NoColor disables colored output.
	NoColor bool

	// Offline is --offline: nil when the flag was not given, otherwise true
	// (--offline) or false (--offline=false, which forces online).
	Offline *bool

	// Registry overrides the default registry URL.
	Registry string
}

// Global holds the current CLI options.
// This is set by the root command's PersistentPreRun.
var Global Options

// IsColorEnabled returns true if colored output should be used.
// It checks both the --no-color flag and environment variables.
func IsColorEnabled() bool {
	if Global.NoColor {
		return false
	}
	// Also respect NO_COLOR environment variable (https://no-color.org/)
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	return true
}

// ConfigureLipgloss sets up lipgloss based on color settings.
// Call this after parsing flags to ensure colors are properly disabled.
func ConfigureLipgloss() {
	if !IsColorEnabled() {
		lipgloss.SetColorProfile(termenv.Ascii)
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
