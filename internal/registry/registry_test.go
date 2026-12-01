package registry

import (
	"testing"
)

func TestPathBuilders(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		fn       func() string
		expected string
	}{
		{
			name:     "ModulePath",
			fn:       func() string { return ModulePath("rules_go") },
			expected: "modules/rules_go",
		},
		{
			name:     "MetadataPath",
			fn:       func() string { return MetadataPath("rules_go") },
			expected: "modules/rules_go/metadata.json",
		},
		{
			name:     "VersionPath",
			fn:       func() string { return VersionPath("rules_go", "0.50.0") },
			expected: "modules/rules_go/0.50.0",
		},
		{
			name:     "ModuleBazelPath",
			fn:       func() string { return ModuleBazelPath("rules_go", "0.50.0") },
			expected: "modules/rules_go/0.50.0/MODULE.bazel",
		},
		{
			name:     "SourcePath",
			fn:       func() string { return SourcePath("rules_go", "0.50.0") },
			expected: "modules/rules_go/0.50.0/source.json",
		},
		{
			name:     "ModulesIndexPath",
			fn:       func() string { return ModulesIndexPath() },
			expected: "modules/index.json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := tt.fn()
			if got != tt.expected {
				t.Errorf("got %q, want %q", got, tt.expected)
			}
		})
	}
}
