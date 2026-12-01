package resolve

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/go-bzlmod/bazeltools"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/registry"
)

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

			got, note, err := bazelVersion(tt.flag, "--bazel-version", dir)

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantNote, note)
		})
	}
}

// A release with no MODULE.tools data: the help names the caller's flag, or
// the files when the command has none; through the flag itself it is an error.
func TestBazelVersionUnknownRelease(t *testing.T) {
	known := bazeltools.SupportedVersions()
	latest := known[len(known)-1]
	problem := `.bazelversion names Bazel "1.0.0", for which bz has no MODULE.tools data (it has ` + known[0] + " to " + latest + ")"
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".bazelversion"), []byte("1.0.0\n"), 0o644))
	t.Setenv("USE_BAZEL_VERSION", "")

	for flagName, help := range map[string]string{
		"--bazel-version": "pass --bazel-version with a release such as " + latest,
		"--release":       "pass --release with a release such as " + latest,
		"":                "set USE_BAZEL_VERSION or .bazelversion to a release such as " + latest,
	} {
		got, note, err := bazelVersion("", flagName, dir)
		require.NoError(t, err)
		assert.Empty(t, got)
		assert.Equal(t, "note: "+problem+"\n"+
			"  bazel_tools' dependencies are left out, so some modules may be listed at lower versions than Bazel selects\n"+
			"  help: "+help+"\n", note, "flag name %q", flagName)
	}

	for _, flagName := range []string{"--bazel-version", "--release"} {
		_, _, err := bazelVersion("1.0.0", flagName, dir)
		require.EqualError(t, err, flagName+` names Bazel "1.0.0", for which bz has no MODULE.tools data (it has `+
			known[0]+" to "+latest+")\nhelp: pass a release such as "+latest)
	}
}

// Offline, the implicit default registry is served from bz's cache, but a
// registry the user named is refused: cache entries do not record their
// registry.
func TestResolverRegistryOffline(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home)
	for k, v := range map[string]string{
		"HOME": home, "USERPROFILE": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"BZ_OFFLINE": "", "BZ_PREFER_OFFLINE": "", "BZ_REGISTRY": "",
	} {
		t.Setenv(k, v)
	}
	cli.Global = cli.Options{Offline: true}
	cli.ResetCachedConfig()
	t.Cleanup(func() { cli.Global = cli.Options{}; cli.ResetCachedConfig() })
	cacheDir := filepath.Join(home, ".cache", "bz")
	require.NoError(t, os.MkdirAll(cacheDir, 0o755))
	const registryURL = "https://registry.example"
	reg, err := registry.New(registryURL)
	require.NoError(t, err)

	_, _, err = resolverRegistry("sbom", true, reg, registryURL)
	require.EqualError(t, err, "'bz sbom' requires network access and cannot run in offline mode\n"+
		"note: offline mode is set by flag --offline\nhelp: run it without --offline")

	resolverURL, dir, err := resolverRegistry("sbom", false, reg, registryURL)
	require.NoError(t, err)
	assert.Equal(t, cacheDir, dir)
	assert.Equal(t, fileURL(cacheDir), resolverURL)
}
