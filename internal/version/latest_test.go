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
			got, _ := LatestVersions(slices.Clone(tt.versions), tt.n, tt.skip)
			if !slices.Equal(got, tt.want) {
				t.Errorf("LatestVersions(%q, %d) = %q, want %q", tt.versions, tt.n, got, tt.want)
			}
		})
	}
}

func TestLatestVersionsRejected(t *testing.T) {
	t.Parallel()
	skip := func(v string) bool { return v == "1.3_x" }
	got, rejected := LatestVersions([]string{"1.0", "bad!", "", "1.3_x", "1.1"}, 1, skip)
	if !slices.Equal(got, []string{"1.1"}) || !slices.Equal(rejected, []string{"bad!", ""}) {
		t.Errorf("LatestVersions = %q, rejected %q", got, rejected)
	}
}

func TestLatest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		versions []string
		yanked   map[string]string
		want     string
	}{
		{"list order ignored", []string{"1.9.0", "1.10.0", "1.2.0"}, nil, "1.10.0"},
		{"stable beats later prerelease", []string{"36.0", "37.0-rc3"}, nil, "36.0"},
		{"only prereleases", []string{"2.0-rc.2", "2.0-rc.10"}, nil, "2.0-rc.10"},
		{"yanked exact key", []string{"1.0.0", "1.1.0"}, map[string]string{"1.1.0": "x"}, "1.0.0"},
		{"yanked build spelling", []string{"1.0.0", "1.1.0"}, map[string]string{"1.1.0+b": "x"}, "1.0.0"},
		{"all yanked", []string{"1.0.0"}, map[string]string{"1.0.0": "x"}, ""},
		{"no versions", nil, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := Latest(tt.versions, tt.yanked); got != tt.want {
				t.Errorf("Latest(%q) = %q, want %q", tt.versions, got, tt.want)
			}
		})
	}
}
