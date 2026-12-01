package modulearg

import "testing"

func TestParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input       string
		wantName    string
		wantVersion string
	}{
		{input: "rules_go@0.50.1", wantName: "rules_go", wantVersion: "0.50.1"},
		{input: "rules_go", wantName: "rules_go", wantVersion: ""},
		{input: "@scope/pkg", wantName: "@scope/pkg", wantVersion: ""},
		{input: "@scope/pkg@1.2.3", wantName: "@scope/pkg", wantVersion: "1.2.3"},
		{input: "pkg@1.0.0-rc1", wantName: "pkg", wantVersion: "1.0.0-rc1"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()
			gotName, gotVersion := Parse(tt.input)
			if gotName != tt.wantName || gotVersion != tt.wantVersion {
				t.Fatalf("Parse(%q) = (%q, %q), want (%q, %q)", tt.input, gotName, gotVersion, tt.wantName, tt.wantVersion)
			}
		})
	}
}

func TestParseStrict(t *testing.T) {
	t.Parallel()

	const help = "\nhelp: write <module> or <module>@<version>, for example rules_go@0.50.1"
	tests := []struct {
		name        string
		input       string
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
		{name: "missing version", input: "a@", wantErr: `invalid module argument "a@": version is missing after '@'` + help},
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
			name, version, err := ParseStrict(tt.input)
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
