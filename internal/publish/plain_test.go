package publish

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"net/url"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/albertocavalcante/go-bcr"
	"github.com/stretchr/testify/require"
)

func TestPlanPlain(t *testing.T) {
	const manifest = "module(\n    name = \"rules_demo\",\n)\n"
	const stamped = "module(\n    name = \"rules_demo\",\n    version = \"1.2.3\",\n)\n"
	for _, tc := range []struct{ name, path, prefix, url, descriptor string }{
		{"nested", "dist/lib/MODULE.bazel", "dist/lib", "https://cdn.example.org/rules-1.2.3.tar.gz", `{
    "url": "https://cdn.example.org/rules-1.2.3.tar.gz",
    "strip_prefix": "dist/lib",
    "integrity": "sha256-DIGEST"
}
`},
		{"root", "MODULE.bazel", "", "https://packages.example.org:8443/artifacts/123", `{
    "url": "https://packages.example.org:8443/artifacts/123",
    "integrity": "sha256-DIGEST",
    "archive_type": "tar.gz"
}
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			require.NoError(t, err)
			defer root.Close()
			raw := releaseArchive(t, tc.path, manifest)
			before := bytes.Clone(raw)
			sum := sha256.Sum256(raw)
			source := []byte(strings.Replace(tc.descriptor, "DIGEST", base64.StdEncoding.EncodeToString(sum[:]), 1))
			want := []Addition{
				{Path: "modules/rules_demo/1.2.3/MODULE.bazel", Data: []byte(stamped), SHA256: sha256.Sum256([]byte(stamped))},
				{Path: "modules/rules_demo/1.2.3/source.json", Data: source, SHA256: sha256.Sum256(source)},
			}
			release := Release{Name: "rules_demo", Version: "1.2.3", URL: tc.url, StripPrefix: tc.prefix}
			for range 2 {
				got, err := PlanPlain(root, release, bytes.NewReader(raw))
				require.NoError(t, err)
				require.Equal(t, want, got)
				require.Equal(t, before, raw)
				_, err = root.Stat("modules")
				require.ErrorIs(t, err, fs.ErrNotExist)
			}
			require.NoError(t, root.MkdirAll("modules/rules_demo/1.2.3", 0o755))
			for _, add := range want {
				require.NoError(t, root.WriteFile(add.Path, add.Data, 0o644))
			}
			retry, err := PlanPlain(root, release, bytes.NewReader(raw))
			require.NoError(t, err)
			require.Empty(t, retry)
		})
	}
}

func TestPlanPlainBlocksIncompleteChanges(t *testing.T) {
	release := Release{Name: "demo", Version: "2", URL: "https://example.org/demo.tgz"}
	raw := releaseArchive(t, "MODULE.bazel", `module(name="demo", version="2")`)
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"catalog needs update", map[string]string{"metadata.json": `{"versions":["1"],"owner":"team"}`},
			"incomplete registry entry: demo@2 needs a metadata.json update"},
		{"yanked", map[string]string{"metadata.json": `{"yanked_versions":{"2":"broken"}}`},
			"version is yanked: demo@2"},
		{"partial", map[string]string{"2/MODULE.bazel": "saved"},
			"incomplete registry entry: demo@2 needs source.json"},
		{"different source", map[string]string{"2/MODULE.bazel": `module(name="demo", version="2")`, "2/source.json": "{}"},
			`registry version conflict: demo@2 differs at "source.json"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			require.NoError(t, err)
			defer root.Close()
			for file, body := range tc.files {
				require.NoError(t, root.MkdirAll(path.Dir("modules/demo/"+file), 0o755))
				require.NoError(t, root.WriteFile("modules/demo/"+file, []byte(body), 0o644))
			}
			got, err := PlanPlain(root, release, bytes.NewReader(raw))
			require.EqualError(t, err, tc.want)
			require.Nil(t, got)
			for file, body := range tc.files {
				data, err := root.ReadFile("modules/demo/" + file)
				require.NoError(t, err)
				require.Equal(t, body, string(data))
			}
		})
	}
}

func TestPlanPlainRejectsUnsafeURLBeforeReading(t *testing.T) {
	for _, raw := range []string{
		"", "file:///tmp/demo.tar.gz", "http://example.org/demo.tgz", "https:///demo.tgz",
		"https://example.org/", "https://example.org:65536/file", "https://example.org/not escaped",
		"https://example.org:/file", "https://example.org:0/file",
		"https://user:secret@example.org/file", "https://example.org/file?signature=secret",
		"https://example.org/file?", "https://example.org/file#secret", "https://example.org/file#",
		"https://example.org/%zzsecret", "https://example.org/file%0a",
	} {
		reader := strings.NewReader("unread")
		got, err := PlanPlain(nil, Release{Name: "demo", Version: "1", URL: raw}, reader)
		require.EqualError(t, err, "source.json: provide an HTTPS archive URL with a host and file path, without credentials, query or fragment")
		require.Nil(t, got)
		require.Equal(t, len("unread"), reader.Len())
	}
}

func FuzzArchiveURL(f *testing.F) {
	f.Add("https://github.com/albertocavalcante/rules_groovy/archive/refs/tags/v0.1.0.tar.gz")
	f.Add("https://example.org/demo.tar.gz?X-Amz-Signature=secret")
	f.Add("https://user@example.org/demo.tgz")
	f.Fuzz(func(t *testing.T, raw string) {
		if !validArchiveURL(raw) {
			return
		}
		data, err := (Release{URL: raw}).sourceJSON("sha256-test")
		require.NoError(t, err)
		var source bcr.Source
		require.NoError(t, json.Unmarshal(data, &source))
		require.Equal(t, raw, source.URL)
		u, err := url.Parse(source.URL)
		require.NoError(t, err)
		require.Equal(t, "https", u.Scheme)
		require.Nil(t, u.User)
		require.NotEmpty(t, u.Hostname())
		require.NotContains(t, raw, "?")
		require.NotContains(t, raw, "#")
	})
}
