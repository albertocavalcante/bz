package cli

import (
	"os"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/assert"
)

func TestIsColorEnabled_FlagTakesPrecedence(t *testing.T) {
	tests := []struct {
		name     string
		noColor  bool
		envSet   bool
		expected bool
	}{
		{
			name:     "color enabled by default",
			noColor:  false,
			envSet:   false,
			expected: true,
		},
		{
			name:     "flag disables color",
			noColor:  true,
			envSet:   false,
			expected: false,
		},
		{
			name:     "env var disables color",
			noColor:  false,
			envSet:   true,
			expected: false,
		},
		{
			name:     "both flag and env disable color",
			noColor:  true,
			envSet:   true,
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Reset global state
			Global = Options{NoColor: tt.noColor}

			// Handle NO_COLOR env var
			oldVal, hadVal := os.LookupEnv("NO_COLOR")
			if tt.envSet {
				os.Setenv("NO_COLOR", "1")
			} else {
				os.Unsetenv("NO_COLOR")
			}
			defer func() {
				if hadVal {
					os.Setenv("NO_COLOR", oldVal)
				} else {
					os.Unsetenv("NO_COLOR")
				}
			}()

			result := IsColorEnabled()
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestOptions_DefaultValues(t *testing.T) {
	opts := Options{}
	assert.False(t, opts.NoColor, "NoColor should be false by default")
	assert.Nil(t, opts.Offline, "Offline is unset by default")
	assert.Empty(t, opts.Registry, "Registry should be empty by default")
}

func TestConfigureLipgloss(t *testing.T) {
	tests := []struct {
		name           string
		noColor        bool
		envSet         bool
		expectNoStyles bool
	}{
		{
			name:           "colors enabled - styles should render",
			noColor:        false,
			envSet:         false,
			expectNoStyles: false,
		},
		{
			name:           "flag disables colors - styles should not render",
			noColor:        true,
			envSet:         false,
			expectNoStyles: true,
		},
		{
			name:           "env disables colors - styles should not render",
			noColor:        false,
			envSet:         true,
			expectNoStyles: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Reset global state
			Global = Options{NoColor: tt.noColor}

			// Handle NO_COLOR env var
			oldVal, hadVal := os.LookupEnv("NO_COLOR")
			if tt.envSet {
				os.Setenv("NO_COLOR", "1")
			} else {
				os.Unsetenv("NO_COLOR")
			}
			defer func() {
				if hadVal {
					os.Setenv("NO_COLOR", oldVal)
				} else {
					os.Unsetenv("NO_COLOR")
				}
			}()

			// Call ConfigureLipgloss - this should not panic
			ConfigureLipgloss()

			// Test that a styled string behaves correctly
			style := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("9"))
			styledText := style.Render("test")

			if tt.expectNoStyles {
				// When colors are disabled, the rendered text should be plain "test"
				assert.Equal(t, "test", styledText, "styled text should be plain when colors disabled")
			} else {
				// When colors are enabled, we can't guarantee ANSI codes in CI environment
				// but we can verify the function doesn't panic and returns something
				assert.NotEmpty(t, styledText, "styled text should not be empty")
			}
		})
	}
}

func TestGetRegistry(t *testing.T) {
	tests := []struct {
		name     string
		registry string
		envVal   string
		envSet   bool
		expected string
	}{
		{
			name:     "empty by default",
			registry: "",
			envSet:   false,
			expected: "",
		},
		{
			name:     "registry set via flag",
			registry: "https://custom.registry.io",
			envSet:   false,
			expected: "https://custom.registry.io",
		},
		{
			name:     "registry set via BZ_REGISTRY env var",
			registry: "",
			envVal:   "https://env.registry.io",
			envSet:   true,
			expected: "https://env.registry.io",
		},
		{
			name:     "flag takes precedence over env",
			registry: "https://flag.registry.io",
			envVal:   "https://env.registry.io",
			envSet:   true,
			expected: "https://flag.registry.io",
		},
		{
			name:     "empty env is ignored",
			registry: "",
			envVal:   "",
			envSet:   true,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			Global = Options{Registry: tt.registry}

			oldVal, hadVal := os.LookupEnv("BZ_REGISTRY")
			if tt.envSet {
				os.Setenv("BZ_REGISTRY", tt.envVal)
			} else {
				os.Unsetenv("BZ_REGISTRY")
			}
			defer func() {
				if hadVal {
					os.Setenv("BZ_REGISTRY", oldVal)
				} else {
					os.Unsetenv("BZ_REGISTRY")
				}
			}()

			result := GetRegistry()
			assert.Equal(t, tt.expected, result)
		})
	}
}
