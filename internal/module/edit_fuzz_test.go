package module

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/albertocavalcante/go-bzlmod-ast/label"
	"github.com/bazelbuild/buildtools/build"

	"github.com/albertocavalcante/bz/internal/coord"
)

// FuzzSetDepVersion checks that setDepVersion leaves the input alone, refuses
// only an edit it cannot make, and otherwise changes only the contents of the
// named dependency's version literals. Seeds include real MODULE.bazel files
// from the Bazel Central Registry, in testdata/bcr, with each of their
// dependencies.
func FuzzSetDepVersion(f *testing.F) {
	paths, err := filepath.Glob(filepath.Join("testdata", "bcr", "*.MODULE.bazel"))
	if err != nil || len(paths) == 0 {
		f.Fatalf("no seed files in testdata/bcr: %v", err)
	}
	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			f.Fatal(err)
		}
		deps, err := findDeps(path, src)
		if err != nil || len(deps) == 0 {
			f.Fatalf("%s: %d dependencies, %v", path, len(deps), err)
		}
		for _, d := range deps {
			f.Add(src, d.name, "99.0.0-rc1")
		}
		f.Add(src, "absent", "1.0.0")
		f.Add(src, deps[0].name, "1.0 0")
		f.Add(src, deps[0].name, "A")
	}

	f.Fuzz(func(t *testing.T, src []byte, name, version string) {
		orig := bytes.Clone(src)
		res, _, err := setDepVersion(src, VersionEdit{Name: name, Version: version})
		if !bytes.Equal(src, orig) {
			t.Fatal("input was modified")
		}
		if err != nil {
			if editable(src, name, version) {
				t.Fatalf("edit of %q to %q refused: %v", name, version, err)
			}
			return
		}
		if coord.ValidateVersion(version) != nil {
			t.Fatalf("invalid version %q accepted", version)
		}
		inDeps, err := findDeps("MODULE.bazel", src)
		if err != nil {
			t.Fatalf("input does not parse but edit succeeded: %v", err)
		}
		outDeps, err := findDeps("MODULE.bazel", res)
		if err != nil {
			t.Fatalf("result does not parse: %v", err)
		}
		if got, want := stmtCount(t, res), stmtCount(t, src); got != want {
			t.Fatalf("statement count %d, want %d", got, want)
		}
		if got, want := outside(t, res, outDeps, name), outside(t, src, inDeps, name); got != want {
			t.Fatalf("bytes outside the version literal changed:\n got %q\nwant %q", got, want)
		}
		for _, d := range outDeps {
			if d.name == name && d.version.Value != version {
				t.Fatalf("version literal is %q, want %q", d.version.Value, version)
			}
		}
	})
}

// editable reports whether setDepVersion must accept the edit: the version is
// valid, src parses and validates, and it declares name at least once, always
// with a literal version.
func editable(src []byte, name, version string) bool {
	if coord.ValidateVersion(version) != nil || validate(src) != nil {
		return false
	}
	// The go-bzlmod-ast parser that checks the result accepts fewer versions
	// than Bazel and coord do: apart from 40-character commit hashes, it wants
	// a digit first, after an optional "v", so it refuses "A".
	if _, err := label.NewVersion(version); err != nil {
		return false
	}
	deps, err := findDeps("MODULE.bazel", src)
	if err != nil {
		return false
	}
	found := false
	for _, d := range deps {
		if d.name == name {
			if d.version == nil {
				return false
			}
			found = true
		}
	}
	return found
}

func stmtCount(t *testing.T, src []byte) int {
	t.Helper()
	f, err := build.ParseModule("MODULE.bazel", src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return len(f.Stmt)
}

// outside returns src with the version literals of every dependency called
// name cut out.
func outside(t *testing.T, src []byte, deps []depStmt, name string) string {
	t.Helper()
	var b bytes.Buffer
	pos := 0
	for _, d := range deps {
		if d.name != name || d.version == nil {
			continue
		}
		s, e := d.version.Span()
		b.Write(src[pos:s.Byte])
		pos = e.Byte
	}
	b.Write(src[pos:])
	return b.String()
}
