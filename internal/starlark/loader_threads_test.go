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
