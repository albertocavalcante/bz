//go:build darwin || linux

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sbomOutputModule = `module(name = "my_module", version = "1.0.0")
`

// runSBOMTo runs bz sbom with --output=path and returns the bytes the same
// run writes to stdout without --output.
func runSBOMTo(t *testing.T, path string) (want []byte, err error) {
	t.Helper()
	t.Setenv("SOURCE_DATE_EPOCH", "1767225600")
	t.Cleanup(func() { sbomCmd.SetOut(os.Stdout) })

	resetSBOMFlags()
	var stdout bytes.Buffer
	sbomCmd.SetOut(&stdout)
	require.NoError(t, sbomCmd.RunE(sbomCmd, []string{}))

	resetSBOMFlags()
	sbomOutput = path
	return stdout.Bytes(), sbomCmd.RunE(sbomCmd, []string{})
}

func TestSBOMCmd_OutputToFIFO(t *testing.T) {
	tmpDir := setupSBOMTest(t, sbomOutputModule)
	fifo := filepath.Join(tmpDir, "sbom.fifo")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))

	got := make(chan []byte, 1)
	go func() {
		data, _ := os.ReadFile(fifo)
		got <- data
	}()

	want, err := runSBOMTo(t, fifo)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(<-got))
	info, err := os.Lstat(fifo)
	require.NoError(t, err)
	assert.Equal(t, os.ModeNamedPipe, info.Mode().Type(), "the FIFO must not be replaced")
}

func TestSBOMCmd_OutputToDevNull(t *testing.T) {
	setupSBOMTest(t, sbomOutputModule)

	_, err := runSBOMTo(t, os.DevNull)
	require.NoError(t, err)
	info, err := os.Stat(os.DevNull)
	require.NoError(t, err)
	assert.Equal(t, os.ModeDevice|os.ModeCharDevice, info.Mode().Type())
}

func TestSBOMCmd_OutputInReadOnlyDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can create files in a read-only directory")
	}
	tmpDir := setupSBOMTest(t, sbomOutputModule)
	dir := filepath.Join(tmpDir, "ro")
	require.NoError(t, os.Mkdir(dir, 0o755))
	out := filepath.Join(dir, "sbom.json")
	require.NoError(t, os.WriteFile(out, []byte("previous"), 0o644))
	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	want, err := runSBOMTo(t, out)
	require.NoError(t, err)
	content, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(content))
}

func TestSBOMCmd_OutputToDanglingSymlink(t *testing.T) {
	tmpDir := setupSBOMTest(t, sbomOutputModule)
	link := filepath.Join(tmpDir, "sbom.json")
	target := filepath.Join(tmpDir, "target.json")
	require.NoError(t, os.Symlink(target, link))

	want, err := runSBOMTo(t, link)
	require.NoError(t, err)
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(content))
	info, err := os.Lstat(link)
	require.NoError(t, err)
	assert.Equal(t, os.ModeSymlink, info.Mode().Type(), "the symlink must not be replaced")
}

func TestSBOMCmd_OutputErrorNamesTarget(t *testing.T) {
	tmpDir := setupSBOMTest(t, sbomOutputModule)
	out := filepath.Join(tmpDir, "missing", "sbom.json")

	_, err := runSBOMTo(t, out)
	require.EqualError(t, err, "cannot write --output "+out+": no such file or directory")
}
