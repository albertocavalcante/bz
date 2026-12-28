package bzconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/albertocavalcante/bz/internal/display"
)

// EnvTrustedConfigDirs lists directories (separated like PATH) whose
// config files, of every layer, are trusted without the ownership and
// permission checks, for legitimate shared setups such as a group-writable
// checkout.
// A workspace marker in a listed directory counts regardless of its owner.
//
// Trust applies to exactly the listed directories, compared by file
// identity after resolving symbolic links, never to their subdirectories.
// Every entry must be an absolute path. Listing a directory that others can
// write to trusts whatever they put there, which defeats the purpose of
// the checks.
const EnvTrustedConfigDirs = "BZ_TRUSTED_CONFIG_DIRS"

// UntrustedReason is the stable reason code of an [*UntrustedConfigError].
type UntrustedReason int

// Reasons a config file is refused.
const (
	// ReasonNotRegular: the file (or its symlink target) is not a regular file.
	ReasonNotRegular UntrustedReason = iota + 1
	// ReasonOwnerUnknown: the platform does not expose the file's owner.
	ReasonOwnerUnknown
	// ReasonFileOwner: the file has an owner its layer does not accept
	// (another user; for the system file, anyone but root).
	ReasonFileOwner
	// ReasonFileWritable: the file is writable by group or others.
	ReasonFileWritable
	// ReasonDirOwner: the containing directory is owned by another user.
	ReasonDirOwner
	// ReasonDirWritable: the containing directory is writable by group or
	// others and is not a sticky directory holding a file of the user's.
	ReasonDirWritable
)

func (r UntrustedReason) String() string {
	switch r {
	case ReasonNotRegular:
		return "not-regular"
	case ReasonOwnerUnknown:
		return "owner-unknown"
	case ReasonFileOwner:
		return "file-owner"
	case ReasonFileWritable:
		return "file-writable"
	case ReasonDirOwner:
		return "dir-owner"
	case ReasonDirWritable:
		return "dir-writable"
	default:
		return fmt.Sprintf("reason(%d)", int(r))
	}
}

// ErrUntrustedConfig matches every [*UntrustedConfigError] with errors.Is.
var ErrUntrustedConfig = errors.New("untrusted config file")

// UntrustedConfigError reports a config file that fails the trust rules of
// its layer. Match it with errors.As, or with errors.Is(err, ErrUntrustedConfig).
type UntrustedConfigError struct {
	// Path is the file as found; Target is its resolved path (equal to
	// Path unless Path is a symbolic link); Dir is Target's directory.
	Path, Target, Dir string
	// Layer is the file's layer: LayerSystem, LayerUser or LayerProject.
	Layer  LayerKind
	Reason UntrustedReason
	// Detail describes the problem and Fix the concrete remedy.
	Detail, Fix string
}

func (e *UntrustedConfigError) Error() string {
	where := DisplayPath(e.Path)
	if e.Target != e.Path {
		where = fmt.Sprintf("%s (resolved to %s)", where, DisplayPath(e.Target))
	}
	if e.Reason == ReasonNotRegular {
		// BZ_TRUSTED_CONFIG_DIRS does not lift this rule, so it is not offered.
		return fmt.Sprintf("%s %s is %s, not a regular file\nhelp: %s", e.Layer, where, e.Detail, e.Fix)
	}
	return fmt.Sprintf("untrusted %s %s: %s\nhelp: %s, or list %s in %s if the shared setup is intended",
		e.Layer, where, e.Detail, e.Fix, DisplayPath(e.Dir), EnvTrustedConfigDirs)
}

// Is makes errors.Is(err, ErrUntrustedConfig) match.
func (e *UntrustedConfigError) Is(target error) bool { return target == ErrUntrustedConfig }

// CheckProjectConfigTrust refuses a project config file that another user
// could have planted or changed. A project file can redirect the registry
// or re-enable disabled commands, so bz must neither run under a file it
// cannot trust nor silently ignore it: an untrusted file is an
// [*UntrustedConfigError]. It also returns warning-level diagnostics for
// BZ_TRUSTED_CONFIG_DIRS entries that do not exist or cannot be resolved.
//
// The checks apply to the resolved target when path is a symbolic link:
//
//   - it must be a regular file;
//   - it must be owned by the current user or root (as root under sudo,
//     the sudo user counts as the current user; see [Environment.ownedByUser]);
//   - it must not be writable by group or others;
//   - its directory must be owned by the current user or root, always;
//   - its directory must not be writable by group or others, unless it
//     has the sticky bit set and the file is owned by the current user
//     (another user then cannot replace it). Your own file in root-owned
//     sticky /tmp is trusted; in a sticky directory owned by another
//     ordinary user it is refused, because that user can still replace it;
//   - when path itself is a symbolic link, the directory holding the link
//     must pass the same directory rules (the sticky exception then asks
//     who owns the link), because whoever can replace the link chooses
//     the file.
//
// Only those immediate directories are checked, not every ancestor, and
// not the directories of intermediate links in a chain. ACLs and
// extended attributes are not visible to these checks. A file in a
// directory listed in BZ_TRUSTED_CONFIG_DIRS skips the ownership and
// permission checks. On Windows, ownership and mode bits do not map to
// these rules and only the regular-file check applies.
//
// Every refusal suggests a fix. Commands are suggested only for files the
// current user owns, with each path shell-quoted after "--"; anything else
// is described (who owns it, and that an administrator must change it, or
// to keep the project in a directory you own). As root, another user's
// file gets "run it as the file's owner (sudo -u '#uid' …)" instead of
// "recreate it as yourself", which would leave it owned by root.
func CheckProjectConfigTrust(e Environment, path string) ([]string, error) {
	if err := e.requireSearchFuncs(); err != nil {
		return nil, err
	}
	trusted, warnings, err := e.trustedDirs()
	if err != nil {
		return warnings, err
	}
	return warnings, e.checkTrust(path, trusted)
}

// checkTrust applies the trust rules with trusted already parsed.
func (e Environment) checkTrust(path string, trusted []fs.FileInfo) error {
	target, err := e.resolve(path)
	if err != nil {
		return fmt.Errorf("checking project config %s: %w", DisplayPath(path), cleanErr(err))
	}
	fi, ok, err := e.stat(target)
	if err != nil {
		return err
	}
	if !ok {
		if err := e.missing(LayerProject, path); err != nil {
			return err
		}
		return fmt.Errorf("checking project config %s: it disappeared while being checked\n"+
			"help: run the command again; if this repeats, find what keeps replacing the file", DisplayPath(path))
	}
	return e.checkTrustInfo(path, target, fi, trusted)
}

// checkTrustInfo applies the project trust rules to fi, the FileInfo of
// the file at target (from a stat by path, or from the open handle the
// file is read through). When path is a symbolic link, the directory
// holding the link is checked too: whoever can replace the link chooses
// the file.
func (e Environment) checkTrustInfo(path, target string, fi fs.FileInfo, trusted []fs.FileInfo) error {
	if !fi.Mode().IsRegular() {
		return &UntrustedConfigError{Path: path, Target: target, Dir: filepath.Dir(target), Layer: LayerProject, Reason: ReasonNotRegular,
			Detail: describeType(fi.Mode()), Fix: "replace it with a regular file"}
	}
	if e.GOOS == goosWindows {
		return nil
	}
	if err := e.checkFileTrust(path, target, fi, trusted); err != nil {
		return err
	}
	link, ok, err := e.lstat(path)
	if err != nil || !ok || link.Mode()&fs.ModeSymlink == 0 {
		return err
	}
	linkDir, err := e.resolve(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("checking project config %s: %w", DisplayPath(path), cleanErr(err))
	}
	// Even when the link and its target share a sticky directory, the
	// link's owner decides who can replace it.
	return e.checkLinkDirTrust(path, target, linkDir, link, trusted)
}

// checkFileTrust applies the owner and permission rules to the file at
// target and to its directory.
func (e Environment) checkFileTrust(path, target string, fi fs.FileInfo, trusted []fs.FileInfo) error {
	dir := filepath.Dir(target)
	refuse := func(reason UntrustedReason, detail, fix string) error {
		return &UntrustedConfigError{Path: path, Target: target, Dir: dir, Layer: LayerProject, Reason: reason, Detail: detail, Fix: fix}
	}
	dfi, ok, err := e.stat(dir)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("checking project config %s: directory %s does not exist", DisplayPath(path), DisplayPath(dir))
	}
	inTrusted, err := e.isAnyOf(dir, trusted)
	if err != nil || inTrusted {
		return err
	}

	uid := e.Getuid()
	owner, known := e.FileOwner(fi)
	if !known {
		return refuse(ReasonOwnerUnknown, "its owner cannot be determined", "check its ownership")
	}
	if !e.acceptedOwner(owner, uid) {
		fix := fmt.Sprintf("recreate it as yourself, or have an administrator change its owner (it belongs to uid %d)", owner)
		if uid == 0 {
			fix = fmt.Sprintf("bz is running as root: run it as the file's owner (sudo -u '#%d', or --user in a container)", owner)
		}
		return refuse(ReasonFileOwner, fmt.Sprintf("owned by uid %d, not you (uid %d) or root", owner, uid), fix)
	}
	dirOwner, known := e.FileOwner(dfi)
	if !known {
		return refuse(ReasonOwnerUnknown, fmt.Sprintf("the owner of its directory %s cannot be determined", DisplayPath(dir)), "check the directory's ownership")
	}
	if !e.acceptedOwner(dirOwner, uid) {
		return refuse(ReasonDirOwner,
			fmt.Sprintf("its directory %s is owned by uid %d, not you (uid %d) or root, so that user can replace the file", DisplayPath(dir), dirOwner, uid),
			"keep the project in a directory you own")
	}

	return writableRefusal(refuse, fi, dfi, target, dir, e.ownedByUser(owner, uid), e.ownedByUser(dirOwner, uid))
}

// checkLinkDirTrust applies the directory rules to linkDir, the directory
// holding the symbolic link path. The sticky-directory exception uses the
// link's own owner, since that is who can replace it there.
func (e Environment) checkLinkDirTrust(path, target, linkDir string, link fs.FileInfo, trusted []fs.FileInfo) error {
	refuse := func(reason UntrustedReason, detail, fix string) error {
		return &UntrustedConfigError{Path: path, Target: target, Dir: linkDir, Layer: LayerProject, Reason: reason, Detail: detail, Fix: fix}
	}
	dfi, ok, err := e.stat(linkDir)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("checking project config %s: directory %s does not exist", DisplayPath(path), DisplayPath(linkDir))
	}
	inTrusted, err := e.isAnyOf(linkDir, trusted)
	if err != nil || inTrusted {
		return err
	}
	uid := e.Getuid()
	dirOwner, known := e.FileOwner(dfi)
	if !known {
		return refuse(ReasonOwnerUnknown, fmt.Sprintf("the owner of the link's directory %s cannot be determined", DisplayPath(linkDir)), "check the directory's ownership")
	}
	if !e.acceptedOwner(dirOwner, uid) {
		return refuse(ReasonDirOwner,
			fmt.Sprintf("it is a symbolic link in %s, which is owned by uid %d, not you (uid %d) or root, so that user can replace the link", DisplayPath(linkDir), dirOwner, uid),
			"keep the project in a directory you own")
	}
	linkOwner, known := e.FileOwner(link)
	stickyOwn := dfi.Mode()&fs.ModeSticky != 0 && known && e.ownedByUser(linkOwner, uid)
	if dfi.Mode().Perm()&0o022 == 0 || stickyOwn {
		return nil
	}
	fix := "the directory is owned by root: keep the project in a directory you own"
	if e.ownedByUser(dirOwner, uid) {
		fix = "chmod go-w -- " + shellQuote(linkDir)
		if !display.Printable(linkDir) {
			fix = "rename the directory to remove control or non-printable characters from its path, then fix its permissions"
		}
	}
	return refuse(ReasonDirWritable,
		fmt.Sprintf("it is a symbolic link in %s, which is writable by group or others (mode %s), so another user can replace the link", DisplayPath(linkDir), dfi.Mode().Perm()),
		fix)
}

// writableRefusal applies the group/other-writable rules. The owners have
// passed acceptedOwner, so a file or directory that is not the user's
// (fileMine, dirMine) is root's. It suggests chmod only for what the user
// owns and describes the rest.
func writableRefusal(refuse func(UntrustedReason, string, string) error, fi, dfi fs.FileInfo,
	target, dir string, fileMine, dirMine bool,
) error {
	fileWritable := fi.Mode().Perm()&0o022 != 0
	stickyOwn := dfi.Mode()&fs.ModeSticky != 0 && fileMine
	dirWritable := dfi.Mode().Perm()&0o022 != 0 && !stickyOwn

	// Suggest chmod only for what the user owns; describe the rest.
	var chmod, other []string
	if fileWritable {
		if fileMine {
			chmod = append(chmod, target)
		} else {
			other = append(other, "the file is owned by root: have an administrator run chmod go-w on it, or recreate it as yourself")
		}
	}
	if dirWritable {
		if dirMine {
			chmod = append(chmod, dir)
		} else {
			other = append(other, "its directory is owned by root: keep the project in a directory you own")
		}
	}
	for _, p := range chmod {
		if !display.Printable(p) {
			// Never offer a copyable command for a name with control or
			// non-printable characters.
			chmod = nil
			other = append([]string{"rename the file or directory to remove control or non-printable characters from its path, then fix its permissions"}, other...)
			break
		}
	}
	fix := strings.Join(other, "; ")
	if len(chmod) > 0 {
		var cmd strings.Builder
		cmd.WriteString("chmod go-w --")
		for _, p := range chmod {
			cmd.WriteString(" " + shellQuote(p))
		}
		fix = strings.Join(append([]string{cmd.String()}, other...), "; ")
	}

	switch {
	case fileWritable && dirWritable:
		return refuse(ReasonFileWritable,
			fmt.Sprintf("the file and its directory %s are writable by group or others (modes %s, %s)", DisplayPath(dir), fi.Mode().Perm(), dfi.Mode().Perm()),
			fix)
	case fileWritable:
		return refuse(ReasonFileWritable, fmt.Sprintf("writable by group or others (mode %s)", fi.Mode().Perm()), fix)
	case dirWritable:
		return refuse(ReasonDirWritable,
			fmt.Sprintf("its directory %s is writable by group or others (mode %s) and is not a sticky directory holding a file you own", DisplayPath(dir), dfi.Mode().Perm()),
			fix)
	}
	return nil
}

// acceptedOwner reports whether a file owned by owner may configure bz run
// by uid: root's, or the user's own (see [Environment.ownedByUser]).
func (e Environment) acceptedOwner(owner, uid int) bool {
	return owner == 0 || e.ownedByUser(owner, uid)
}

// ownedByUser reports whether owner is the user running bz: uid itself, or,
// when the real uid is root and SUDO_UID is set, the user who ran sudo. Git
// does the same in is_path_owned_by_current_uid (git-compat-util.h, since
// v2.35.4: ae9abbb, 6b11e3d). This assumes the sudoer can already run
// anything as root; a sudoers entry that allows only bz breaks that
// assumption.
func (e Environment) ownedByUser(owner, uid int) bool {
	if owner == uid {
		return true
	}
	if uid != 0 {
		return false
	}
	sudoUID, err := strconv.Atoi(e.getenv("SUDO_UID"))
	return err == nil && sudoUID > 0 && owner == sudoUID
}

// shellQuote quotes s for a POSIX shell with single quotes, so a suggested
// command is safe to copy whatever the path contains.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// requireSearchFuncs fails closed when the environment lacks a function the
// search or trust rules need.
func (e Environment) requireSearchFuncs() error {
	var missing []string
	for _, f := range []struct {
		name string
		ok   bool
	}{
		{"Getwd", e.Getwd != nil},
		{"Stat", e.Stat != nil},
		{"Lstat", e.Lstat != nil},
		{"EvalSymlinks", e.EvalSymlinks != nil},
		{"SameFile", e.SameFile != nil},
		{"Getuid", e.Getuid != nil || e.GOOS == goosWindows},
		{"FileOwner", e.FileOwner != nil || e.GOOS == goosWindows},
	} {
		if !f.ok {
			missing = append(missing, f.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("cannot search for a project config: the environment does not provide %s", strings.Join(missing, ", "))
	}
	return nil
}

// trustedDirs parses BZ_TRUSTED_CONFIG_DIRS into the FileInfos of the listed
// directories, for comparison by identity. A relative entry is an error; an
// entry that does not exist or cannot be resolved becomes a warning.
func (e Environment) trustedDirs() ([]fs.FileInfo, []string, error) {
	var (
		out      []fs.FileInfo
		warnings []string
	)
	for _, entry := range filepath.SplitList(e.getenv(EnvTrustedConfigDirs)) {
		if entry == "" {
			continue
		}
		if !filepath.IsAbs(entry) {
			return nil, warnings, fmt.Errorf("%s entry %q is not an absolute path; it would trust whatever directory bz runs in", EnvTrustedConfigDirs, entry)
		}
		resolved, err := e.resolve(entry)
		if errors.Is(err, fs.ErrNotExist) {
			warnings = append(warnings, fmt.Sprintf("%s entry %q does not exist; ignored", EnvTrustedConfigDirs, entry))
			continue
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s entry %q cannot be resolved (%v); ignored", EnvTrustedConfigDirs, entry, cleanErr(err)))
			continue
		}
		fi, ok, err := e.stat(resolved)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s entry %q cannot be checked (%v); ignored", EnvTrustedConfigDirs, entry, cleanErr(err)))
			continue
		}
		if !ok {
			warnings = append(warnings, fmt.Sprintf("%s entry %q does not exist; ignored", EnvTrustedConfigDirs, entry))
			continue
		}
		out = append(out, fi)
	}
	return out, warnings, nil
}

// resolve applies EvalSymlinks.
func (e Environment) resolve(path string) (string, error) {
	return e.EvalSymlinks(path)
}

// homeAndAncestors returns the home directory (resolved) and each of its
// ancestors, for the rule that none of them is a workspace root. It
// returns nil, turning the rule off, when there is no home directory or it
// cannot be resolved.
func (e Environment) homeAndAncestors() ([]fs.FileInfo, error) {
	home := e.home()
	if home == "" {
		return nil, nil
	}
	resolved, err := e.resolve(home)
	if err != nil {
		return nil, nil //nolint:nilerr // an unresolvable home turns the home rule off, as documented
	}
	var out []fs.FileInfo
	for dir := resolved; ; {
		fi, ok, err := e.stat(dir)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, fi)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return out, nil
		}
		dir = parent
	}
}

// isAnyOf reports whether dir is (by identity) one of infos.
func (e Environment) isAnyOf(dir string, infos []fs.FileInfo) (bool, error) {
	if len(infos) == 0 {
		return false, nil
	}
	fi, ok, err := e.stat(dir)
	if err != nil || !ok {
		return false, err
	}
	for _, h := range infos {
		if e.SameFile(fi, h) {
			return true, nil
		}
	}
	return false, nil
}
