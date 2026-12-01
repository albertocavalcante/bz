package version

import (
	"testing"
)

func TestUpdateTypeString(t *testing.T) {
	t.Parallel()
	tests := []struct {
		ut   UpdateType
		want string
	}{
		{None, "-"},
		{Patch, "patch"},
		{Minor, "minor"},
		{Major, "major"},
		{Unknown, "unknown"},
		{NonSemVer, "non-semver"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			t.Parallel()
			if got := tt.ut.String(); got != tt.want {
				t.Errorf("UpdateType.String() = %q, want %q", got, tt.want)
			}
		})
	}
}
