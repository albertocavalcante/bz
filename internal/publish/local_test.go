package publish

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/registry"
)

func TestCheckLocal(t *testing.T) {
	t.Parallel()
	const manifest = "module(name = \"demo\", version = \"1\")\n"
	const source = "{\"url\":\"https://example.org/archive.tar.gz\"}\n"
	plain := map[string][]byte{"MODULE.bazel": []byte(manifest), "source.json": []byte(source)}
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  State
		err   error
	}{
		{"empty registry", nil, New, nil},
		{"other release", map[string]string{"metadata.json": `{"versions":["0"]}`}, New, nil},
		{"minimal", map[string]string{"1/MODULE.bazel": manifest, "1/source.json": source}, Unchanged, nil},
		{"curated fields", map[string]string{"1/MODULE.bazel": manifest, "1/source.json": source, "metadata.json": `{"homepage":"custom","versions":["1"],"extra":1}`}, Unchanged, nil},
		{"metadata alone", map[string]string{"metadata.json": `{"versions":["1"]}`}, "", ErrIncomplete},
		{"missing source", map[string]string{"1/MODULE.bazel": manifest}, "", ErrIncomplete},
		{"yanked", map[string]string{"metadata.json": `{"versions":[],"yanked_versions":{"1":"broken"}}`}, "", ErrYanked},
		{"unindexed alias", map[string]string{"1+old/MODULE.bazel": manifest}, "", ErrConflict},
		{"different bytes", map[string]string{"1/MODULE.bazel": manifest, "1/source.json": source + " "}, "", ErrConflict},
		{"unexpected file", map[string]string{"1/MODULE.bazel": manifest, "1/source.json": source, "1/other": "saved"}, "", ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range tc.files {
				file := filepath.Join(dir, "modules", "demo", name)
				require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
				require.NoError(t, os.WriteFile(file, []byte(body), 0o644))
			}
			root, err := os.OpenRoot(dir)
			require.NoError(t, err)
			defer root.Close()
			got, err := CheckLocal(root, "demo", "1", plain)
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.want, got)
			for name, body := range tc.files {
				data, err := root.ReadFile("modules/demo/" + name)
				require.NoError(t, err)
				require.Equal(t, body, string(data))
			}
			if tc.files == nil {
				_, err := root.Stat("modules")
				require.ErrorIs(t, err, fs.ErrNotExist)
			}
		})
	}
}

func TestCheckLocalDoesNotInferAbsenceFromErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	plain := map[string][]byte{"MODULE.bazel": []byte("module()"), "source.json": []byte("{}")}
	_, err = CheckLocal(root, "../demo", "1", plain)
	require.ErrorIs(t, err, coord.ErrInvalidModuleName)
	require.NoError(t, root.MkdirAll("modules/demo/1", 0o755))
	got, err := CheckLocal(root, "demo", "1", plain)
	require.ErrorIs(t, err, ErrIncomplete)
	require.Empty(t, got)
	require.NoError(t, root.Remove("modules/demo/1"))
	const file = "modules/demo/metadata.json"
	for _, invalid := range []string{"{", "null", `{"versions":1}`} {
		require.NoError(t, root.WriteFile(file, []byte(invalid), 0o644))
		got, err = CheckLocal(root, "demo", "1", plain)
		require.Error(t, err)
		require.Empty(t, got)
	}
	require.NoError(t, root.Remove(file))
	require.NoError(t, root.Mkdir(file, 0o755))
	_, err = CheckLocal(root, "demo", "1", plain)
	require.Error(t, err)
	require.False(t, errors.Is(err, fs.ErrNotExist))
}

func TestCheckLocalRefusesOversizedSource(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	require.NoError(t, root.MkdirAll("modules/demo/1", 0o755))
	f, err := root.Create("modules/demo/1/source.json")
	require.NoError(t, err)
	require.NoError(t, f.Truncate(registry.MaxFileBytes+1))
	require.NoError(t, f.Close())
	_, err = CheckLocal(root, "demo", "1", map[string][]byte{"MODULE.bazel": []byte("module()"), "source.json": []byte("{}")})
	require.ErrorContains(t, err, "byte limit")
}

func TestCheckLocalRefusesDanglingLinks(t *testing.T) {
	t.Parallel()
	for _, link := range []string{"modules", "modules/demo", "modules/demo/metadata.json", "modules/demo/1", "modules/demo/1/source.json"} {
		t.Run(link, func(t *testing.T) {
			dir := t.TempDir()
			name := filepath.Join(dir, link)
			require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o755))
			require.NoError(t, os.Symlink("missing", name))
			root, err := os.OpenRoot(dir)
			require.NoError(t, err)
			defer root.Close()
			state, err := CheckLocal(root, "demo", "1", map[string][]byte{"MODULE.bazel": []byte("module()"), "source.json": []byte("{}")})
			require.Error(t, err)
			require.Empty(t, state)
			target, err := os.Readlink(name)
			require.NoError(t, err)
			require.Equal(t, "missing", target)
		})
	}
}

func TestCheckLocalCaseAlias(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ actual, requested string }{
		{"Modules", "modules"},
		{"modules/Demo", "modules/demo"},
		{"modules/demo/V1", "modules/demo/v1"},
		{"modules/demo/Metadata.json", "modules/demo/metadata.json"},
	} {
		t.Run(tc.actual, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			require.NoError(t, err)
			defer root.Close()
			if tc.requested == "modules/demo/metadata.json" {
				require.NoError(t, root.MkdirAll("modules/demo", 0o755))
				require.NoError(t, root.WriteFile(tc.actual, []byte(`{"versions":[]}`), 0o644))
			} else {
				require.NoError(t, root.MkdirAll(tc.actual, 0o755))
			}
			_, lookup := root.Lstat(tc.requested)
			state, err := CheckLocal(root, "demo", "v1", map[string][]byte{"MODULE.bazel": []byte("module()"), "source.json": []byte("{}")})
			if errors.Is(lookup, fs.ErrNotExist) {
				require.NoError(t, err)
				require.Equal(t, New, state)
				return
			}
			require.NoError(t, lookup)
			require.ErrorIs(t, err, ErrConflict)
			require.Empty(t, state)
		})
	}
}
