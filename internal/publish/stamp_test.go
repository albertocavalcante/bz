package publish

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/albertocavalcante/bz/internal/coord"
)

func TestStampModule(t *testing.T) {
	const original = "module(\r\n    name = 'rules_demo',  # keep\r\n    # Version set on release.\r\n)\r\n"
	const want = "module(\r\n    name = 'rules_demo',  # keep\r\n    version = '1.2.0',\r\n    # Version set on release.\r\n)\r\n"
	raw := releaseArchive(t, "dist/MODULE.bazel", original)
	before := bytes.Clone(raw)
	file, err := InspectArchive(bytes.NewReader(raw), "rules_demo", "dist")
	if err != nil {
		t.Fatal(err)
	}

	got, err := StampModule(file.Data, "rules_demo", "1.2.0")
	if err != nil || string(got) != want {
		t.Fatalf("got %q, %v, want %q", got, err, want)
	}
	again, err := StampModule(got, "rules_demo", "1.2.0")
	if err != nil || string(again) != want {
		t.Fatalf("second stamp: %q, %v", again, err)
	}
	next, err := StampModule(got, "rules_demo", "snapshot")
	if err != nil || string(next) != strings.Replace(want, "1.2.0", "snapshot", 1) {
		t.Fatalf("next release: %q, %v", next, err)
	}
	again[0] = '!'
	next[0] = '!'
	if string(got) != want || string(file.Data) != original || !bytes.Equal(raw, before) {
		t.Fatal("stamp changed a previous input")
	}
}

func TestStampModuleRejectsInvalidRelease(t *testing.T) {
	for _, tc := range []struct {
		name, version string
		want          error
	}{
		{"../m", "1.0", coord.ErrInvalidModuleName},
		{"m", "", coord.ErrInvalidVersion},
		{"m", "1..0", coord.ErrInvalidVersion},
		{"m", "1.0+ci", ErrConflict},
	} {
		got, err := StampModule([]byte(`module(name="m")`), tc.name, tc.version)
		if got != nil || !errors.Is(err, tc.want) {
			t.Errorf("%q@%q: got %q, %v, want %v", tc.name, tc.version, got, err, tc.want)
		}
	}
}

func TestStampModuleRefusesAmbiguity(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`module(name="other")`, `MODULE.bazel: module name "other" does not match "m"`},
		{"module(name='m')\nmodule(name='m')", `MODULE.bazel: expected one module() declaration, found 2`},
		{`module(name="m", version=VERSION)`, "MODULE.bazel: module() version must be a string literal"},
		{`module(name="m", **kwargs)`, "MODULE.bazel: module() requires explicit keyword arguments for a version edit"},
		{`module(name="m", version="1", version=VERSION)`, "MODULE.bazel:1:31: module: duplicate keyword argument: version"},
	} {
		src := []byte(tc.src)
		got, err := StampModule(src, "m", "1.0")
		if got != nil || err == nil || err.Error() != tc.want || string(src) != tc.src {
			t.Errorf("%s: got %q, %v, want %q", tc.src, got, err, tc.want)
		}
	}
}
