package dist

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/albertocavalcante/bz/internal/releasegate"
)

var fakeDate = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

const fullSHA = "0123456789abcdef0123456789abcdef01234567"

func fakeBuild(got *string) Builder {
	return func(_ context.Context, _ releasegate.Target, ldflags, path string) error {
		if got != nil {
			*got = ldflags
		}
		return os.WriteFile(path, []byte("fake binary"), 0o755)
	}
}

func build(t *testing.T, target releasegate.Target, out string) Result {
	t.Helper()
	res, err := Build(context.Background(), Options{Target: target, Version: "1.2.3", Commit: fullSHA, Date: fakeDate, Out: out}, fakeBuild(nil))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestLdflags(t *testing.T) {
	got, err := Ldflags("1.2.3", fullSHA, fakeDate)
	if err != nil {
		t.Fatal(err)
	}
	want := "-s -w -X github.com/albertocavalcante/bz/cmd.version=1.2.3 -X github.com/albertocavalcante/bz/cmd.commit=0123456 -X github.com/albertocavalcante/bz/cmd.date=2026-01-02T03:04:05Z"
	if got != want {
		t.Fatalf("ldflags\n got %s\nwant %s", got, want)
	}
	if _, err := Ldflags("1", "abc", fakeDate); err == nil || !strings.Contains(err.Error(), "help:") {
		t.Fatalf("short commit error = %v", err)
	}
}

func TestBuildEveryTarget(t *testing.T) {
	for _, target := range releasegate.Targets {
		t.Run(target.Name, func(t *testing.T) {
			out := t.TempDir()
			res := build(t, target, out)
			wantName := target.Archive()
			if filepath.Base(res.Archive) != wantName || filepath.Base(res.Sidecar) != wantName+".sha256" {
				t.Fatalf("names = %s, %s", res.Archive, res.Sidecar)
			}
			names := readArchive(t, res.Archive)
			bin := "bz"
			if target.GOOS == "windows" {
				bin = "bz.exe"
			}
			if len(names) != 1 || names[bin] != "fake binary" {
				t.Fatalf("archive contents = %v, want only %s", names, bin)
			}
			data, _ := os.ReadFile(res.Archive)
			sum := sha256.Sum256(data)
			want := hex.EncodeToString(sum[:]) + "  " + wantName + "\n"
			if got, _ := os.ReadFile(res.Sidecar); string(got) != want {
				t.Fatalf("sidecar = %q, want %q", got, want)
			}
		})
	}
}

func TestBuildPassesLdflags(t *testing.T) {
	var got string
	target, _ := LookupTarget("linux", "amd64")
	_, err := Build(context.Background(), Options{Target: target, Version: "9", Commit: fullSHA, Date: fakeDate, Out: t.TempDir()}, fakeBuild(&got))
	if err != nil || !strings.Contains(got, "cmd.commit=0123456 ") {
		t.Fatalf("ldflags = %q, err = %v", got, err)
	}
}

func TestReproducible(t *testing.T) {
	for _, pair := range [][2]string{{"linux", "amd64"}, {"windows", "amd64"}} {
		target, err := LookupTarget(pair[0], pair[1])
		if err != nil {
			t.Fatal(err)
		}
		a := build(t, target, t.TempDir())
		b := build(t, target, t.TempDir())
		da, _ := os.ReadFile(a.Archive)
		db, _ := os.ReadFile(b.Archive)
		if !bytes.Equal(da, db) {
			t.Errorf("%s archives differ between builds", target.Name)
		}
	}
}

func TestLookupTargetRejectsUnknown(t *testing.T) {
	_, err := LookupTarget("plan9", "amd64")
	want := "unsupported target plan9/amd64\nhelp: release targets are linux/amd64, linux/arm64, darwin/arm64, darwin/amd64, windows/amd64"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v", err)
	}
}

func TestRunRequiresFlags(t *testing.T) {
	var out, errb bytes.Buffer
	err := run(context.Background(), []string{"build", "--goos", "linux"}, fakeBuild(nil), time.Now, &out, &errb)
	if err == nil || err.Error() != "--goarch is required\nhelp: run dist build -h for the flags" {
		t.Fatalf("error = %v", err)
	}
}

func TestRunBuilds(t *testing.T) {
	out := t.TempDir()
	var stdout, stderr bytes.Buffer
	args := []string{"build", "--goos", "linux", "--goarch", "arm64", "--version", "1.0.0", "--commit", fullSHA, "--out", out}
	if err := run(context.Background(), args, fakeBuild(nil), func() time.Time { return fakeDate }, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "bz-linux-arm64.tar.gz.sha256")); err != nil {
		t.Fatal(err)
	}
}

func readArchive(t *testing.T, path string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if strings.HasSuffix(path, ".zip") {
		zr, err := zip.OpenReader(path)
		if err != nil {
			t.Fatal(err)
		}
		defer zr.Close()
		for _, f := range zr.File {
			if !f.Modified.Equal(zipEpoch) || f.Mode().Perm() != 0o755 {
				t.Errorf("zip entry %s not normalized: mtime %v mode %v", f.Name, f.Modified, f.Mode())
			}
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			files[f.Name] = string(b)
		}
		return files
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Mode != 0o755 || h.Uid != 0 || h.Gid != 0 || !h.ModTime.Equal(time.Unix(0, 0)) {
			t.Errorf("tar header not normalized: %+v", h)
		}
		b, _ := io.ReadAll(tr)
		files[h.Name] = string(b)
	}
}
