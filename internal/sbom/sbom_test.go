package sbom

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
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
			DirectDeps:       []string{"zlib@1.3", "base@1.1+build.2"},
		},
		{
			Name:             "base",
			Version:          "1.1+build.2",
			DownloadLocation: "https://bcr.bazel.build/modules/base/1.1+build.2/source.tar.gz",
			License:          "Apache-2.0",
		},
		{
			Name:             "base",
			Version:          "1.0",
			DownloadLocation: "https://bcr.bazel.build/modules/base/1.0/source.tar.gz",
		},
	}
	goldenMeta = Meta{
		Created: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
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
		{"cyclonedx no deps or time", "cyclonedx-empty.json", CycloneDX(Module{}, nil, Meta{ToolVersion: "1.4.0"})},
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

func TestOutputIgnoresInputOrder(t *testing.T) {
	reordered := []Dependency{goldenDeps[2], goldenDeps[1], goldenDeps[0]}
	reordered[2].DirectDeps = []string{"base@1.1+build.2", "zlib@1.3"}

	for _, format := range []struct {
		name  string
		build func([]Dependency) any
	}{
		{"spdx", func(d []Dependency) any { return SPDX(goldenRoot, d, goldenMeta) }},
		{"cyclonedx", func(d []Dependency) any { return CycloneDX(goldenRoot, d, goldenMeta) }},
	} {
		t.Run(format.name, func(t *testing.T) {
			want, err := json.Marshal(format.build(goldenDeps))
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(format.build(reordered))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("reordered input changed the output:\n got %s\nwant %s", got, want)
			}
		})
	}
	if got := goldenDeps[0].DirectDeps; !slices.Equal(got, []string{"zlib@1.3", "base@1.1+build.2"}) {
		t.Errorf("input DirectDeps were modified: %q", got)
	}
}

func TestSPDXNamespaceTracksContent(t *testing.T) {
	base := SPDX(goldenRoot, goldenDeps, goldenMeta).DocumentNamespace

	bumped := slices.Clone(goldenDeps)
	bumped[0].Version = "1.0.1"
	later := goldenMeta
	later.Created = later.Created.Add(time.Second)

	tests := []struct {
		name string
		doc  SPDXDocument
	}{
		{"dependency version", SPDX(goldenRoot, bumped, goldenMeta)},
		{"creation time", SPDX(goldenRoot, goldenDeps, later)},
		{"root version", SPDX(Module{Name: "my_app", Version: "1.2.4"}, goldenDeps, goldenMeta)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.doc.DocumentNamespace == base {
				t.Errorf("changing the %s kept documentNamespace %s", tt.name, base)
			}
		})
	}
}

func TestParseSourceDateEpoch(t *testing.T) {
	const help = "\nhelp: set it to a commit time, for example SOURCE_DATE_EPOCH=$(git log -1 --format=%ct), or unset it"
	invalid := func(v string) string {
		return `invalid SOURCE_DATE_EPOCH "` + v + `": want an integer number of seconds since 1970-01-01T00:00:00Z ` +
			`from -62167219200 to 253402300799 (years 0000 to 9999)` + help
	}
	tests := []struct {
		name    string
		value   string
		want    time.Time
		wantOK  bool
		wantErr string
	}{
		{name: "unset", value: ""},
		{name: "zero", value: "0", want: time.Unix(0, 0).UTC(), wantOK: true},
		{name: "commit time", value: "1767225600", want: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), wantOK: true},
		{name: "last four-digit year", value: "253402300799", want: time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC), wantOK: true},
		{name: "five-digit year", value: "253402300800", wantErr: invalid("253402300800")},
		{name: "before 1970", value: "-1", want: time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC), wantOK: true},
		{name: "first four-digit year", value: "-62167219200", want: time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC), wantOK: true},
		{name: "negative year", value: "-62167219201", wantErr: invalid("-62167219201")},
		{name: "fraction", value: "1.5", wantErr: invalid("1.5")},
		{name: "date", value: "2026-01-01", wantErr: invalid("2026-01-01")},
		{name: "space", value: " 1", wantErr: invalid(" 1")},
		{name: "overflow", value: "99999999999999999999", wantErr: invalid("99999999999999999999")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := ParseSourceDateEpoch(tt.value)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || ok != tt.wantOK || !got.Equal(tt.want) || got.Location() != time.UTC {
				t.Errorf("ParseSourceDateEpoch(%q) = %v, %v, %v; want %v, %v, nil", tt.value, got, ok, err, tt.want, tt.wantOK)
			}
		})
	}
}
