package sbom

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/albertocavalcante/bz/internal/cmdutil"
)

var update = flag.Bool("update", false, "rewrite testdata golden files")

var (
	goldenRoot = Module{Name: "my_app", Version: "1.2.3"}
	goldenDeps = []Dependency{
		{
			Name:             "rules_x",
			Version:          "1.0.0",
			DownloadLocation: "https://bcr.bazel.build/modules/rules_x/1.0.0/source.tar.gz",
			DirectDeps:       []string{"base@1.1"},
		},
		{
			Name:             "base",
			Version:          "1.1+build.2",
			DownloadLocation: "https://bcr.bazel.build/modules/base/1.1+build.2/source.tar.gz",
			License:          "Apache-2.0",
		},
	}
	goldenMeta = Meta{
		Created: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		UUID:    "00000000-0000-4000-8000-000000000001",
	}
)

func TestGolden(t *testing.T) {
	released := goldenMeta
	released.ToolVersion = "1.4.0"
	dev := goldenMeta
	dev.ToolVersion = "dev"

	tests := []struct {
		name   string
		golden string
		doc    any
	}{
		{"spdx", "spdx.json", SPDX(goldenRoot, goldenDeps, released)},
		{"spdx unreleased tool", "spdx-dev.json", SPDX(goldenRoot, goldenDeps, dev)},
		{"cyclonedx", "cyclonedx.json", CycloneDX(goldenRoot, goldenDeps, released)},
		{"cyclonedx no deps", "cyclonedx-empty.json", CycloneDX(Module{}, nil, released)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got bytes.Buffer
			if err := cmdutil.WriteJSON(&got, tt.doc); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", tt.golden)
			if *update {
				if err := os.WriteFile(path, got.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Bytes(), want) {
				t.Errorf("output differs from %s (rerun with -update to accept):\n%s", path, got.Bytes())
			}
		})
	}
}
