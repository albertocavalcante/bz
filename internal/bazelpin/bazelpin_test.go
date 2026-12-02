package bazelpin

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRead(t *testing.T) {
	tests := []struct {
		name                string
		env                 map[string]string
		bazeliskrc, version string
		homerc              string
		want                Pin
	}{
		{name: "nothing pins a version"},
		{name: ".bazelversion", version: "8.4.1\n# a comment\n", want: Pin{Version: "8.4.1", Source: SourceBazelversion, Path: "{ws}/.bazelversion"}},
		{name: "empty .bazelversion", version: " \n8.4.1\n"},
		{name: ".bazeliskrc beats .bazelversion", bazeliskrc: "USE_BAZEL_VERSION=8.4.0\n", version: "8.4.1",
			want: Pin{Version: "8.4.0", Source: SourceBazeliskrc, Path: "{ws}/.bazeliskrc"}},
		{name: "home .bazeliskrc beats .bazelversion", homerc: "USE_BAZEL_VERSION=8.0.0\n", version: "7.4.1",
			want: Pin{Version: "8.0.0", Source: SourceBazeliskrc, Path: "{home}/.bazeliskrc"}},
		{name: "workspace .bazeliskrc beats the home one", homerc: "USE_BAZEL_VERSION=8.0.0\n", bazeliskrc: "USE_BAZEL_VERSION=9.0.0\n",
			want: Pin{Version: "9.0.0", Source: SourceBazeliskrc, Path: "{ws}/.bazeliskrc"}},
		{name: "home value fills in what the workspace file lacks", homerc: "USE_BAZEL_VERSION=8.0.0\n", bazeliskrc: "# nothing\n",
			want: Pin{Version: "8.0.0", Source: SourceBazeliskrc, Path: "{home}/.bazeliskrc"}},
		{name: "environment beats .bazeliskrc", env: map[string]string{"USE_BAZEL_VERSION": "7.4.1"}, homerc: "USE_BAZEL_VERSION=8.0.0", bazeliskrc: "USE_BAZEL_VERSION=8.4.0", version: "8.4.1",
			want: Pin{Version: "7.4.1", Source: SourceEnv}},
		{name: "an empty .bazeliskrc value falls through", bazeliskrc: "USE_BAZEL_VERSION=\n", version: "8.4.1",
			want: Pin{Version: "8.4.1", Source: SourceBazelversion, Path: "{ws}/.bazelversion"}},
		{name: "parsed as Bazelisk does", bazeliskrc: "# USE_BAZEL_VERSION=1.0.0\nnot a setting\n USE_BAZEL_VERSION = 7.0.0 \r\nUSE_BAZEL_VERSION=8.0.0=x\r\n",
			want: Pin{Version: "8.0.0=x", Source: SourceBazeliskrc, Path: "{ws}/.bazeliskrc"}},
		{name: "download host chosen by the repository", bazeliskrc: "BAZELISK_FORMAT_URL=https://dl.example/%v/bazel-%v-%o-%m%e\nBAZELISK_BASE_URL=https://dl.example\n", version: "8.4.1",
			want: Pin{Version: "8.4.1", Source: SourceBazelversion, Path: "{ws}/.bazelversion", DownloadKeys: []string{"BAZELISK_BASE_URL", "BAZELISK_FORMAT_URL"}, DownloadFile: "{ws}/.bazeliskrc"}},
		{name: "the environment overrides the download host", env: map[string]string{"BAZELISK_BASE_URL": "https://mine.example"}, bazeliskrc: "BAZELISK_BASE_URL=https://dl.example\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, k := range []string{"USE_BAZEL_VERSION", "BAZELISK_BASE_URL", "BAZELISK_FORMAT_URL"} {
				t.Setenv(k, tt.env[k])
			}
			home, ws := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			write(t, filepath.Join(home, ".bazeliskrc"), tt.homerc)
			write(t, filepath.Join(ws, ".bazeliskrc"), tt.bazeliskrc)
			write(t, filepath.Join(ws, ".bazelversion"), tt.version)
			want := tt.want
			want.Path = strings.NewReplacer("{ws}", ws, "{home}", home).Replace(want.Path)
			want.DownloadFile = strings.NewReplacer("{ws}", ws).Replace(want.DownloadFile)

			got, err := Read(ws)

			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

// Bazelisk finds both files in the nearest ancestor that has one.
func TestRead_WalksUp(t *testing.T) {
	t.Setenv("USE_BAZEL_VERSION", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b")
	require.NoError(t, os.MkdirAll(deep, 0o755))
	write(t, filepath.Join(root, ".bazelversion"), "7.4.1\n")
	write(t, filepath.Join(root, "a", ".bazelversion"), "8.0.0\n")
	write(t, filepath.Join(root, ".bazeliskrc"), "USE_BAZEL_VERSION=9.0.0\n")

	got, err := Read(deep)
	require.NoError(t, err)
	assert.Equal(t, Pin{Version: "9.0.0", Source: SourceBazeliskrc, Path: filepath.Join(root, ".bazeliskrc")}, got)

	require.NoError(t, os.Remove(filepath.Join(root, ".bazeliskrc")))
	got, err = Read(deep)
	require.NoError(t, err)
	assert.Equal(t, Pin{Version: "8.0.0", Source: SourceBazelversion, Path: filepath.Join(root, "a", ".bazelversion")}, got)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if content != "" {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
}

func TestRead_UnreadableFileIsAnError(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions do not stop this user")
	}
	t.Setenv("USE_BAZEL_VERSION", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	for _, name := range []string{".bazeliskrc", ".bazelversion"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			require.NoError(t, os.WriteFile(path, []byte("8.4.1\n"), 0o000))

			_, err := Read(dir)

			require.ErrorIs(t, err, os.ErrPermission)
			assert.ErrorContains(t, err, path)
		})
	}
}

// A .bazeliskrc or .bazelversion that is not a readable file is an error that
// names it, in the workspace and in the home directory.
func TestRead_DirectoryInsteadOfFileIsAnError(t *testing.T) {
	t.Setenv("USE_BAZEL_VERSION", "")
	for _, tc := range []struct{ name, in string }{
		{".bazeliskrc", "workspace"}, {".bazelversion", "workspace"}, {".bazeliskrc", "home"},
	} {
		t.Run(tc.in+" "+tc.name, func(t *testing.T) {
			home, ws := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			dir := ws
			if tc.in == "home" {
				dir = home
			}
			path := filepath.Join(dir, tc.name)
			require.NoError(t, os.Mkdir(path, 0o755))

			_, err := Read(ws)

			require.Error(t, err)
			assert.ErrorContains(t, err, path)
		})
	}
}
