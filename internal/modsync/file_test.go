package modsync

import "testing"

func TestNormalizedVersion(t *testing.T) {
	tests := []struct {
		in, want string
		ok       bool
	}{
		{"1.0", "1.0", true},
		{"1.0+build", "1.0", true},
		{"1.0-rc1+build", "1.0-rc1", true},
		{"snapshot", "snapshot", true},
		{"", "", false},     // the empty version marks a non-registry override and is not a usable version
		{"1..0", "", false}, // not a version
	}
	for _, tt := range tests {
		got, ok := normalizedVersion(tt.in)
		if ok != tt.ok || (ok && got != tt.want) {
			t.Errorf("normalizedVersion(%q) = (%q, %v), want (%q, %v)", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}
