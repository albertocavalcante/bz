package cli

import (
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/assert"
)

func TestColorMode(t *testing.T) {
	tests := []struct {
		name    string
		flag    string
		noColor string
		want    string
	}{
		{"nothing set", "auto", "", "auto"},
		{"empty flag is auto", "", "", "auto"},
		{"NO_COLOR=1", "auto", "1", "never"},
		{"NO_COLOR set but empty is unset", "auto", "", "auto"},
		{"NO_COLOR with any non-empty value", "auto", "0", "never"},
		{"--color=never", "never", "", "never"},
		{"--color=always beats NO_COLOR", "always", "1", "always"},
		{"--color=never with NO_COLOR", "never", "1", "never"},
		{"--color=always alone", "always", "", "always"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ColorMode(tt.flag, tt.noColor))
		})
	}
}

func TestIsColorEnabled(t *testing.T) {
	for _, tt := range []struct {
		flag, env string
		want      bool
	}{
		{"auto", "", true},
		{"never", "", false},
		{"always", "1", true},
		{"auto", "1", false},
	} {
		t.Setenv("NO_COLOR", tt.env)
		Global = Options{Color: tt.flag}
		assert.Equal(t, tt.want, IsColorEnabled(), "--color=%s NO_COLOR=%q", tt.flag, tt.env)
	}
	Global = Options{}
}

func TestOptions_DefaultValues(t *testing.T) {
	opts := Options{}
	assert.Empty(t, opts.Color, "Color should be empty (auto) by default")
	assert.False(t, opts.Offline, "Offline should be false by default")
	assert.False(t, opts.PreferOffline, "PreferOffline should be false by default")
	assert.Empty(t, opts.Registry, "Registry should be empty by default")
}

func TestConfigureLipgloss(t *testing.T) {
	tests := []struct {
		name  string
		flag  string
		env   string
		color bool // a styled string carries ANSI codes
	}{
		{"never", "never", "", false},
		{"NO_COLOR with auto", "auto", "1", false},
		{"always, even with NO_COLOR", "always", "1", true},
		{"always", "always", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tt.env)
			Global = Options{Color: tt.flag}
			prev := lipgloss.ColorProfile()
			t.Cleanup(func() { Global = Options{}; lipgloss.SetColorProfile(prev) })

			ConfigureLipgloss()

			styled := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("9")).Render("test")
			if tt.color {
				assert.Contains(t, styled, "\x1b[", "styled text carries ANSI codes")
			} else {
				assert.Equal(t, "test", styled, "styled text is plain")
			}
		})
	}
}
