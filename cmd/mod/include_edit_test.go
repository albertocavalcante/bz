package mod

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/testutil"
)

// includeWorkspace writes files (slash paths) in a temp workspace, makes it the
// working directory and returns its path.
func includeWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}
	t.Chdir(dir)
	return dir
}

func readRel(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	require.NoError(t, err)
	return string(b)
}

func useRegistry(t *testing.T, mods map[string]testutil.TestModule) {
	t.Helper()
	old := cli.Global.Registry
	cli.Global.Registry = testutil.SetupTestRegistry(t, mods)
	t.Cleanup(func() { cli.Global.Registry = old })
	updateDryRun = false
	rmDryRun = false
}

const (
	rootWithInclude = "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0.0\")\ninclude(\"//d:x.MODULE.bazel\")\ninclude(\"//d:y.MODULE.bazel\")\n"
)

func TestRm_EditsOnlyTheDeclaringIncludedFile(t *testing.T) {
	x := "# keep me\r\nbazel_dep(name = \"b\", version = \"1\") # why\r\nbazel_dep(name = \"c\", version = \"2\")"
	dir := includeWorkspace(t, map[string]string{
		"MODULE.bazel":     rootWithInclude,
		"d/x.MODULE.bazel": x,
		"d/y.MODULE.bazel": "bazel_dep(name = \"e\", version = \"3\")\n",
	})
	var out bytes.Buffer
	rmCmd.SetOut(&out)
	t.Cleanup(func() { rmCmd.SetOut(os.Stdout) })

	require.NoError(t, rmCmd.RunE(rmCmd, []string{"b"}))

	assert.Equal(t, "# keep me\r\nbazel_dep(name = \"c\", version = \"2\")", readRel(t, dir, "d/x.MODULE.bazel"))
	assert.Equal(t, rootWithInclude, readRel(t, dir, "MODULE.bazel"))
	assert.Equal(t, "bazel_dep(name = \"e\", version = \"3\")\n", readRel(t, dir, "d/y.MODULE.bazel"))
	assert.Equal(t, "Removed b (from d/x.MODULE.bazel)\n", out.String())
}

func TestRm_RefusesFileIncludedTwice(t *testing.T) {
	files := map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1\")\n",
	}
	dir := includeWorkspace(t, files)

	err := rmCmd.RunE(rmCmd, []string{"b"})
	require.EqualError(t, err, "d/x.MODULE.bazel:1:1 (included at MODULE.bazel:3:1): the repo name \"b\" is already used by the bazel_dep at d/x.MODULE.bazel:1:1 (included at MODULE.bazel:2:1)\n"+
		"  note: Bazel rejects a repo name used by two bazel_dep() calls\n"+
		"  help: include the file only once")

	for name, want := range files {
		assert.Equal(t, want, readRel(t, dir, name), name)
	}
}

func TestRm_NodepFileIncludedTwiceIsEditedAndReportedOnce(t *testing.T) {
	dir := includeWorkspace(t, map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1\", repo_name = None)\nbazel_dep(name = \"c\", version = \"2\", repo_name = None)\n",
	})
	var out bytes.Buffer
	rmCmd.SetOut(&out)
	t.Cleanup(func() { rmCmd.SetOut(os.Stdout) })

	require.NoError(t, rmCmd.RunE(rmCmd, []string{"b"}))

	assert.Equal(t, "Removed b (from d/x.MODULE.bazel)\n", out.String())
	assert.Equal(t, "bazel_dep(name = \"c\", version = \"2\", repo_name = None)\n", readRel(t, dir, "d/x.MODULE.bazel"))
}

func TestRm_DryRunReportsNodepFileIncludedTwiceOnce(t *testing.T) {
	includeWorkspace(t, map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1\", repo_name = None)\n",
	})
	var out bytes.Buffer
	rmCmd.SetOut(&out)
	rmDryRun = true
	t.Cleanup(func() { rmCmd.SetOut(os.Stdout); rmDryRun = false })

	require.NoError(t, rmCmd.RunE(rmCmd, []string{"b"}))

	assert.Equal(t, "Would remove b (d/x.MODULE.bazel line 1)\n", out.String())
}

func TestRmAndUpdate_RefuseDependencyDeclaredInTwoFiles(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"b": {Versions: []string{"1.0.0", "2.0.0"}}})
	files := map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\nbazel_dep(name = \"b\", version = \"1.0.0\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1.0.0\", repo_name = \"b_again\")\n",
	}
	dir := includeWorkspace(t, files)

	err := rmCmd.RunE(rmCmd, []string{"b"})
	require.ErrorContains(t, err, "MODULE.bazel:2")
	require.ErrorContains(t, err, "d/x.MODULE.bazel:1")
	err = updateCmd.RunE(updateCmd, []string{"b"})
	require.ErrorContains(t, err, "declared more than once")
	err = updateCmd.RunE(updateCmd, nil)
	require.ErrorContains(t, err, "declared more than once")

	for name, want := range files {
		assert.Equal(t, want, readRel(t, dir, name), name)
	}
}

func TestRm_WarnsAboutOverrideInIncludedFile(t *testing.T) {
	dir := includeWorkspace(t, map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\nbazel_dep(name = \"b\", version = \"1\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "single_version_override(module_name = \"b\", version = \"1\")\n",
	})
	var errOut bytes.Buffer
	rmCmd.SetErr(&errOut)
	t.Cleanup(func() { rmCmd.SetErr(os.Stderr) })

	require.NoError(t, rmCmd.RunE(rmCmd, []string{"b"}))

	assert.Contains(t, errOut.String(), "single_version_override for removed module b is still in d/x.MODULE.bazel")
	assert.Equal(t, "single_version_override(module_name = \"b\", version = \"1\")\n", readRel(t, dir, "d/x.MODULE.bazel"))
}

func TestUpdate_AllFilesAtOnce(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0", "1.1.0"}},
		"b": {Versions: []string{"1", "2"}},
		"e": {Versions: []string{"3", "4"}},
	})
	dir := includeWorkspace(t, map[string]string{
		"MODULE.bazel":     rootWithInclude,
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1\") # c\r\n",
		"d/y.MODULE.bazel": "bazel_dep(name = \"e\", version = '3')",
	})
	var out bytes.Buffer
	updateCmd.SetOut(&out)
	t.Cleanup(func() { updateCmd.SetOut(os.Stdout) })

	require.NoError(t, updateCmd.RunE(updateCmd, nil))

	assert.Contains(t, readRel(t, dir, "MODULE.bazel"), "bazel_dep(name = \"a\", version = \"1.1.0\")")
	assert.Equal(t, "bazel_dep(name = \"b\", version = \"2\") # c\r\n", readRel(t, dir, "d/x.MODULE.bazel"))
	assert.Equal(t, "bazel_dep(name = \"e\", version = '4')", readRel(t, dir, "d/y.MODULE.bazel"))
	assert.Contains(t, out.String(), "Updated b: 1 -> 2 (major) [d/x.MODULE.bazel]")
	assert.Contains(t, out.String(), "Updated a: 1.0.0 -> 1.1.0 (minor)\n")
}

func TestUpdate_RefusesChangedUneditedIncludedFile(t *testing.T) {
	files := map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\ninclude(\"//d:y.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1\")\n",
		"d/y.MODULE.bazel": "bazel_dep(name = \"unrelated\", version = \"1\")\n",
	}
	dir := includeWorkspace(t, files)

	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/modules/b/metadata.json" {
			http.NotFound(w, r)
			return
		}
		once.Do(func() {
			err := os.WriteFile(filepath.Join(dir, "d", "y.MODULE.bazel"), []byte("bazel_dep(name = \"unrelated\", version = \"2\")\n"), 0o644)
			if err != nil {
				t.Errorf("change unedited included file: %v", err)
			}
		})
		_, _ = w.Write([]byte(`{"versions":["1","2"]}`))
	}))
	t.Cleanup(server.Close)

	old := cli.Global.Registry
	cli.Global.Registry = server.URL
	t.Cleanup(func() { cli.Global.Registry = old })
	updateDryRun = false

	err := updateCmd.RunE(updateCmd, []string{"b"})
	require.ErrorContains(t, err, "verify d/y.MODULE.bazel")
	assert.ErrorIs(t, err, module.ErrFileChanged)
	assert.Equal(t, files["MODULE.bazel"], readRel(t, dir, "MODULE.bazel"))
	assert.Equal(t, files["d/x.MODULE.bazel"], readRel(t, dir, "d/x.MODULE.bazel"))
	assert.Equal(t, "bazel_dep(name = \"unrelated\", version = \"2\")\n", readRel(t, dir, "d/y.MODULE.bazel"))
}

func TestUpdate_RefusesRemovedUneditedIncludedFile(t *testing.T) {
	files := map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\ninclude(\"//d:y.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1\")\n",
		"d/y.MODULE.bazel": "bazel_dep(name = \"unrelated\", version = \"1\")\n",
	}
	dir := includeWorkspace(t, files)

	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/modules/b/metadata.json" {
			http.NotFound(w, r)
			return
		}
		once.Do(func() {
			if err := os.Remove(filepath.Join(dir, "d", "y.MODULE.bazel")); err != nil {
				t.Errorf("remove unedited included file: %v", err)
			}
		})
		_, _ = w.Write([]byte(`{"versions":["1","2"]}`))
	}))
	t.Cleanup(server.Close)

	old := cli.Global.Registry
	cli.Global.Registry = server.URL
	t.Cleanup(func() { cli.Global.Registry = old })
	updateDryRun = false

	err := updateCmd.RunE(updateCmd, []string{"b"})
	require.ErrorContains(t, err, "verify d/y.MODULE.bazel")
	assert.ErrorIs(t, err, fs.ErrNotExist)
	assert.Equal(t, files["MODULE.bazel"], readRel(t, dir, "MODULE.bazel"))
	assert.Equal(t, files["d/x.MODULE.bazel"], readRel(t, dir, "d/x.MODULE.bazel"))
}

func TestUpdate_RefusesRetargetedRoot(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	targetOne := filepath.Join(base, "one", "MODULE.bazel")
	targetTwo := filepath.Join(base, "two", "MODULE.bazel")
	for _, target := range []string{targetOne, targetTwo} {
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o755))
		require.NoError(t, os.WriteFile(target, []byte("module(name = \"m\")\nbazel_dep(name = \"b\", version = \"1\")\n"), 0o644))
	}
	require.NoError(t, os.MkdirAll(ws, 0o755))
	link := filepath.Join(ws, "MODULE.bazel")
	if err := os.Symlink(targetOne, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Chdir(ws)

	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/modules/b/metadata.json" {
			http.NotFound(w, r)
			return
		}
		once.Do(func() {
			if err := os.Remove(link); err != nil {
				t.Errorf("remove root link: %v", err)
				return
			}
			if err := os.Symlink(targetTwo, link); err != nil {
				t.Errorf("retarget root link: %v", err)
			}
		})
		_, _ = w.Write([]byte(`{"versions":["1","2"]}`))
	}))
	t.Cleanup(server.Close)

	old := cli.Global.Registry
	cli.Global.Registry = server.URL
	t.Cleanup(func() { cli.Global.Registry = old })
	updateDryRun = false

	err := updateCmd.RunE(updateCmd, []string{"b"})
	require.ErrorIs(t, err, module.ErrFileChanged)
	assert.Equal(t, "module(name = \"m\")\nbazel_dep(name = \"b\", version = \"1\")\n", readRel(t, base, "one/MODULE.bazel"))
	assert.Equal(t, "module(name = \"m\")\nbazel_dep(name = \"b\", version = \"1\")\n", readRel(t, base, "two/MODULE.bazel"))
}

func TestUpdate_ReadOnlyIncludedFileWritesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file permissions")
	}
	useRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0", "1.1.0"}},
		"b": {Versions: []string{"1", "2"}},
	})
	files := map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0.0\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1\")\n",
	}
	dir := includeWorkspace(t, files)
	require.NoError(t, os.Chmod(filepath.Join(dir, "d", "x.MODULE.bazel"), 0o444))

	err := updateCmd.RunE(updateCmd, nil)
	require.ErrorContains(t, err, "d/x.MODULE.bazel")

	for name, want := range files {
		assert.Equal(t, want, readRel(t, dir, name), name)
	}
}

func TestUpdate_DryRunNamesFileAndWritesNothing(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"b": {Versions: []string{"1", "2"}}})
	files := map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1\")\n",
	}
	dir := includeWorkspace(t, files)
	var out bytes.Buffer
	updateCmd.SetOut(&out)
	t.Cleanup(func() { updateCmd.SetOut(os.Stdout); updateDryRun = false })
	updateDryRun = true

	require.NoError(t, updateCmd.RunE(updateCmd, []string{"b"}))

	assert.Contains(t, out.String(), "Would update b: 1 -> 2 (major) [d/x.MODULE.bazel]")
	for name, want := range files {
		assert.Equal(t, want, readRel(t, dir, name), name)
	}
}

func TestEdit_SymlinkedRootOutsideWorkspace(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{
		"a": {Versions: []string{"1.0.0", "1.1.0"}},
		"b": {Versions: []string{"1", "2"}},
	})
	base := t.TempDir()
	target := filepath.Join(base, "real", "MODULE.bazel")
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(base, "ws", "d"), 0o755))
	require.NoError(t, os.WriteFile(target, []byte("module(name = \"m\")\nbazel_dep(name = \"a\", version = \"1.0.0\")\ninclude(\"//d:x.MODULE.bazel\")\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(base, "ws", "d", "x.MODULE.bazel"), []byte("bazel_dep(name = \"b\", version = \"1\")\n"), 0o644))
	link := filepath.Join(base, "ws", "MODULE.bazel")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Chdir(filepath.Join(base, "ws"))
	assertLink := func() {
		info, err := os.Lstat(link)
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&os.ModeSymlink, "root must stay a symlink")
	}

	require.NoError(t, updateCmd.RunE(updateCmd, nil))
	got, _ := os.ReadFile(target)
	assert.Contains(t, string(got), `bazel_dep(name = "a", version = "1.1.0")`)
	assert.Equal(t, "bazel_dep(name = \"b\", version = \"2\")\n", readRel(t, filepath.Join(base, "ws"), "d/x.MODULE.bazel"))
	assertLink()

	addNoVerify = true
	t.Cleanup(func() { addNoVerify = false })
	require.NoError(t, addCmd.RunE(addCmd, []string{"c@3"}))
	got, _ = os.ReadFile(target)
	assert.Contains(t, string(got), `bazel_dep(name = "c", version = "3")`)
	assertLink()

	require.NoError(t, rmCmd.RunE(rmCmd, []string{"a"}))
	got, _ = os.ReadFile(target)
	assert.NotContains(t, string(got), `name = "a"`)
	assertLink()
}

func TestUpdate_SkipMessageNamesIncludedFile(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"b": {Versions: []string{"1", "2"}}})
	includeWorkspace(t, map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\")\nsingle_version_override(module_name = \"b\", version = \"1\")\n",
	})
	var out bytes.Buffer
	updateCmd.SetOut(&out)
	t.Cleanup(func() { updateCmd.SetOut(os.Stdout) })

	require.NoError(t, updateCmd.RunE(updateCmd, nil))

	assert.Contains(t, out.String(), "Skipping b: no version argument in bazel_dep (version is managed elsewhere) [d/x.MODULE.bazel]")
}

func TestAdd_RefusesRepoNameClashEvenWithDryRunAndNoVerify(t *testing.T) {
	files := map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"b\", version = \"1\", repo_name = \"a\")\n",
	}
	dir := includeWorkspace(t, files)
	addNoVerify, addDryRun = true, true
	t.Cleanup(func() { addNoVerify, addDryRun = false, false })

	err := addCmd.RunE(addCmd, []string{"a@1.0"})

	require.EqualError(t, err, "cannot add a: the repo name \"a\" is already used by the bazel_dep at d/x.MODULE.bazel:1:1 (included at MODULE.bazel:2:1)\n"+
		"  note: Bazel rejects a repo name used by two bazel_dep() calls\n"+
		"  help: edit d/x.MODULE.bazel to give the existing dependency another repo_name, then add a again")
	for name, want := range files {
		assert.Equal(t, want, readRel(t, dir, name), name)
	}
}

func TestUpdateDryRun_NodepFileIncludedTwiceIsQueriedOnce(t *testing.T) {
	useRegistry(t, map[string]testutil.TestModule{"other": {Versions: []string{"1.0.0"}}})
	includeWorkspace(t, map[string]string{
		"MODULE.bazel":     "module(name = \"m\")\ninclude(\"//d:x.MODULE.bazel\")\ninclude(\"//d:x.MODULE.bazel\")\n",
		"d/x.MODULE.bazel": "bazel_dep(name = \"q\", version = \"1.0.0\", repo_name = None)\n",
	})
	var out, errOut bytes.Buffer
	updateCmd.SetOut(&out)
	updateCmd.SetErr(&errOut)
	updateDryRun = true
	t.Cleanup(func() { updateCmd.SetOut(os.Stdout); updateCmd.SetErr(os.Stderr); updateDryRun = false })

	require.NoError(t, updateCmd.RunE(updateCmd, nil))

	assert.Equal(t, "q: error fetching metadata: module not found\nNo verified dependency updates found.\n", out.String()+errOut.String())
}
