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

const bcr = "https://bcr.bazel.build"

// goldenGraph covers the identifier edge cases: names that differ only in
// '_' and '-', two versions of one module, a version with build metadata, a
// module with a non-registry override, one from a private registry, one from
// a file registry, and a dependency on the root module's name.
var goldenGraph = Graph{
	Root: Module{Name: "my_app", Version: "1.2.3", DirectDeps: []string{"rules_x@1.0.0", "a_b@1.0", "a-b@1.0", "over@_"}},
	Deps: []Module{
		{
			Name: "rules_x", Version: "1.0.0", Registry: bcr, DirectDeps: []string{"base@1.1+build.2", "priv@2.0", "local@3.0"},
			Source: &Source{Type: "archive", URL: "https://github.com/x/rules_x/releases/download/v1.0.0/rules_x-v1.0.0.tar.gz"},
		},
		{Name: "base", Version: "1.1+build.2", Registry: bcr},
		{Name: "a_b", Version: "1.0", Registry: bcr, DirectDeps: []string{"base@1.0", "my_app@0.9"}},
		{Name: "a-b", Version: "1.0", Registry: bcr},
		{Name: "base", Version: "1.0", Registry: bcr},
		{Name: "over", DepsUnknown: true, Source: &Source{Type: "git_repository", Remote: "https://github.com/x/over.git", Commit: "0123abcd"}},
		{Name: "priv", Version: "2.0", Registry: "https://ci:secret@registry.example.com/bazel/?private_token=secret"},
		{Name: "local", Version: "3.0", Registry: "/srv/registry"},
		{Name: "my_app", Version: "0.9", Registry: bcr},
	},
	Transitive: true,
}

// yankedGraph has two versions their registry yanked that the user allowed:
// one with a reason holding characters JSON must escape, one with no reason.
var yankedGraph = Graph{
	Root: Module{Name: "app", Version: "1.0", DirectDeps: []string{"lib@1.0"}},
	Deps: []Module{
		{Name: "lib", Version: "1.0", Registry: bcr, DirectDeps: []string{"base@1.0"}, Yanked: true, YankReason: "broken \"release\"\nuse 1.1"},
		{Name: "base", Version: "1.0", Registry: bcr, Yanked: true},
	},
	Transitive: true,
}

var goldenMeta = Meta{Created: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), ToolVersion: "1.4.0"}

func directOnly(g Graph) Graph {
	g.Transitive = false
	return g
}

// goldenDocs builds each golden document; schema_test.go validates the same files.
func goldenDocs(t *testing.T) map[string]any {
	t.Helper()
	build := func(doc any, err error) any {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	return map[string]any{
		"spdx.json":             build(SPDX(goldenGraph, goldenMeta)),
		"spdx-unnamed.json":     build(SPDX(Graph{}, Meta{Created: goldenMeta.Created, ToolVersion: "dev"})),
		"cyclonedx.json":        build(CycloneDX(goldenGraph, goldenMeta)),
		"cyclonedx-direct.json": build(CycloneDX(directOnly(goldenGraph), Meta{ToolVersion: "1.4.0"})),
		"spdx-yanked.json":      build(SPDX(yankedGraph, goldenMeta)),
		"cyclonedx-yanked.json": build(CycloneDX(yankedGraph, goldenMeta)),
	}
}

func TestGolden(t *testing.T) {
	for name, doc := range goldenDocs(t) {
		t.Run(name, func(t *testing.T) {
			var got bytes.Buffer
			if err := cmdutil.WriteJSON(&got, doc); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", name)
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
	reordered := goldenGraph
	reordered.Deps = slices.Clone(goldenGraph.Deps)
	slices.Reverse(reordered.Deps)
	reordered.Deps[len(reordered.Deps)-1].DirectDeps = []string{"local@3.0", "priv@2.0", "base@1.1+build.2", "priv@2.0"}
	reordered.Root.DirectDeps = []string{"over@_", "a-b@1.0", "a_b@1.0", "rules_x@1.0.0"}

	for _, format := range []struct {
		name  string
		build func(Graph) (any, error)
	}{
		{"spdx", func(g Graph) (any, error) { return SPDX(g, goldenMeta) }},
		{"cyclonedx", func(g Graph) (any, error) { return CycloneDX(g, goldenMeta) }},
	} {
		t.Run(format.name, func(t *testing.T) {
			want := marshal(t)(format.build(goldenGraph))
			got := marshal(t)(format.build(reordered))
			if !bytes.Equal(got, want) {
				t.Errorf("reordered input changed the output:\n got %s\nwant %s", got, want)
			}
		})
	}
	if got := goldenGraph.Deps[0].DirectDeps; !slices.Equal(got, []string{"base@1.1+build.2", "priv@2.0", "local@3.0"}) {
		t.Errorf("input DirectDeps were modified: %q", got)
	}
}

func marshal(t *testing.T) func(any, error) []byte {
	return func(doc any, err error) []byte {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
}

func TestSPDXNamespaceTracksContent(t *testing.T) {
	namespace := func(g Graph, meta Meta) string {
		t.Helper()
		doc, err := SPDX(g, meta)
		if err != nil {
			t.Fatal(err)
		}
		return doc.DocumentNamespace
	}
	base := namespace(goldenGraph, goldenMeta)

	bumped := goldenGraph
	bumped.Deps = slices.Clone(goldenGraph.Deps)
	bumped.Deps[6].Version = "2.1"
	bumped.Deps[0].DirectDeps = []string{"base@1.1+build.2", "priv@2.1", "local@3.0"}
	later := goldenMeta
	later.Created = later.Created.Add(time.Second)
	rootBumped := goldenGraph
	rootBumped.Root.Version = "1.2.4"

	tests := []struct {
		name string
		got  string
	}{
		{"dependency version", namespace(bumped, goldenMeta)},
		{"creation time", namespace(goldenGraph, later)},
		{"root version", namespace(rootBumped, goldenMeta)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got == base {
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

func TestToolVersion(t *testing.T) {
	tests := []struct {
		version, creator, tool string
	}{
		{"1.4.0", "Tool: bz-1.4.0", "1.4.0"},
		{"dev", "Tool: bz", ""},
		{"", "Tool: bz", ""},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			meta := Meta{Created: goldenMeta.Created, ToolVersion: tt.version}
			spdx, err := SPDX(Graph{}, meta)
			if err != nil {
				t.Fatal(err)
			}
			cdx, err := CycloneDX(Graph{}, meta)
			if err != nil {
				t.Fatal(err)
			}
			if got := spdx.CreationInfo.Creators; !slices.Equal(got, []string{tt.creator}) {
				t.Errorf("SPDX creators = %q, want [%q]", got, tt.creator)
			}
			if got := cdx.Metadata.Tools[0].Version; got != tt.tool {
				t.Errorf("CycloneDX tool version = %q, want %q", got, tt.tool)
			}
		})
	}
}
