package releasegate

import (
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func TestVerifyChecksumsGolden(t *testing.T) {
	want, err := os.ReadFile("testdata/checksums.golden.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, err := VerifyChecksums(releaseFS())
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("checksums.txt =\n%s\nwant\n%s", got, want)
	}
}

func TestVerifyChecksumsFailures(t *testing.T) {
	const win = "bz-windows-amd64.zip"
	tests := []struct {
		name   string
		mutate func(fstest.MapFS)
		want   string
	}{
		{"tampered archive", func(m fstest.MapFS) { m["bz-linux-amd64.tar.gz"].Data = []byte("tampered") },
			"checksum file bz-linux-amd64.tar.gz.sha256 does not match bz-linux-amd64.tar.gz"},
		{"tampered sidecar", func(m fstest.MapFS) {
			m[win+".sha256"].Data = []byte(strings.Repeat("0", 64) + "  " + win + "\r\n")
		}, "checksum file bz-windows-amd64.zip.sha256 does not match bz-windows-amd64.zip"},
		{"sidecar names other file", func(m fstest.MapFS) {
			m[win+".sha256"].Data = []byte(sumOf(archiveBody(win)) + "  other.zip\r\n")
		}, "does not match bz-windows-amd64.zip"},
		{"missing archive", func(m fstest.MapFS) { delete(m, "bz-darwin-arm64.tar.gz") },
			"cannot read archive bz-darwin-arm64.tar.gz"},
		{"missing sidecar", func(m fstest.MapFS) { delete(m, win+".sha256") },
			"cannot read checksum file bz-windows-amd64.zip.sha256"},
		{"empty archive", func(m fstest.MapFS) { m[win].Data = nil }, "archive bz-windows-amd64.zip is empty"},
		{"empty sidecar", func(m fstest.MapFS) { m[win+".sha256"].Data = nil }, "checksum file bz-windows-amd64.zip.sha256 is empty"},
		{"extra file", func(m fstest.MapFS) { m["notes.txt"] = &fstest.MapFile{Data: []byte("x")} },
			"unexpected files in release directory: notes.txt"},
		{"stale checksums.txt", func(m fstest.MapFS) { m[checksumsFile] = &fstest.MapFile{Data: []byte("x")} },
			"unexpected files in release directory: checksums.txt"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := releaseFS()
			tc.mutate(m)
			got, err := VerifyChecksums(m)
			if err == nil {
				t.Fatalf("VerifyChecksums succeeded:\n%s", got)
			}
			if got != "" || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got (%q, %v), want error containing %q", got, err, tc.want)
			}
		})
	}
}

func TestVerifyChecksumsReportsEveryProblem(t *testing.T) {
	m := releaseFS()
	m["bz-linux-amd64.tar.gz"].Data = []byte("tampered")
	delete(m, "bz-windows-amd64.zip")
	_, err := VerifyChecksums(m)
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"bz-linux-amd64.tar.gz.sha256 does not match", "cannot read archive bz-windows-amd64.zip"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestVerifyChecksumsIgnoresNonRegularEntries(t *testing.T) {
	m := releaseFS()
	m["link"] = &fstest.MapFile{Mode: fs.ModeSymlink | 0o777, Data: []byte("bz-linux-amd64.tar.gz")}
	m["subdir/file"] = &fstest.MapFile{Data: []byte("x")}
	if _, err := VerifyChecksums(m); err != nil {
		t.Errorf("symlinks and directories must not count as files, as with find -type f: %v", err)
	}
}
