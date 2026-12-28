// Package dist builds the bz binary for one release target and packages it as
// the archive and .sha256 sidecar the release workflow publishes.
package dist

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/albertocavalcante/bz/internal/releasegate"
)

const (
	cmdPkg      = "github.com/albertocavalcante/bz/cmd"
	shortCommit = 7
	dateLayout  = "2006-01-02T15:04:05Z"
)

// Options describes one archive build.
type Options struct {
	Target  releasegate.Target
	Version string
	Commit  string // full or abbreviated hash; shortened to 7 characters
	Date    time.Time
	Out     string
}

// Builder produces the binary for a target at path.
type Builder func(ctx context.Context, t releasegate.Target, ldflags, path string) error

// Result names the files Build wrote.
type Result struct {
	Archive string
	Sidecar string
}

// LookupTarget finds the release target for a GOOS/GOARCH pair.
func LookupTarget(goos, goarch string) (releasegate.Target, error) {
	var names []string
	for _, t := range releasegate.Targets {
		if t.GOOS == goos && t.GOARCH == goarch {
			return t, nil
		}
		names = append(names, t.GOOS+"/"+t.GOARCH)
	}
	return releasegate.Target{}, fmt.Errorf("unsupported target %s/%s\nhelp: release targets are %s",
		goos, goarch, strings.Join(names, ", "))
}

// Ldflags returns the linker flags the release binary is built with.
func Ldflags(version, commit string, date time.Time) (string, error) {
	if len(commit) < shortCommit {
		return "", fmt.Errorf("commit %q is shorter than %d characters\nhelp: pass the full commit SHA with --commit", commit, shortCommit)
	}
	return fmt.Sprintf("-s -w -X %s.version=%s -X %s.commit=%s -X %s.date=%s",
		cmdPkg, version, cmdPkg, commit[:shortCommit], cmdPkg, date.UTC().Format(dateLayout)), nil
}

// BinaryName is the executable's file name, and its path inside the archive.
func BinaryName(t releasegate.Target) string {
	if t.GOOS == "windows" {
		return "bz.exe"
	}
	return "bz"
}

// Build builds the binary with build, packages it and writes the archive and
// its sidecar into opts.Out.
func Build(ctx context.Context, opts Options, build Builder) (Result, error) {
	ldflags, err := Ldflags(opts.Version, opts.Commit, opts.Date)
	if err != nil {
		return Result{}, err
	}
	work, err := os.MkdirTemp("", "bz-dist-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(work)

	bin := filepath.Join(work, BinaryName(opts.Target))
	if err := build(ctx, opts.Target, ldflags, bin); err != nil {
		return Result{}, fmt.Errorf("building %s: %w", opts.Target.Name, err)
	}
	content, err := os.ReadFile(bin)
	if err != nil {
		return Result{}, err
	}

	var archive []byte
	if opts.Target.GOOS == "windows" {
		archive, err = writeZip(BinaryName(opts.Target), content)
	} else {
		archive, err = writeTarGz(BinaryName(opts.Target), content)
	}
	if err != nil {
		return Result{}, err
	}

	name := opts.Target.Archive()
	sum := sha256.Sum256(archive)
	sidecar := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), name)
	if err := os.MkdirAll(opts.Out, 0o755); err != nil {
		return Result{}, err
	}
	res := Result{Archive: filepath.Join(opts.Out, name), Sidecar: filepath.Join(opts.Out, name+".sha256")}
	outRoot, err := os.OpenRoot(opts.Out)
	if err != nil {
		return Result{}, err
	}
	defer outRoot.Close()
	if err := outRoot.WriteFile(name, archive, 0o644); err != nil {
		return Result{}, err
	}
	if err := outRoot.WriteFile(name+".sha256", []byte(sidecar), 0o644); err != nil {
		return Result{}, err
	}
	return res, nil
}

// GoBuild runs `go build` in the current directory with CGO disabled.
func GoBuild(ctx context.Context, t releasegate.Target, ldflags, path string) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-ldflags", ldflags, "-o", path, ".")
	cmd.Env = append(os.Environ(), "GOOS="+t.GOOS, "GOARCH="+t.GOARCH, "CGO_ENABLED=0")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build failed: %w\n%s", err, strings.TrimSpace(out.String()))
	}
	return nil
}
