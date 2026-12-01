package version

import (
	"slices"
	"testing"
)

func TestLatestVersions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		versions []string
		n        int
		skip     func(string) bool
		want     []string
	}{
		{"numeric order, oldest first", []string{"1.9.0", "1.10.0", "1.2.0"}, 2, nil, []string{"1.9.0", "1.10.0"}},
		{"build metadata: plain spelling beats +b", []string{"1.0+b", "1.0"}, 1, nil, []string{"1.0"}},
		{"build metadata: plain spelling beats +b regardless of order", []string{"1.0", "1.0+b"}, 1, nil, []string{"1.0"}},
		{"unparseable never selected over parseable", []string{"1.0", "2.0", "bad!"}, 3, nil, []string{"1.0", "2.0"}},
		{"unparseable ignored when only prereleases remain", []string{"1.0-rc1", "bad!"}, 5, nil, []string{"1.0-rc1"}},
		{"only unparseable", []string{"bad!"}, 1, nil, []string{}},
		{"empty version ignored", []string{"", "1.0"}, 2, nil, []string{"1.0"}},
		{"prereleases dropped when a stable exists", []string{"2.0-rc1", "1.0", "1.1"}, 3, nil, []string{"1.0", "1.1"}},
		{"prereleases used when no stable exists", []string{"2.0-rc.2", "2.0-rc.10"}, 1, nil, []string{"2.0-rc.10"}},
		{"skip applies before stable preference", []string{"1.0", "2.0-rc1"}, 1, func(v string) bool { return v == "1.0" }, []string{"2.0-rc1"}},
		{"n larger than candidates", []string{"1.0"}, 5, nil, []string{"1.0"}},
		{"n zero", []string{"1.0"}, 0, nil, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := LatestVersions(slices.Clone(tt.versions), tt.n, tt.skip)
			if !slices.Equal(got, tt.want) {
				t.Errorf("LatestVersions(%q, %d) = %q, want %q", tt.versions, tt.n, got, tt.want)
			}
		})
	}
}
