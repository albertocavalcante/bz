package bzconfig

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/albertocavalcante/bz/internal/display"
)

// maxConfigSize bounds how much of a config file is read.
const maxConfigSize = 1 << 20

// readConfigFile opens a config file once and returns its contents read
// from that same handle, after applying the rules for its layer to the
// handle's own FileInfo (fstat), so the file that was checked is the file
// that is read. A symbolic link is resolved first and the target is opened
// without following links, so the checks apply to what was opened. It
// reports ok=false when nothing exists at path; a symbolic link to a
// missing file is an error.
//
// Every file must be a regular file. Outside Windows:
//   - project files: [CheckProjectConfigTrust] (owner, mode, directory);
//   - user files: owned by the current user (or, as root under sudo, the
//     sudo user) or root, not writable by group or others;
//   - system files: owned by root, not writable by group or others.
//
// A file in a directory listed in BZ_TRUSTED_CONFIG_DIRS skips the owner
// and mode rules for every layer.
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
	if e.GOOS != goosWindows && e.Getuid == nil {
		missing = append(missing, "Getuid")
	}
	if e.GOOS != goosWindows && e.FileOwner == nil {
		missing = append(missing, "FileOwner")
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
	switch {
	case kind == LayerProject:
		err = e.checkTrustInfo(path, target, fi, trusted)
	case !fi.Mode().IsRegular():
		err = notRegularError(kind, path, fi.Mode())
	default:
		err = e.checkOwnFile(kind, path, target, fi, trusted)
	}
	if err != nil {
		return nil, false, err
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

// checkOwnFile applies the system and user file rules to the regular file
// fi: owned by root (system) or by the current user or root (user, see
// [Environment.acceptedOwner] for sudo), and not writable by group or
// others. An unknown owner is refused.
//
// Known limitation: the directory is not checked. The user file is assumed
// to live in the user's own config directory, so an XDG_CONFIG_HOME or
// symlinked directory others can write is not caught; checking it would
// refuse the group-writable home directories of distributions that give
// each user a private group. The system file lives under root-owned /etc.
func (e Environment) checkOwnFile(kind LayerKind, path, target string, fi fs.FileInfo, trusted []fs.FileInfo) error {
	dir := filepath.Dir(target)
	refuse := func(reason UntrustedReason, detail, fix string) error {
		return &UntrustedConfigError{Path: path, Target: target, Dir: dir, Layer: kind, Reason: reason, Detail: detail, Fix: fix}
	}
	if e.GOOS == goosWindows {
		return nil
	}
	if inTrusted, err := e.isAnyOf(dir, trusted); err != nil || inTrusted {
		return err
	}
	owner, known := e.FileOwner(fi)
	if !known {
		// Without an owner the rules cannot hold; never read the owner as root.
		return refuse(ReasonOwnerUnknown, "its owner cannot be determined on this platform", "check who can change it")
	}
	uid := e.Getuid()
	switch {
	case kind == LayerSystem && owner != 0:
		return refuse(ReasonFileOwner, fmt.Sprintf("owned by uid %d, not root", owner),
			"have an administrator make root its owner")
	case kind != LayerSystem && !e.acceptedOwner(owner, uid):
		fix := fmt.Sprintf("recreate it as yourself, or have an administrator change its owner (it belongs to uid %d)", owner)
		if uid == 0 {
			fix = "bz is running as root with another user's home directory: run sudo with -H so HOME is root's, " +
				"or in a container run as the files' owner (--user)"
		}
		return refuse(ReasonFileOwner, fmt.Sprintf("owned by uid %d, not you (uid %d) or root", owner, uid), fix)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		fix := "have an administrator run chmod go-w on it"
		switch {
		case !display.Printable(target):
			fix = "rename the file or directory to remove control or non-printable characters from its path, then fix its permissions"
		case e.ownedByUser(owner, uid):
			fix = "chmod go-w -- " + shellQuote(target)
		}
		return refuse(ReasonFileWritable, fmt.Sprintf("writable by group or others (mode %s)", fi.Mode().Perm()), fix)
	}
	return nil
}
