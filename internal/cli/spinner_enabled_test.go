package cli

import "testing"

func TestSpinnerEnabled(t *testing.T) {
	tests := []struct {
		name       string
		isTerminal bool
		term       string
		want       bool
	}{
		{"terminal", true, "xterm-256color", true},
		{"terminal, TERM unset", true, "", true},
		{"terminal, TERM=dumb", true, "dumb", false},
		{"not a terminal", false, "xterm-256color", false},
		{"not a terminal, TERM=dumb", false, "dumb", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := spinnerEnabled(tt.isTerminal, tt.term); got != tt.want {
				t.Errorf("spinnerEnabled(%v, %q) = %v, want %v", tt.isTerminal, tt.term, got, tt.want)
			}
		})
	}
}
