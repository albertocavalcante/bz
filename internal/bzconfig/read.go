package bzconfig

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
)

// maxConfigSize bounds how much of a config file is read.
const maxConfigSize = 1 << 20

// readConfigFile opens a config file once and returns its contents read
// from that same handle. The checks run on the handle's own FileInfo
// (fstat), so the file that was checked is the file that is read. A
// symbolic link is resolved first and the target is opened without
// following links, so the checks apply to what was opened. Project files
// must pass [CheckProjectConfigTrust]; system and user files must be
// regular files. It reports ok=false when nothing exists at path; a
// symbolic link to a missing file is an error.
func (e Environment) readConfigFile(kind LayerKind, path string, trusted []fs.FileInfo) (data []byte, ok bool, err error) {
	var missing []string
	if e.Open == nil {
		missing = append(missing, "Open")
	}
	if e.EvalSymlinks == nil {
		missing = append(missing, "EvalSymlinks")
	}
	if e.Lstat == nil {
		missing = append(missing, "Lstat")
	}
	if len(missing) > 0 {
		return nil, false, fmt.Errorf("cannot read configuration: the environment does not provide %s", strings.Join(missing, ", "))
	}
	target, err := e.resolve(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, e.missing(kind, path)
	}
	if err != nil {
		return nil, false, fmt.Errorf("reading %s %s: %w", kind, DisplayPath(path), cleanErr(err))
	}
	f, err := e.Open(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, e.missing(kind, path)
	}
	if err != nil {
		return nil, false, fmt.Errorf("reading %s %s: %w", kind, DisplayPath(path), cleanErr(err))
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return nil, false, fmt.Errorf("reading %s %s: %w", kind, DisplayPath(path), cleanErr(err))
	}
	if kind == LayerProject {
		if err := e.checkTrustInfo(path, target, fi, trusted); err != nil {
			return nil, false, err
		}
	} else if !fi.Mode().IsRegular() {
		return nil, false, notRegularError(kind, path, fi.Mode())
	}

	data, err = io.ReadAll(io.LimitReader(f, maxConfigSize+1))
	if err != nil {
		return nil, false, fmt.Errorf("reading %s %s: %w", kind, DisplayPath(path), cleanErr(err))
	}
	if len(data) > maxConfigSize {
		return nil, false, fmt.Errorf("%s %s is larger than %d bytes\nhelp: check that it is the intended file; bz reads config files up to 1 MiB",
			kind, DisplayPath(path), maxConfigSize)
	}
	return data, true, nil
}
