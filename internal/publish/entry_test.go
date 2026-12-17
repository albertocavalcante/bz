package publish

import (
	"bytes"
	"maps"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/coord"
	"github.com/albertocavalcante/bz/internal/registry"
)

func TestCompare(t *testing.T) {
	t.Parallel()
	const version = "1.2.3"
	manifest := []byte("module(name = \"demo\", version = \"1.2.3\")\n")
	source := []byte("{\"url\":\"https://example.org/demo.tar.gz\"}\n")
	plain := map[string][]byte{"MODULE.bazel": manifest, "source.json": source}
	indexed := &registry.Metadata{Versions: []string{"1.0", version}}
	earlier := &registry.Metadata{Versions: []string{"1.0"}}
	bcr := maps.Clone(plain)
	bcr["presubmit.yml"] = []byte("tasks: {}\n")
	changed := maps.Clone(plain)
	changed["source.json"] = bytes.TrimSpace(source)
	emptyExtra := maps.Clone(plain)
	emptyExtra["presubmit.yml"] = nil
	invalid := maps.Clone(plain)
	invalid["../metadata.json"] = []byte("{}")

	for _, tc := range []struct {
		name     string
		metadata *registry.Metadata
		files    map[string][]byte
		proposed map[string][]byte
		want     State
		err      error
	}{
		{"empty index", nil, nil, plain, New, nil},
		{"new version", earlier, nil, bcr, New, nil},
		{"identical without metadata", nil, plain, plain, Unchanged, nil},
		{"identical with other versions", indexed, bcr, bcr, Unchanged, nil},
		{"empty directory", nil, map[string][]byte{}, plain, "", ErrIncomplete},
		{"manifest alone", nil, map[string][]byte{"MODULE.bazel": manifest}, plain, "", ErrIncomplete},
		{"source alone", nil, map[string][]byte{"source.json": source}, plain, "", ErrIncomplete},
		{"missing directory", indexed, nil, plain, "", ErrIncomplete},
		{"missing version in metadata", earlier, plain, plain, "", ErrIncomplete},
		{"different bytes without metadata", nil, changed, plain, "", ErrConflict},
		{"extra file", indexed, bcr, plain, "", ErrConflict},
		{"missing presubmit", indexed, plain, bcr, "", ErrConflict},
		{"absent file is not empty", nil, plain, emptyExtra, "", ErrConflict},
		{"path outside version", nil, nil, invalid, "", coord.ErrInvalidPath},
		{"alias in metadata", &registry.Metadata{Versions: []string{version + "+linux"}}, nil, plain, "", ErrConflict},
		{"yank outside versions", &registry.Metadata{YankedVersions: map[string]string{version: ""}}, nil, plain, "", ErrYanked},
		{"yank takes precedence over identical files", &registry.Metadata{YankedVersions: map[string]string{version + "+ci": "broken"}}, plain, plain, "", ErrYanked},
		{"missing candidate source", nil, nil, map[string][]byte{"MODULE.bazel": manifest}, "", ErrIncomplete},
		{"empty candidate manifest", nil, nil, map[string][]byte{"MODULE.bazel": nil, "source.json": source}, "", ErrIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := Snapshot{Metadata: tc.metadata, Files: tc.files}
			got, err := snapshot.Compare("demo", version, tc.proposed)
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestCompareReportsFirstDifference(t *testing.T) {
	t.Parallel()
	current := Snapshot{Files: map[string][]byte{"MODULE.bazel": []byte("old"), "source.json": []byte("old")}}
	proposed := map[string][]byte{"MODULE.bazel": []byte("new"), "source.json": []byte("new")}
	_, err := current.Compare("demo", "1", proposed)
	require.EqualError(t, err, `registry version conflict: demo@1 differs at "MODULE.bazel"`)
	require.Equal(t, []byte("old"), current.Files["MODULE.bazel"])
	require.Equal(t, []byte("new"), proposed["MODULE.bazel"])
}

func TestCompareRefusesUnsupportedLayout(t *testing.T) {
	t.Parallel()
	for _, names := range [][]string{
		{"patches", "patches/fix.patch"},
		{"patches/fix.patch", "patches"},
		{"module.bazel"},
	} {
		files := map[string][]byte{"MODULE.bazel": []byte("module()"), "source.json": []byte("{}")}
		for _, name := range names {
			files[name] = []byte("extra")
		}
		state, err := (Snapshot{}).Compare("demo", "1", files)
		require.ErrorIs(t, err, coord.ErrInvalidPath)
		require.Empty(t, state)
	}
}

func TestCompareCoordinates(t *testing.T) {
	t.Parallel()
	snapshot := Snapshot{}
	_, err := snapshot.Compare("../demo", "1", nil)
	require.ErrorIs(t, err, coord.ErrInvalidModuleName)
	_, err = snapshot.Compare("demo", "bad version", nil)
	require.ErrorIs(t, err, coord.ErrInvalidVersion)
	_, err = snapshot.Compare("demo", "1+ci", nil)
	require.ErrorIs(t, err, ErrConflict)
}
