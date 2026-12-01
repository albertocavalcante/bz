package modulearg

import (
	"strings"
	"testing"

	"github.com/albertocavalcante/bz/internal/coord"
)

func TestParseStrict(t *testing.T) {
	t.Parallel()

	const help = "\nhelp: write <module> or <module>@<version>, for example rules_go@0.50.1"
	tests := []struct {
		name        string
		input       string
		required    bool
		wantName    string
		wantVersion string
		wantErr     string
	}{
		{name: "name and version", input: "rules_go@0.50.1", wantName: "rules_go", wantVersion: "0.50.1"},
		{name: "name only", input: "rules_go", wantName: "rules_go"},
		{name: "prerelease", input: "pkg@1.0.0-rc1", wantName: "pkg", wantVersion: "1.0.0-rc1"},
		{name: "text-first version", input: "x@A", wantName: "x", wantVersion: "A"},
		{name: "trims whitespace", input: "  rules_go@1.0 \n", wantName: "rules_go", wantVersion: "1.0"},
		{name: "empty", input: " ", wantErr: `invalid module argument "": module argument is empty` + help},
		{name: "missing name", input: "@1.0", wantErr: `invalid module argument "@1.0": module name is missing before '@'` + help},
		{name: "two at signs", input: "a@b@c", wantErr: `invalid module argument "a@b@c": more than one '@'` + help},
		{name: "missing version", input: "a@", wantErr: `invalid module argument "a@": version is missing` + help},
		{
			name:     "version required, bare name",
			input:    "rules_python",
			required: true,
			wantErr:  `invalid module argument "rules_python": version is missing` + "\nhelp: write <module>@<version>, for example rules_go@0.50.1",
		},
		{
			name:     "version required, empty version",
			input:    "rules_python@",
			required: true,
			wantErr:  `invalid module argument "rules_python@": version is missing` + "\nhelp: write <module>@<version>, for example rules_go@0.50.1",
		},
		{name: "version required, given", input: "rules_python@1.0.0", required: true, wantName: "rules_python", wantVersion: "1.0.0"},
		{
			name:    "scoped name",
			input:   "@scope/pkg",
			wantErr: `invalid module argument "@scope/pkg": module name is missing before '@'` + help,
		},
		{
			name:    "uppercase name",
			input:   "Rules@1.0",
			wantErr: `invalid module argument "Rules@1.0": invalid module name "Rules": must start with a lowercase letter, end with a lowercase letter or digit, and contain only a-z, 0-9, '.', '-' and '_'` + help,
		},
		{
			name:    "bad version",
			input:   "a@1..0",
			wantErr: `invalid module argument "a@1..0": invalid module version "1..0": release has an empty identifier` + help,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			name, version, err := ParseStrict(tt.input, tt.required)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("ParseStrict(%q) error = %v, want %q", tt.input, err, tt.wantErr)
				}
				return
			}
			if err != nil || name != tt.wantName || version != tt.wantVersion {
				t.Fatalf("ParseStrict(%q) = (%q, %q, %v), want (%q, %q, nil)", tt.input, name, version, err, tt.wantName, tt.wantVersion)
			}
		})
	}
}

func FuzzParseStrict(f *testing.F) {
	for _, seed := range []string{
		"rules_go@0.50.1", "rules_go", "pkg@1.0.0-rc1", "x@A", "  rules_go@1.0 \n", "",
		"@1.0", "a@b@c", "a@", "@scope/pkg", "Rules@1.0", "a@1..0", "protobuf@29.0.bcr.1",
		"bazel_skylib@1.7.1+build.5", "a@1.0\x00", "a@é", "a\x1b[31m@1",
	} {
		f.Add(seed, true)
		f.Add(seed, false)
	}
	f.Fuzz(func(t *testing.T, arg string, required bool) {
		name, version, err := ParseStrict(arg, required)
		if err != nil {
			head, _, _ := strings.Cut(err.Error(), "\nhelp: ")
			for _, c := range head {
				if c < 0x20 || c == 0x7f {
					t.Fatalf("ParseStrict(%q) error has control byte %q: %q", arg, c, head)
				}
			}
			return
		}
		if err := coord.ValidateModuleName(name); err != nil {
			t.Fatalf("ParseStrict(%q) returned name %q rejected by coord: %v", arg, name, err)
		}
		want := name
		if version != "" {
			if err := coord.ValidateVersion(version); err != nil {
				t.Fatalf("ParseStrict(%q) returned version %q rejected by coord: %v", arg, version, err)
			}
			want = name + "@" + version
		}
		if want != strings.TrimSpace(arg) {
			t.Fatalf("ParseStrict(%q) = (%q, %q), which rebuilds to %q", arg, name, version, want)
		}
	})
}

func FuzzParseStrictAcceptsValidCoordinates(f *testing.F) {
	f.Add("rules_go", "0.50.1")
	f.Add("x", "A")
	f.Add("a.b-c_d", "1.0.0-rc.1+build.5")
	f.Fuzz(func(t *testing.T, name, version string) {
		if coord.Validate(name, version) != nil {
			return
		}
		gotName, gotVersion, err := ParseStrict(name+"@"+version, true)
		if err != nil || gotName != name || gotVersion != version {
			t.Fatalf("ParseStrict(%q) = (%q, %q, %v), want (%q, %q, nil)", name+"@"+version, gotName, gotVersion, err, name, version)
		}
	})
}
