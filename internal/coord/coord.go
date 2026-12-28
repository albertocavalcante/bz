// Package coord validates Bazel module names and versions before they are used
// as path or URL segments. They reach the filesystem and network from untrusted
// sources (arguments, MODULE.bazel files, registry metadata), so every place
// that builds a path from one calls [Validate] first and then [Join] or [Within].
//
// The rules follow Bazel 9.3.3, under src/main/java/com/google/devtools/build/lib:
// module names are RepositoryName.VALID_MODULE_NAME (cmdline/RepositoryName.java)
// and versions are Version.parse (bazel/bzlmod/Version.java), implemented by
// package bazelversion. Bazel also accepts
// the empty version for non-registry overrides; [ValidateVersion] rejects it
// because it cannot name a registry directory. Names and versions are capped at
// [MaxCoordinateLen] bytes. Windows device names ("con") and versions that differ
// only in case are valid in Bazel and accepted here; neither can leave the base.
package coord

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/albertocavalcante/go-bzlmod-ast/bazelversion"
)

// Sentinel errors; returned errors wrap one of these.
var (
	// ErrInvalidModuleName reports a module name that does not follow Bazel's rule.
	ErrInvalidModuleName = errors.New("invalid module name")

	// ErrInvalidVersion reports a version that does not follow Bazel's syntax.
	ErrInvalidVersion = errors.New("invalid module version")

	// ErrInvalidPath reports a relative path that is not a safe registry path.
	ErrInvalidPath = errors.New("invalid registry path")

	// ErrEscapesBase reports a path that resolves outside its base directory.
	ErrEscapesBase = errors.New("path escapes base directory")
)

// Length limits, in bytes.
const (
	// MaxCoordinateLen caps a module name or version.
	MaxCoordinateLen = 255
	// MaxSegmentLen caps any segment of a registry path.
	MaxSegmentLen = 255
	// MaxRegistryPathLen caps a whole registry path.
	MaxRegistryPathLen = 1024
)

// fileSegmentPattern restricts registry path segments below the version
// directory (file names such as "MODULE.bazel", ".bazelignore" or
// "patches/fix.patch"): no separators, and none of '%', '?', '#', ':',
// whitespace or control characters. A leading dot is allowed because BCR
// overlays ship dotfiles; ".", "..", all-dot segments, ".git" and ".bz-"
// (any case) are refused separately by [ValidateRegistryPath].
var fileSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)

// moduleFileSegmentPattern restricts the file segment of a path directly
// under a module directory ("metadata.json"): no leading dot.
var moduleFileSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9_+-][A-Za-z0-9._+-]*$`)

// tempFilePrefix starts the names of the temporary files bz stages registry
// writes in; no registry path segment may start with it.
const tempFilePrefix = ".bz-"

// moduleNamePattern is RepositoryName.VALID_MODULE_NAME (lib/cmdline/RepositoryName.java, 9.3.3).
var moduleNamePattern = regexp.MustCompile(`^[a-z]([a-z0-9._-]*[a-z0-9])?$`)

// ValidateModuleName reports whether name is a valid Bazel module name.
func ValidateModuleName(name string) error {
	if len(name) > MaxCoordinateLen {
		return fmt.Errorf("%w: name is %d bytes, longer than the %d-byte limit", ErrInvalidModuleName, len(name), MaxCoordinateLen)
	}
	if !moduleNamePattern.MatchString(name) {
		return fmt.Errorf("%w %q: must start with a lowercase letter, end with a lowercase letter or digit, "+
			"and contain only a-z, 0-9, '.', '-' and '_'", ErrInvalidModuleName, name)
	}
	return nil
}

// versionProblem words a bazelversion parse failure, naming the release or
// prerelease part it is in.
func versionProblem(version, message string) string {
	const tooLarge = "numeric version segment is too large: "
	release, _, _ := strings.Cut(version, "+")
	release, prerelease, hasPre := strings.Cut(release, "-")
	part := func(contains func(string) bool) string {
		if hasPre && !contains(release) && contains(prerelease) {
			return "prerelease"
		}
		return "release"
	}
	switch {
	case message == "does not match version pattern":
		return "must match RELEASE[-PRERELEASE][+BUILD] using only A-Z, a-z, 0-9, '.', '-' and '+'"
	case message == "identifier is empty":
		return part(func(s string) bool {
			return s == "" || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") || strings.Contains(s, "..")
		}) + " has an empty identifier"
	case strings.HasPrefix(message, tooLarge):
		ident := strings.TrimPrefix(message, tooLarge)
		return part(func(s string) bool { return slices.Contains(strings.Split(s, "."), ident) }) +
			fmt.Sprintf(" numeric identifier %q is too large", ident)
	}
	return message
}

// ValidateVersion reports whether version is a non-empty valid Bazel module
// version. The empty version (used by Bazel for overridden modules) is
// rejected because it cannot name a registry directory.
func ValidateVersion(version string) error {
	if version == "" {
		return fmt.Errorf("%w: version is empty (overridden modules have no registry version)", ErrInvalidVersion)
	}
	if len(version) > MaxCoordinateLen {
		return fmt.Errorf("%w: version is %d bytes, longer than the %d-byte limit", ErrInvalidVersion, len(version), MaxCoordinateLen)
	}
	if _, err := bazelversion.Parse(version); err != nil {
		if pe, ok := errors.AsType[*bazelversion.ParseError](err); ok {
			return fmt.Errorf("%w %q: %s", ErrInvalidVersion, version, versionProblem(version, pe.Message))
		}
		return fmt.Errorf("%w %q: %w", ErrInvalidVersion, version, err)
	}
	return nil
}

// Validate validates a module name and version together.
func Validate(name, version string) error {
	if err := ValidateModuleName(name); err != nil {
		return err
	}
	return ValidateVersion(version)
}

// ValidateRegistryPath validates a slash-separated path relative to a
// registry's modules directory, such as "rules_go/0.50.0/MODULE.bazel",
// "rules_go/metadata.json" or "rules_go/0.50.0/patches/fix.patch".
//
// The first segment must be a valid module name. With three or more
// segments the second must be a valid version. Every later (file) segment
// must match [A-Za-z0-9._+-]+, so it has none of '%', '?', '#', ':',
// whitespace or control characters. Below a version directory a file segment
// may start with a dot (".bazelignore"); a file directly under a module
// directory may not. No segment may be ".git" in any letter case (also with
// trailing dots, which Windows ignores) or start with ".bz-" in any letter
// case, which bz uses for its temporary files. A segment made only of dots is
// refused. Segments are capped at [MaxSegmentLen] bytes and
// the whole path at [MaxRegistryPathLen] bytes.
func ValidateRegistryPath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\\x00") || filepath.IsAbs(p) {
		return fmt.Errorf("%w %q", ErrInvalidPath, p)
	}
	if len(p) > MaxRegistryPathLen {
		return fmt.Errorf("%w: path is %d bytes, longer than the %d-byte limit", ErrInvalidPath, len(p), MaxRegistryPathLen)
	}
	segs := strings.Split(p, "/")
	if len(segs) < 2 {
		return fmt.Errorf("%w %q: want <module>/<file> or <module>/<version>/<file>", ErrInvalidPath, p)
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return fmt.Errorf("%w %q: empty, '.' or '..' segment", ErrInvalidPath, p)
		}
		if strings.EqualFold(strings.TrimRight(s, "."), ".git") {
			return fmt.Errorf("%w %q: '.git' segment", ErrInvalidPath, p)
		}
		if strings.Trim(s, ".") == "" {
			return fmt.Errorf("%w %q: segment made only of dots", ErrInvalidPath, p)
		}
		if len(s) >= len(tempFilePrefix) && strings.EqualFold(s[:len(tempFilePrefix)], tempFilePrefix) {
			return fmt.Errorf("%w %q: segment starts with reserved %q prefix", ErrInvalidPath, p, tempFilePrefix)
		}
		if len(s) > MaxSegmentLen {
			return fmt.Errorf("%w %q: segment longer than the %d-byte limit", ErrInvalidPath, p, MaxSegmentLen)
		}
	}
	if err := ValidateModuleName(segs[0]); err != nil {
		return fmt.Errorf("%w %q: %w", ErrInvalidPath, p, err)
	}
	files, pattern := segs[1:], moduleFileSegmentPattern
	if len(segs) >= 3 {
		pattern = fileSegmentPattern
		if err := ValidateVersion(segs[1]); err != nil {
			return fmt.Errorf("%w %q: %w", ErrInvalidPath, p, err)
		}
		files = segs[2:]
	}
	for _, f := range files {
		if !pattern.MatchString(f) {
			return fmt.Errorf("%w %q: file segment %q must match %s", ErrInvalidPath, p, f, pattern)
		}
	}
	return nil
}

// Within reports an error unless target is base itself or lies lexically
// inside base. Both paths are cleaned and made absolute first. The check is
// purely lexical: it does not resolve symbolic links that already exist
// inside base.
func Within(base, target string) error {
	absBase, err := filepath.Abs(base)
	if err != nil {
		return fmt.Errorf("resolve base: %w", err)
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("resolve target: %w", err)
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return fmt.Errorf("%w: %q is not under %q", ErrEscapesBase, target, base)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: %q is not under %q", ErrEscapesBase, target, base)
	}
	return nil
}

// Join joins elems onto base and verifies that the result lies strictly
// inside base (not base itself). Use it after validating the coordinates
// that make up elems; it is a second layer, not a substitute.
func Join(base string, elems ...string) (string, error) {
	joined := filepath.Join(append([]string{base}, elems...)...)
	if err := Within(base, joined); err != nil {
		return "", err
	}
	if filepath.Clean(joined) == filepath.Clean(base) {
		return "", fmt.Errorf("%w: %q resolves to the base directory itself", ErrEscapesBase, filepath.Join(elems...))
	}
	return joined, nil
}
