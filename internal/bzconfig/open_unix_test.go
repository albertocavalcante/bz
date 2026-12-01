//go:build unix

package bzconfig

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestOpenNoFollow pins the real open flags: no Load-level test uses the
// OS environment's Open, so this is the test that fails if O_NOFOLLOW or
// O_NONBLOCK is dropped.
func TestOpenNoFollow(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.toml")
	require.NoError(t, os.WriteFile(target, []byte("x"), 0o600))

	t.Run("a symlink is not followed", func(t *testing.T) {
		link := filepath.Join(dir, "link.toml")
		require.NoError(t, os.Symlink(target, link))
		f, err := openNoFollow(link)
		if f != nil {
			_ = f.Close()
		}
		require.Error(t, err)
		assert.True(t, errors.Is(err, syscall.ELOOP), "err = %v, want ELOOP", err)
	})

	t.Run("a FIFO opens without blocking and is refused", func(t *testing.T) {
		fifo := filepath.Join(dir, "fifo.toml")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Skipf("cannot create a FIFO here: %v", err)
		}
		resolved, err := filepath.EvalSymlinks(fifo)
		require.NoError(t, err)
		where := fifo
		if resolved != fifo {
			where = fifo + " (resolved to " + resolved + ")"
		}
		done := make(chan error, 1)
		go func() {
			_, _, err := OSEnvironment().readConfigFile(LayerProject, fifo, nil)
			done <- err
		}()
		select {
		case err = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("opening a FIFO blocked waiting for a writer: is O_NONBLOCK missing from openNoFollow?")
		}
		require.EqualError(t, err, "project config "+where+" is a named pipe, not a regular file\nhelp: replace it with a regular file")
	})
}

// TestReadConfigFile_BrokenSymlink uses the real filesystem: EvalSymlinks
// fails with "not exist" for a dangling link, which must not read as "no
// file".
func TestReadConfigFile_BrokenSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "config.toml")
	require.NoError(t, os.Symlink(filepath.Join(dir, "gone.toml"), link))
	_, ok, err := OSEnvironment().readConfigFile(LayerUser, link, nil)
	assert.False(t, ok)
	require.EqualError(t, err, "user config "+link+" is a symbolic link to a file that does not exist\n"+
		"help: restore the file it points to, or remove the link")

	_, ok, err = OSEnvironment().readConfigFile(LayerUser, filepath.Join(dir, "absent.toml"), nil)
	assert.False(t, ok)
	assert.NoError(t, err)
}
