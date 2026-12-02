package bazelpin

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRead(t *testing.T) {
	tests := []struct {
		name                string
		env                 map[string]string
		bazeliskrc, version string
		want                Pin
	}{
		{name: "nothing pins a version"},
		{name: ".bazelversion", version: "8.4.1\n# a comment\n", want: Pin{Version: "8.4.1", Source: ".bazelversion"}},
		{name: "empty .bazelversion", version: " \n8.4.1\n"},
		{name: ".bazeliskrc beats .bazelversion", bazeliskrc: "USE_BAZEL_VERSION=8.4.0\n", version: "8.4.1",
			want: Pin{Version: "8.4.0", Source: ".bazeliskrc"}},
		{name: "environment beats .bazeliskrc", env: map[string]string{"USE_BAZEL_VERSION": "7.4.1"}, bazeliskrc: "USE_BAZEL_VERSION=8.4.0", version: "8.4.1",
			want: Pin{Version: "7.4.1", Source: "USE_BAZEL_VERSION"}},
		{name: "an empty .bazeliskrc value falls through", bazeliskrc: "USE_BAZEL_VERSION=\n", version: "8.4.1",
			want: Pin{Version: "8.4.1", Source: ".bazelversion"}},
		{name: "parsed as Bazelisk does", bazeliskrc: "# USE_BAZEL_VERSION=1.0.0\nnot a setting\n USE_BAZEL_VERSION = 7.0.0 \r\nUSE_BAZEL_VERSION=8.0.0=x\r\n",
			want: Pin{Version: "8.0.0=x", Source: ".bazeliskrc"}},
		{name: "download host chosen by the repository", bazeliskrc: "BAZELISK_FORMAT_URL=https://dl.example/%v/bazel-%v-%o-%m%e\nBAZELISK_BASE_URL=https://dl.example\n", version: "8.4.1",
			want: Pin{Version: "8.4.1", Source: ".bazelversion", DownloadKeys: []string{"BAZELISK_BASE_URL", "BAZELISK_FORMAT_URL"}}},
		{name: "the environment overrides the download host", env: map[string]string{"BAZELISK_BASE_URL": "https://mine.example"}, bazeliskrc: "BAZELISK_BASE_URL=https://dl.example\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, k := range []string{"USE_BAZEL_VERSION", "BAZELISK_BASE_URL", "BAZELISK_FORMAT_URL"} {
				t.Setenv(k, tt.env[k])
			}
			dir := t.TempDir()
			if tt.bazeliskrc != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".bazeliskrc"), []byte(tt.bazeliskrc), 0o644))
			}
			if tt.version != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".bazelversion"), []byte(tt.version), 0o644))
			}

			got, err := Read(dir)

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestRead_UnreadableFileIsAnError(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions do not stop this user")
	}
	t.Setenv("USE_BAZEL_VERSION", "")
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
