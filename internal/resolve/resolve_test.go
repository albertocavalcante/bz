package resolve

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnfetchedOverridesNote(t *testing.T) {
	const consequence = "  their dependencies are missing from this SBOM, and other modules may be listed at lower versions than Bazel selects\n"
	tests := []struct {
		names []string
		want  string
	}{
		{nil, ""},
		{[]string{"a"}, "note: 1 module uses git_override or archive_override, which bz does not fetch: a\n" + consequence},
		{[]string{"a", "b"}, "note: 2 modules use git_override or archive_override, which bz does not fetch: a, b\n" + consequence},
	}
	for _, tt := range tests {
		if got := unfetchedOverridesNote(tt.names); got != tt.want {
			t.Errorf("unfetchedOverridesNote(%q) = %q, want %q", tt.names, got, tt.want)
		}
	}
}

func TestBazelVersion(t *testing.T) {
	tests := []struct {
		name, file, env, flag string
		want, wantNote        string
	}{
		{name: "nothing set"},
		{name: "empty .bazelversion", file: "\n"},
		{name: "exact release", file: "8.4.0\n", want: "8.4.0"},
		{
			name: "release without exact data", file: "9.9.9\n", want: "9.9.9",
			wantNote: `note: .bazelversion names Bazel "9.9.9"; bz has no MODULE.tools data for it and uses the data for 9.1.0, ` +
				"so bazel_tools' dependencies may differ from what Bazel selects\n",
		},
		{
			name: "approximated flag", flag: "8.x", want: "8.x",
			wantNote: `note: --bazel-version names Bazel "8.x"; bz has no MODULE.tools data for it and uses the data for 8.6.0, ` +
				"so bazel_tools' dependencies may differ from what Bazel selects\n",
		},
		{name: "environment", env: "8.4.0", file: "7.4.1\n", want: "8.4.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.file != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".bazelversion"), []byte(tt.file), 0o644))
			}
			t.Setenv("USE_BAZEL_VERSION", tt.env)

			got, note, err := bazelVersion(tt.flag, dir)

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantNote, note)
		})
	}
}
