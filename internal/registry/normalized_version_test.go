package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/albertocavalcante/bz/internal/testutil"
)

// Bazel 9.3.3 builds registry URLs from Version.toString(), the normalized
// form without build metadata (IndexRegistry.constructModuleFileUrl).
func TestNormalizeVersion(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"1.1.0":            "1.1.0",
		"1.1.0+previous":   "1.1.0",
		"1.0-rc1+build.5":  "1.0-rc1",
		"snapshot+b":       "snapshot",
		"1.2":              "1.2",
		"":                 "",
		"1_2":              "1_2", // not a Bazel version: unchanged
		"1.0.0+bad/../esc": "1.0.0+bad/../esc",
	} {
		if got := NormalizeVersion(in); got != want {
			t.Errorf("NormalizeVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHasVersionIgnoresBuildMetadata(t *testing.T) {
	t.Parallel()
	versions := []string{"1.0.0", "2.0.0+x"}
	for v, want := range map[string]bool{"1.0.0+previous": true, "2.0.0": true, "2.0.0+y": true, "3.0.0": false, "1.0": false} {
		if got := HasVersion(versions, v); got != want {
			t.Errorf("HasVersion(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestFileRegistryReadsTheNormalizedVersionDirectory(t *testing.T) {
	t.Parallel()
	root := testutil.SetupTestRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.1.0"}, License: "MIT"},
	})
	reg := NewFileRegistry(root)
	ctx := context.Background()
	if _, err := reg.GetModuleBazel(ctx, "a", "1.1.0+previous"); err != nil {
		t.Errorf("GetModuleBazel(1.1.0+previous) = %v, want the 1.1.0 file", err)
	}
	if _, err := reg.GetSource(ctx, "a", "1.1.0+previous"); err != nil {
		t.Errorf("GetSource(1.1.0+previous) = %v, want the 1.1.0 file", err)
	}
	if _, err := reg.GetVersionFile(ctx, "a", "1.1.0+previous", "MODULE.bazel"); err != nil {
		t.Errorf("GetVersionFile(1.1.0+previous) = %v, want the 1.1.0 file", err)
	}
}

func TestHTTPRegistryRequestsTheNormalizedVersion(t *testing.T) {
	t.Parallel()
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/modules/a/metadata.json" {
			w.Write([]byte(`{"versions": ["1.1.0"]}`))
			return
		}
		w.Write([]byte(`module(name = "a", version = "1.1.0")`))
	}))
	defer server.Close()
	reg := NewHTTPRegistry(server.URL)
	if _, err := reg.GetModuleBazel(context.Background(), "a", "1.1.0+previous"); err != nil {
		t.Fatal(err)
	}
	want := []string{"/modules/a/metadata.json", "/modules/a/1.1.0/MODULE.bazel"}
	if len(paths) != len(want) || paths[0] != want[0] || paths[1] != want[1] {
		t.Errorf("requested %v, want %v", paths, want)
	}
}
