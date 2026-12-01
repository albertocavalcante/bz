package starlark

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.starlark.net/starlark"
)

func writeStar(t *testing.T, dir, name, src string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	return path
}

func TestLoad_LoadedFileSeesThreadLocalsAndPrint(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeStar(t, dir, "lib.star", "unused = 1\nrecord(\"from lib\")\nprint(\"printed in lib\")\n")
	main := writeStar(t, dir, "main.star", "load(\"./lib.star\", \"unused\")\n")

	var recorded []string
	var printed []string
	record := starlark.NewBuiltin("record", func(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		sink, ok := thread.Local("sink").(*[]string)
		if !ok {
			return nil, assert.AnError
		}
		*sink = append(*sink, string(args[0].(starlark.String)))
		return starlark.None, nil
	})
	interp := New(WithBuiltin("record", record))
	interp.Thread().Print = func(_ *starlark.Thread, msg string) { printed = append(printed, msg) }
	interp.Thread().SetLocal("sink", &recorded)

	_, err := interp.ExecFile(main)
	require.NoError(t, err)
	assert.Equal(t, []string{"from lib"}, recorded)
	assert.Equal(t, []string{"printed in lib"}, printed)
}

func TestExec_StepLimitReportsLocationAndHelp(t *testing.T) {
	t.Parallel()
	interp := New(WithMaxSteps(1000))
	path := writeSrc(t, "def spin():\n    pass\n\nwhile True:\n    spin()\n")
	_, err := interp.ExecFile(path)
	require.Error(t, err)
	assert.Equal(t, path+":1:1: Starlark computation cancelled: too many steps\n"+
		"  help: the script ran past the execution step limit; look for an unbounded loop or runaway recursion near this location",
		err.Error())
}

func TestExec_StepLimitCoversLoadedFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeStar(t, dir, "spin.star", "while True:\n    pass\n")
	main := writeStar(t, dir, "main.star", "load(\"./spin.star\", \"x\")\n")

	_, err := New(WithMaxSteps(1000)).ExecFile(main)
	require.Error(t, err)
	assert.Equal(t, filepath.Join(dir, "spin.star")+":1:1: Starlark computation cancelled: too many steps\n"+
		"  help: the script ran past the execution step limit; look for an unbounded loop or runaway recursion near this location",
		err.Error())
}

func TestExec_BareLoadDoesNotSearchWorkingDirectory(t *testing.T) {
	cfgDir := t.TempDir()
	cwd := t.TempDir()
	writeStar(t, cwd, "modules.star", "x = 1\n")
	main := writeStar(t, cfgDir, "bz.star", "load(\"modules.star\", \"x\")\n")
	t.Chdir(cwd)

	_, err := New().ExecFile(main)

	require.Error(t, err)
	assert.Equal(t, main+":1:1: cannot load modules.star: module not found: modules.star (searched "+cfgDir+")\n"+
		"  help: "+moduleNotFoundHelp, err.Error())
}

func TestExec_ErrorsHaveLocationAndHelp(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "undefined name",
			src:  "x = 1\ny = z\n",
			want: "/cfg/bz.star:2:5: undefined: z",
		},
		{
			name: "runaway recursion",
			src:  "def f(n):\n    return f(n + 1)\n\nf(0)\n",
			want: "/cfg/bz.star:2:12: Starlark stack overflow\n  help: a function calls itself without end; add a base case",
		},
		{
			name: "user message mentioning a limit gets no help",
			src:  "fail(\"stack overflow in my data\")\n",
			want: "/cfg/bz.star:1:5: fail: stack overflow in my data",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := writeSrc(t, tt.src)
			_, err := New().ExecFile(path)
			require.Error(t, err)
			assert.Equal(t, strings.ReplaceAll(tt.want, "/cfg/bz.star", path), err.Error())
		})
	}
}

func TestExec_LoadErrorsHaveLocationAndHelp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	missing := writeStar(t, dir, "missing.star", "x = 1\nload(\"./nope.star\", \"y\")\n")
	writeStar(t, dir, "a.star", "load(\"./b.star\", \"b\")\na = 1\n")
	writeStar(t, dir, "b.star", "load(\"./a.star\", \"a\")\nb = 1\n")
	cycle := writeStar(t, dir, "cycle.star", "load(\"./a.star\", \"a\")\n")

	tests := []struct {
		name string
		file string
		want string
	}{
		{
			name: "missing module",
			file: missing,
			want: missing + ":2:1: cannot load ./nope.star: module not found: " + filepath.Join(dir, "nope.star") + "\n" +
				"  help: " + moduleNotFoundHelp,
		},
		{
			name: "cycle",
			file: cycle,
			want: filepath.Join(dir, "b.star") + ":1:1: cannot load ./a.star: cyclic load detected: " + filepath.Join(dir, "a.star") + "\n" +
				"  help: remove the load() cycle by moving shared definitions into a third file",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := New().ExecFile(tt.file)
			require.Error(t, err)
			assert.Equal(t, tt.want, err.Error())
		})
	}
}

func TestExec_ErrorTextIsEscaped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ESC and BEL cannot appear in Windows file names")
	}
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "\x1b]0;x\x07.star")
	require.NoError(t, os.WriteFile(path, []byte("y = z\n"), 0o644))
	_, err := New().ExecFile(path)

	require.Error(t, err)
	assert.Equal(t, filepath.Join(dir, `\x1b]0;x\x07.star`)+":1:5: undefined: z", err.Error())
}

func TestExec_EvaluationErrorTextIsEscaped(t *testing.T) {
	t.Parallel()
	path := writeSrc(t, "x = \"%\\x1b\" % 1\n")
	_, err := New().ExecFile(path)

	require.Error(t, err)
	assert.Equal(t, path+`:1:13: unknown conversion %\x1b`, err.Error())
}

func TestExec_LoadIsConfinedToTheConfigDirectory(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cfgDir := filepath.Join(base, "cfg")
	require.NoError(t, os.MkdirAll(filepath.Join(cfgDir, "sub"), 0o755))
	outside := writeStar(t, base, "outside.star", "x = 1\n")
	writeStar(t, cfgDir, "inside.star", "y = 2\n")
	writeStar(t, cfgDir, "secret.env", "TOKEN = hunter2\n")
	require.NoError(t, os.Symlink(outside, filepath.Join(cfgDir, "escape.star")))
	require.NoError(t, os.Symlink("inside.star", filepath.Join(cfgDir, "alias.star")))
	require.NoError(t, os.Symlink("secret.env", filepath.Join(cfgDir, "disguised.star")))
	writeStar(t, base, "data.env", "TOKEN = hunter2\n")
	require.NoError(t, os.Symlink("../data.env", filepath.Join(cfgDir, "outside_data.star")))
	require.NoError(t, os.Symlink(base, filepath.Join(cfgDir, "up")))

	const absHelp = "load() paths in a project config are relative to the loading file; only the user-level config may use absolute paths"
	const leaveHelp = "loaded files must live inside the directory of the config file, and symlinks there must be relative and stay inside it; move or copy the file there"
	tests := []struct {
		name string
		load string
		want string // "" means the load succeeds
	}{
		{"sibling", `./inside.star`, ""},
		{"nested path back inside", `./sub/../inside.star`, ""},
		{"symlink inside the tree", `alias.star`, ""},
		{"absolute", outside, "load path " + `"` + outside + `"` + " is absolute\n  help: " + absHelp},
		{"parent directory", `../outside.star`, `load path "../outside.star" leaves the config directory ` + cfgDir + "\n  help: " + leaveHelp},
		{"parent through a bare name", `sub/../../outside.star`, `load path "sub/../../outside.star" leaves the config directory ` + cfgDir + "\n  help: " + leaveHelp},
		{"symlink out of the tree", `escape.star`, `load path "escape.star" leaves the config directory ` + cfgDir + "\n  help: " + leaveHelp},
		{"symlinked directory out of the tree", `up/outside.star`, `load path "up/outside.star" leaves the config directory ` + cfgDir + "\n  help: " + leaveHelp},
		{"parent of a missing bare name", `sub/../../missing.star`, `load path "sub/../../missing.star" leaves the config directory ` + cfgDir + "\n  help: " + leaveHelp},
		{"symlink out of the tree to a non-starlark file", `outside_data.star`, `load path "outside_data.star" leaves the config directory ` + cfgDir + "\n  help: " + leaveHelp},
		{"parent of a missing file", `../missing.star`, `load path "../missing.star" leaves the config directory ` + cfgDir + "\n  help: " + leaveHelp},
		{"symlink to a non-starlark file", `disguised.star`, `load path "disguised.star" is a symlink to secret.env, which is not a .star or .bzl file` + "\n  help: load() only reads Starlark files; point the symlink at a .star or .bzl file"},
		{"not a starlark file", `./secret.env`, `load path "./secret.env" is not a .star or .bzl file` + "\n  help: load() only reads Starlark files; rename the file or use a .star extension"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			main := writeStar(t, cfgDir, "main.star", "load("+`"`+tt.load+`"`+", \"y\")\n")
			_, err := New().ExecFile(main)
			if tt.want == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, main+":1:1: cannot load "+tt.load+": "+tt.want, err.Error())
			assert.NotContains(t, err.Error(), "hunter2")
		})
	}
}

func TestExec_TrustedConfigMayLoadOutsideItsDirectory(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cfgDir := filepath.Join(base, "cfg")
	require.NoError(t, os.MkdirAll(cfgDir, 0o755))
	writeStar(t, base, "shared.star", "y = 2\n")
	require.NoError(t, os.Symlink(filepath.Join(base, "shared.star"), filepath.Join(cfgDir, "linked.star")))
	main := writeStar(t, cfgDir, "config.star", "load(\"../shared.star\", \"y\")\nload(\"linked.star\", \"y\")\n")

	_, err := New(WithTrustedConfig()).ExecFile(main)
	require.NoError(t, err)

	_, err = New().ExecFile(main)
	require.EqualError(t, err, main+":1:1: cannot load ../shared.star: load path \"../shared.star\" leaves the config directory "+cfgDir+
		"\n  help: loaded files must live inside the directory of the config file, and symlinks there must be relative and stay inside it; move or copy the file there")

	abs := writeStar(t, cfgDir, "abs.star", "load(\""+filepath.Join(base, "shared.star")+"\", \"y\")\n")
	_, err = New(WithTrustedConfig()).ExecFile(abs)
	require.NoError(t, err)
}

func TestExec_EntryFileSymlinkToNonStarlarkFileIsRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeStar(t, dir, "secret.env", "TOKEN = hunter2\n")
	entry := filepath.Join(dir, "bz.star")
	require.NoError(t, os.Symlink("secret.env", entry))

	_, err := New().ExecFile(entry)

	require.EqualError(t, err, "config file "+entry+" is a symlink to secret.env, which is not a .star or .bzl file\n  help: load() only reads Starlark files; point the symlink at a .star or .bzl file")

	realDir := filepath.Join(dir, "realDir")
	require.NoError(t, os.MkdirAll(realDir, 0o755))
	writeStar(t, realDir, "myconfig.txt", "x = 1\n")
	require.NoError(t, os.Symlink("realDir", filepath.Join(dir, "linked")))
	_, err = New().ExecFile(filepath.Join(dir, "linked", "myconfig.txt"))
	require.NoError(t, err)
}

func TestLoader_CheckSymlinkReportsWhatItCannotResolve(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.Symlink("missing.star", filepath.Join(dir, "dangling.star")))
	writeStar(t, dir, "plain.star", "x = 1\n")
	l := NewLoader()
	leave, err := l.enter(dir)
	require.NoError(t, err)
	defer leave()

	p := l.checkSymlink("dangling.star", filepath.Join(dir, "dangling.star"))
	require.NotNil(t, p)
	assert.Contains(t, p.error.Error(), "is a symlink that cannot be resolved: ")
	assert.Equal(t, "point the symlink at a .star or .bzl file inside the config directory", p.help)

	assert.Nil(t, l.checkSymlink("plain.star", filepath.Join(dir, "plain.star")))

	p = l.checkSymlink("absent.star", filepath.Join(dir, "absent.star"))
	require.NotNil(t, p)
	assert.Contains(t, p.error.Error(), "cannot be inspected: ")
}

func TestExec_EntryFileSymlinkLeavingItsDirectoryIsRefused(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cfgDir := filepath.Join(base, "cfg")
	require.NoError(t, os.MkdirAll(cfgDir, 0o755))
	writeStar(t, base, "elsewhere.star", "x = 1\n")
	entry := filepath.Join(cfgDir, "bz.star")
	require.NoError(t, os.Symlink("../elsewhere.star", entry))

	_, err := New().ExecFile(entry)

	require.EqualError(t, err, "config file "+entry+" is a symlink that leaves its directory\n  help: keep the config file itself in its directory; symlinks must be relative and stay inside it")
}

// growPrelude defines spin(), which burns enough steps (~10 ms) between 1 MiB
// allocations that the watchdog polls several times, even with GOMAXPROCS=1.
// The tests below hold 64 MiB under an 8 MiB budget; without a watchdog the
// script finishes and they fail after ~64 MiB.
const growPrelude = "def spin():\n    for _ in range(200000):\n        pass\n\n"

func TestExec_MemoryBudgetStopsGradualGrowth(t *testing.T) {
	const help = "\n  help: the script allocated more memory than the budget allows; look for a loop that grows a string, list or dict"
	tests := []struct {
		name string
		src  string
	}{
		{"string", growPrelude + "s = \"\"\nfor i in range(64):\n    s += \"x\" * (1 << 20)\n    spin()\n"},
		{"list", growPrelude + "xs = []\nfor i in range(64):\n    xs.append(\"x\" * (1 << 20))\n    spin()\n"},
		{"dict", growPrelude + "d = {}\nfor i in range(64):\n    d[i] = \"x\" * (1 << 20)\n    spin()\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeStar(t, t.TempDir(), "bz.star", tt.src)

			_, err := New(WithMemoryBudget(8 << 20)).ExecFile(path)

			require.Error(t, err)
			msg := err.Error()
			assert.True(t, strings.HasPrefix(msg, path+":"), msg)
			assert.True(t, strings.HasSuffix(msg, ": Starlark computation cancelled: exceeded the memory budget"+help), msg)
		})
	}
}

func TestExec_MemoryBudgetAppliesToLoadedFiles(t *testing.T) {
	dir := t.TempDir()
	lib := writeStar(t, dir, "lib.star", growPrelude+"xs = []\nfor i in range(64):\n    xs.append(\"x\" * (1 << 20))\n    spin()\n")
	main := writeStar(t, dir, "bz.star", "load(\"./lib.star\", \"xs\")\n")

	_, err := New(WithMemoryBudget(8 << 20)).ExecFile(main)

	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), lib+":"), err.Error())
	assert.Contains(t, err.Error(), "exceeded the memory budget")
}

func TestExec_MemoryBudgetIgnoresHeapShrinkingBelowTheBaseline(t *testing.T) {
	path := writeStar(t, t.TempDir(), "bz.star", "n = 0\nfor i in range(300000):\n    n += i\n")
	reads := 0
	interp := New(WithMemoryBudget(1 << 20))
	// The first read is the baseline. After that the reader alternates between
	// just above the baseline and below it, as when a collection sweeps what was
	// there before: code that reads twice per poll sees "above" then "below" and
	// wraps the unsigned difference.
	interp.heapReader = func() uint64 {
		reads++
		switch {
		case reads == 1:
			return 100 << 20
		case reads%2 == 0:
			return 100<<20 + 1
		default:
			return 1 << 20
		}
	}

	globals, err := interp.ExecFile(path)

	require.NoError(t, err)
	assert.Equal(t, "44999850000", globals["n"].String())
}

func TestHeapExceeded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		h, base, limit uint64
		want           bool
	}{
		{"below baseline does not wrap", 10, 100, 5, false},
		{"equal to baseline", 100, 100, 5, false},
		{"growth within budget", 105, 100, 5, false},
		{"growth past budget", 106, 100, 5, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, heapExceeded(tt.h, tt.base, tt.limit))
		})
	}
}

func TestExec_MemoryBudgetLeavesNormalConfigsAlone(t *testing.T) {
	path := writeStar(t, t.TempDir(), "bz.star", "xs = [str(i) * 10 for i in range(100000)]\nn = len(xs)\n")

	globals, err := New(WithMemoryBudget(256 << 20)).ExecFile(path)

	require.NoError(t, err)
	assert.Equal(t, "100000", globals["n"].String())
}

func TestEndMemoryWatch_UncancelsAfterALateCancel(t *testing.T) {
	path := writeStar(t, t.TempDir(), "bz.star", "x = 1\n")
	interp := New()
	interp.thread.Cancel("late")

	interp.endMemoryWatch(func() bool { return true }, nil)

	_, err := interp.ExecFile(path)
	require.NoError(t, err)
}
