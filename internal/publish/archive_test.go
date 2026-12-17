package publish

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"testing"

	"github.com/albertocavalcante/bz/internal/coord"
)

func releaseArchive(t *testing.T, path, content string) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for _, entry := range []struct{ path, body string }{
		{"dist/examples/MODULE.bazel", `module(name = "example")`},
		{path, content},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: entry.path, Size: int64(len(entry.body)), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, entry.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestInspectArchive(t *testing.T) {
	const manifest = "# release\r\nmodule(name = 'rules_demo')\r\n"
	for _, tc := range []struct{ prefix, path string }{
		{"", "MODULE.bazel"},
		{"dist", "dist/MODULE.bazel"},
		{"dist/lib", "dist/lib/MODULE.bazel"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			raw := releaseArchive(t, tc.path, manifest)
			file, err := InspectArchive(bytes.NewReader(raw), "rules_demo", tc.prefix)
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(raw)
			if string(file.Data) != manifest || file.Integrity != "sha256-"+base64.StdEncoding.EncodeToString(digest[:]) {
				t.Fatalf("got %+v", file)
			}
		})
	}
}

func TestArchiveSelection(t *testing.T) {
	raw := releaseArchive(t, "dist/MODULE.bazel", `module(name="rules_demo")`)
	for _, tc := range []struct {
		name, module, prefix string
		want                 error
	}{
		{"invalid module", "../bad", "dist", coord.ErrInvalidModuleName},
		{"missing root", "example", "", fs.ErrNotExist},
		{"missing prefix", "rules_demo", "lib", fs.ErrNotExist},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := InspectArchive(bytes.NewReader(raw), tc.module, tc.prefix)
			if !errors.Is(err, tc.want) || file.Data != nil || file.Integrity != "" {
				t.Fatalf("got %+v, %v, want %v", file, err, tc.want)
			}
		})
	}
	for _, prefix := range []string{"dist/../dist", "/dist", "dist/", "./dist"} {
		if _, err := InspectArchive(bytes.NewReader(raw), "rules_demo", prefix); err == nil {
			t.Errorf("accepted ambiguous prefix %q", prefix)
		}
	}
}

func TestArchiveIdentity(t *testing.T) {
	for _, tc := range []struct{ name, manifest, want string }{
		{"wrong name", `module(name="other")`, `dist/MODULE.bazel: module name "other" does not match "rules_demo"`},
		{"missing declaration", `bazel_dep(name="other", version="1.0")`, `dist/MODULE.bazel: expected one module() declaration, found 0`},
		{"duplicate declaration", "module(name='other')\nmodule(name='rules_demo')", `dist/MODULE.bazel: expected one module() declaration, found 2`},
		{"missing name", `module(version="1.0")`, `dist/MODULE.bazel: module() requires a literal name for publication`},
		{"computed name", `module(name="rules_" + "demo")`, `dist/MODULE.bazel: module() requires a literal name for publication`},
		{"duplicate name", `module(name="other", name="rules_demo")`, `dist/MODULE.bazel:1:22: module: duplicate keyword argument: name`},
		{"syntax", `module(`, `dist/MODULE.bazel:2:1: syntax error
  help: a bracket or string is still open at the end of the file, or a ',' is missing: check the last statement`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := releaseArchive(t, "dist/MODULE.bazel", tc.manifest)
			file, err := InspectArchive(bytes.NewReader(raw), "rules_demo", "dist")
			if err == nil || err.Error() != tc.want || file.Data != nil || file.Integrity != "" {
				t.Fatalf("got %+v, %v, want %q", file, err, tc.want)
			}
		})
	}
}

func FuzzArchiveIdentity(f *testing.F) {
	f.Add([]byte("module(\n    name = \"rules_bz_demo\",\n    version = \"1.2.3\",\n)\n"))
	f.Add([]byte("module(name='other')\nmodule(name='rules_bz_demo')"))
	f.Add([]byte("module(name=NAME)"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			t.Skip()
		}
		before := bytes.Clone(data)
		_, firstErr := parseIdentity("MODULE.bazel", data, "rules_bz_demo")
		_, otherErr := parseIdentity("MODULE.bazel", data, "other")
		if firstErr == nil && otherErr == nil {
			t.Fatal("same archive accepted for two module names")
		}
		if !bytes.Equal(data, before) {
			t.Fatal("identity check modified the manifest")
		}
	})
}
