package editdist

import "testing"

func TestDistance(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		a        string
		b        string
		expected int
	}{
		{
			name:     "identical strings",
			a:        "rules_go",
			b:        "rules_go",
			expected: 0,
		},
		{
			name:     "single character difference",
			a:        "rule_go",
			b:        "rules_go",
			expected: 1,
		},
		{
			name:     "two character difference",
			a:        "rulz_python",
			b:        "rules_python",
			expected: 2,
		},
		{
			name:     "empty string",
			a:        "",
			b:        "test",
			expected: 4,
		},
		{
			name:     "both empty",
			a:        "",
			b:        "",
			expected: 0,
		},
		{
			name:     "completely different",
			a:        "abc",
			b:        "xyz",
			expected: 3,
		},
		{
			name:     "case sensitive",
			a:        "Rules_Go",
			b:        "rules_go",
			expected: 2,
		},
		{
			name:     "transposition",
			a:        "ruels_go",
			b:        "rules_go",
			expected: 2, // Levenshtein treats transposition as 2 ops
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := Distance(tt.a, tt.b)
			if result != tt.expected {
				t.Errorf("Distance(%q, %q) = %d, want %d", tt.a, tt.b, result, tt.expected)
			}
		})
	}
}
