package releasegate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
)

func fileSHA256(fsys fs.FS, name string) (string, int64, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// VerifyChecksums checks every archive in fsys against its .sha256 sidecar and
// returns the contents of checksums.txt. Sidecars written by Windows runners
// carry CRLF line endings, which are ignored. Every problem is reported, in
// archive order, followed by files outside the expected set.
func VerifyChecksums(fsys fs.FS) (string, error) {
	var problems []error
	sums := map[string]string{}
	for _, archive := range Archives() {
		sum, err := verifyArchive(fsys, archive)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		sums[archive] = sum
	}
	if err := checkNoExtraFiles(fsys, Archives()); err != nil {
		problems = append(problems, err)
	}
	if len(problems) > 0 {
		return "", errors.Join(problems...)
	}
	var out strings.Builder
	for _, archive := range Archives() {
		fmt.Fprintf(&out, "%s  %s\n", sums[archive], archive)
	}
	return out.String(), nil
}

func verifyArchive(fsys fs.FS, archive string) (string, error) {
	sidecar := archive + ".sha256"
	sum, size, err := fileSHA256(fsys, archive)
	if err != nil {
		return "", fmt.Errorf("cannot read archive %s: %w", archive, err)
	}
	if size == 0 {
		return "", fmt.Errorf("archive %s is empty", archive)
	}
	raw, err := fs.ReadFile(fsys, sidecar)
	if err != nil {
		return "", fmt.Errorf("cannot read checksum file %s: %w", sidecar, err)
	}
	if len(raw) == 0 {
		return "", fmt.Errorf("checksum file %s is empty", sidecar)
	}
	want := fmt.Sprintf("%s  %s\n", sum, archive)
	if got := string(bytes.ReplaceAll(raw, []byte("\r"), nil)); got != want {
		return "", fmt.Errorf("checksum file %s does not match %s\n--- computed\n+++ %s\n-%s+%s",
			sidecar, archive, sidecar, want, got)
	}
	return sum, nil
}

// checkNoExtraFiles requires the top level of fsys to hold exactly the archives
// and their sidecars.
func checkNoExtraFiles(fsys fs.FS, archives []string) error {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, a := range archives {
		want[a] = true
		want[a+".sha256"] = true
	}
	var extra []string
	for _, e := range entries {
		if e.Type().IsRegular() && !want[e.Name()] {
			extra = append(extra, e.Name())
		}
	}
	if len(extra) == 0 {
		return nil
	}
	slices.Sort(extra)
	return fmt.Errorf("unexpected files in release directory: %s\nhelp: the directory must hold exactly %d files, the archives and their .sha256 sidecars",
		strings.Join(extra, ", "), len(want))
}
