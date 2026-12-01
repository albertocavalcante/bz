package modsync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/bz/internal/config"
	"github.com/albertocavalcante/bz/internal/registry"
	"github.com/albertocavalcante/bz/internal/testutil"
)

func TestService_Run_LatestSelection(t *testing.T) {
	t.Parallel()

	skipYanked := []*config.Transform{{Type: "skip_yanked"}}
	one := &config.VersionSelector{Type: "latest", Count: 1}
	tests := []struct {
		name       string
		versions   []string
		yanked     map[string]string
		selector   *config.VersionSelector
		transforms []*config.Transform
		want       []string
	}{
		{
			name:       "latest(1) with skip_yanked, ignores list order",
			versions:   []string{"1.10.0", "1.2.0", "1.9.0"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"1.10.0"},
		},
		{
			name:       "latest(1) with skip_yanked, prefers stable over a later prerelease",
			versions:   []string{"36.0", "37.0-rc3", "35.0"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"36.0"},
		},
		{
			name:       "latest(1) with skip_yanked, falls back to the highest prerelease",
			versions:   []string{"2.0-rc.2", "2.0-rc.10", "2.0-rc.1"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"2.0-rc.10"},
		},
		{
			name:       "latest(1) with skip_yanked, prefers a higher bcr suffix",
			versions:   []string{"1.2.3.bcr.2", "1.2.3", "1.2.3.bcr.10", "1.2.3.bcr.1"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"1.2.3.bcr.10"},
		},
		{
			name:       "latest(1) with skip_yanked, skips yanked without a transform",
			versions:   []string{"1.0.0", "1.1.0", "1.2.0"},
			yanked:     map[string]string{"1.2.0": "bad"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"1.1.0"},
		},
		{
			name:       "latest(1) with skip_yanked, yanked bcr suffix falls back to the previous suffix",
			versions:   []string{"1.2.3.bcr.2", "1.2.3.bcr.1"},
			yanked:     map[string]string{"1.2.3.bcr.2": "bad"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"1.2.3.bcr.1"},
		},
		{
			name:     "latest count uses Bazel order",
			versions: []string{"1.9.0", "1.10.0", "1.2.0", "1.11.0"},
			selector: &config.VersionSelector{Type: "latest", Count: 2},
			want:     []string{"1.10.0", "1.11.0"},
		},
		{
			name:     "latest count drops prereleases when stable exists",
			versions: []string{"1.0.0", "2.0.0-rc1", "1.1.0"},
			selector: &config.VersionSelector{Type: "latest", Count: 2},
			want:     []string{"1.0.0", "1.1.0"},
		},
		{
			name:     "latest keeps yanked without skip_yanked",
			versions: []string{"1.0.0", "1.1.0", "1.2.0"},
			yanked:   map[string]string{"1.2.0": "bad"},
			selector: &config.VersionSelector{Type: "latest", Count: 2},
			want:     []string{"1.1.0", "1.2.0"},
		},
		{
			name:       "skip_yanked applies before the count",
			versions:   []string{"1.0.0", "1.1.0", "1.2.0"},
			yanked:     map[string]string{"1.2.0": "bad"},
			selector:   &config.VersionSelector{Type: "latest", Count: 2},
			transforms: skipYanked,
			want:       []string{"1.0.0", "1.1.0"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			regDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
				"mod": {Versions: tt.versions, YankedVersions: tt.yanked},
			})
			destDir := t.TempDir()
			workflow := &config.Workflow{
				Name:            "latest",
				Origin:          &config.Registry{Type: "file", URL: regDir},
				Destination:     &config.Registry{Type: "file", URL: destDir},
				Modules:         []string{"mod"},
				Versions:        tt.selector,
				Transformations: tt.transforms,
			}
			svc := NewService(&config.Config{Workflows: []*config.Workflow{workflow}})
			result, err := svc.Run(context.Background(), workflow.Name, Options{})
			if err != nil || len(result.Errors) != 0 {
				t.Fatalf("Run() = %+v, %v", result, err)
			}
			meta, err := registry.NewFileRegistry(destDir).GetMetadata(context.Background(), "mod")
			if err != nil {
				t.Fatal(err)
			}
			got := slices.Clone(meta.Versions)
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("synced versions = %v, want %v", got, want)
			}
		})
	}
}

func TestService_Run_BzStarVersionsDefault(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		versions string
		want     []string
	}{
		{"omitted versions skip yanked", "", []string{"1.1.0"}},
		{"explicit sync.latest keeps yanked", "versions = sync.latest(count = 1),", []string{"1.2.0"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			regDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
				"mod": {
					Versions:       []string{"1.0.0", "1.1.0", "1.2.0"},
					YankedVersions: map[string]string{"1.2.0": "bad"},
				},
			})
			destDir := t.TempDir()
			path := filepath.Join(t.TempDir(), "bz.star")
			script := fmt.Sprintf(`sync.workflow(
    name = "default",
    origin = registry.file(%q),
    destination = registry.file(%q),
    modules = ["mod"],
    %s
)
`, regDir, destDir, tt.versions)
			if err := os.WriteFile(path, []byte(script), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.NewLoader().Load(path)
			if err != nil {
				t.Fatal(err)
			}
			result, err := NewService(cfg).Run(context.Background(), "default", Options{})
			if err != nil || len(result.Errors) != 0 {
				t.Fatalf("Run() = %+v, %v", result, err)
			}
			meta, err := registry.NewFileRegistry(destDir).GetMetadata(context.Background(), "mod")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(meta.Versions, tt.want) {
				t.Errorf("synced versions = %v, want %v", meta.Versions, tt.want)
			}
		})
	}
}

func TestService_Run_LatestReportsUnparseableVersions(t *testing.T) {
	t.Parallel()
	const wantErr = `mod: invalid module version "1.2_beta": must match RELEASE[-PRERELEASE][+BUILD] using only A-Z, a-z, 0-9, '.', '-' and '+'`
	tests := []struct {
		name       string
		selector   *config.VersionSelector
		yanked     map[string]string
		transforms []*config.Transform
		wantErrs   []string
	}{
		{"latest", &config.VersionSelector{Type: "latest", Count: 2}, nil, nil, []string{wantErr}},
		{"all", &config.VersionSelector{Type: "all"}, nil, nil, []string{wantErr}},
		{"yanked entry without skip_yanked", &config.VersionSelector{Type: "latest", Count: 2}, map[string]string{"1.2_beta": "bad"}, nil, []string{wantErr}},
		{"yanked entry with skip_yanked", &config.VersionSelector{Type: "latest", Count: 2}, map[string]string{"1.2_beta": "bad"}, []*config.Transform{{Type: "skip_yanked"}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			regDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
				"mod": {Versions: []string{"1.0.0", "1.1.0", "1.2_beta"}, YankedVersions: tt.yanked},
			})
			destDir := t.TempDir()
			workflow := &config.Workflow{
				Name:            "invalid",
				Origin:          &config.Registry{Type: "file", URL: regDir},
				Destination:     &config.Registry{Type: "file", URL: destDir},
				Modules:         []string{"mod"},
				Versions:        tt.selector,
				Transformations: tt.transforms,
			}
			result, err := NewService(&config.Config{Workflows: []*config.Workflow{workflow}}).Run(context.Background(), workflow.Name, Options{})
			if err != nil {
				t.Fatal(err)
			}
			var gotErrs []string
			for _, e := range result.Errors {
				gotErrs = append(gotErrs, e.Error())
			}
			if !slices.Equal(gotErrs, tt.wantErrs) {
				t.Fatalf("errors = %q, want %q", gotErrs, tt.wantErrs)
			}
			meta, err := registry.NewFileRegistry(destDir).GetMetadata(context.Background(), "mod")
			if err != nil || !slices.Equal(meta.Versions, []string{"1.0.0", "1.1.0"}) {
				t.Errorf("synced = %+v, %v; want the two valid versions", meta, err)
			}
		})
	}
}

func TestFilterRange_BazelOrder(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		versions []string
		min, max string
		want     []string
	}{
		{"prerelease is below its release", []string{"1.0.0-rc1", "1.0.0", "1.1.0"}, "1.0.0", "", []string{"1.0.0", "1.1.0"}},
		{"prerelease of the max is within it", []string{"1.0.0", "2.0.0-rc1", "2.0.0", "2.0.1"}, "", "2.0.0", []string{"1.0.0", "2.0.0-rc1", "2.0.0"}},
		{"build metadata is ignored", []string{"1.0.0+b", "1.1.0+b", "1.2.0"}, "1.0.0", "1.1.0", []string{"1.0.0+b", "1.1.0+b"}},
		{"bcr suffix orders after the release", []string{"1.0.0", "1.0.0.bcr.1", "1.0.0.bcr.2"}, "1.0.0.bcr.1", "", []string{"1.0.0.bcr.1", "1.0.0.bcr.2"}},
		{"unparseable entry passes a min bound", []string{"0.5.0", "bad_1", "1.0.0"}, "1.0.0", "", []string{"bad_1", "1.0.0"}},
		{"unparseable entry passes a max bound", []string{"0.5.0", "bad_1", "3.0.0"}, "", "1.0.0", []string{"0.5.0", "bad_1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := filterRange(tt.versions, tt.min, tt.max); !slices.Equal(got, tt.want) {
				t.Errorf("filterRange(%q, %q, %q) = %q, want %q", tt.versions, tt.min, tt.max, got, tt.want)
			}
		})
	}
}

func TestService_Run_RangeBounds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		selector *config.VersionSelector
		wantErr  string
	}{
		{"unparseable max", &config.VersionSelector{Type: "range", MaxVer: "1.2_x"}, `workflow "range": sync.range max "1.2_x" is not a valid Bazel version: invalid module version "1.2_x": must match`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			regDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"mod": {Versions: []string{"1.0.0"}}})
			workflow := &config.Workflow{
				Name:        "range",
				Origin:      &config.Registry{Type: "file", URL: regDir},
				Destination: &config.Registry{Type: "file", URL: t.TempDir()},
				Modules:     []string{"mod"},
				Versions:    tt.selector,
			}
			_, err := NewService(&config.Config{Workflows: []*config.Workflow{workflow}}).Run(context.Background(), workflow.Name, Options{})
			if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
				t.Fatalf("Run() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestService_Run_TagStyleRangeBounds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		versions []string
		min      string
		wantErr  string
		want     []string
	}{
		{
			name:     "numeric catalog with a v bound is an error",
			versions: []string{"1.0.0", "1.2.0", "1.3.0"},
			min:      "v1.2",
			wantErr:  "module mod: sync.range min \"v1.2\": Bazel orders v-prefixed versions after numeric ones, and the versions of mod are numeric\nhelp: did you mean \"1.2\"?",
		},
		{
			name:     "v-prefixed catalog selects by its own tags",
			versions: []string{"v0.99.2-rc0", "v0.7.0-alpha2", "v0.8.0"},
			min:      "v0.7.0-alpha2",
			want:     []string{"v0.7.0-alpha2", "v0.8.0", "v0.99.2-rc0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			regDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{"mod": {Versions: tt.versions}})
			destDir := t.TempDir()
			workflow := &config.Workflow{
				Name:        "range",
				Origin:      &config.Registry{Type: "file", URL: regDir},
				Destination: &config.Registry{Type: "file", URL: destDir},
				Modules:     []string{"mod"},
				Versions:    &config.VersionSelector{Type: "range", MinVer: tt.min},
			}
			result, err := NewService(&config.Config{Workflows: []*config.Workflow{workflow}}).Run(context.Background(), workflow.Name, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantErr != "" {
				if len(result.Errors) != 1 || result.Errors[0].Error() != tt.wantErr {
					t.Fatalf("errors = %v, want %q", result.Errors, tt.wantErr)
				}
				return
			}
			if len(result.Errors) != 0 {
				t.Fatalf("errors = %v", result.Errors)
			}
			meta, err := registry.NewFileRegistry(destDir).GetMetadata(context.Background(), "mod")
			if err != nil {
				t.Fatal(err)
			}
			got := slices.Clone(meta.Versions)
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("synced = %v, want %v", got, tt.want)
			}
		})
	}
}
