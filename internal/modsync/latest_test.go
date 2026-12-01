package modsync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
			name:       "omitted versions ignores list order",
			versions:   []string{"1.10.0", "1.2.0", "1.9.0"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"1.10.0"},
		},
		{
			name:       "omitted versions prefers stable over a later prerelease",
			versions:   []string{"36.0", "37.0-rc3", "35.0"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"36.0"},
		},
		{
			name:       "omitted versions falls back to the highest prerelease",
			versions:   []string{"2.0-rc.2", "2.0-rc.10", "2.0-rc.1"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"2.0-rc.10"},
		},
		{
			name:       "omitted versions prefers a higher bcr suffix",
			versions:   []string{"1.2.3.bcr.2", "1.2.3", "1.2.3.bcr.10", "1.2.3.bcr.1"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"1.2.3.bcr.10"},
		},
		{
			name:       "omitted versions skips yanked without a transform",
			versions:   []string{"1.0.0", "1.1.0", "1.2.0"},
			yanked:     map[string]string{"1.2.0": "bad"},
			selector:   one,
			transforms: skipYanked,
			want:       []string{"1.1.0"},
		},
		{
			name:       "omitted versions yanked bcr suffix falls back to the previous suffix",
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

func TestService_Run_OmittedVersionsSkipsYanked(t *testing.T) {
	t.Parallel()
	regDir := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"mod": {
			Versions:       []string{"1.2.0", "1.0.0", "1.1.0"},
			YankedVersions: map[string]string{"1.2.0": "bad"},
		},
	})
	destDir := t.TempDir()
	dir := t.TempDir()
	path := filepath.Join(dir, "bz.star")
	script := fmt.Sprintf(`sync.workflow(
    name = "default",
    origin = registry.file(%q),
    destination = registry.file(%q),
    modules = ["mod"],
)
`, regDir, destDir)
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
	if want := []string{"1.1.0"}; !slices.Equal(meta.Versions, want) {
		t.Errorf("synced versions = %v, want %v", meta.Versions, want)
	}
}
