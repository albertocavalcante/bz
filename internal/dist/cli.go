package dist

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"
)

const usage = `usage: dist build --goos OS --goarch ARCH --version V --commit SHA [--out DIR] [--date RFC3339]

Builds bz for one release target in the current directory and writes
bz-<target>.tar.gz (bz-<target>.zip for windows) and its .sha256 sidecar to DIR.
--out defaults to dist; --date defaults to the current UTC time.`

// Main runs the dist command and returns the process exit code.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if err := run(ctx, args, GoBuild, time.Now, stdout, stderr); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(stderr, "error: %v\n", err)
		}
		return 2
	}
	return 0
}

func run(ctx context.Context, args []string, build Builder, now func() time.Time, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "build" {
		fmt.Fprintln(stderr, usage)
		return errors.New("expected the subcommand build")
	}
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(stderr)
	goos := fs.String("goos", "", "target GOOS (required)")
	goarch := fs.String("goarch", "", "target GOARCH (required)")
	version := fs.String("version", "", "version without a leading v (required)")
	commit := fs.String("commit", "", "full commit SHA (required)")
	out := fs.String("out", "dist", "output directory")
	date := fs.String("date", "", "build date, RFC 3339 UTC (default: now)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	required := []struct{ name, value string }{{"goos", *goos}, {"goarch", *goarch}, {"version", *version}, {"commit", *commit}}
	for _, r := range required {
		if r.value == "" {
			return fmt.Errorf("--%s is required\nhelp: run dist build -h for the flags", r.name)
		}
	}
	target, err := LookupTarget(*goos, *goarch)
	if err != nil {
		return err
	}
	built := now()
	if *date != "" {
		if built, err = time.Parse(time.RFC3339, *date); err != nil {
			return fmt.Errorf("invalid --date %q: %w\nhelp: use RFC 3339, for example 2026-01-02T03:04:05Z", *date, err)
		}
	}
	res, err := Build(ctx, Options{Target: target, Version: *version, Commit: *commit, Date: built, Out: *out}, build)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, res.Archive)
	fmt.Fprintln(stdout, res.Sidecar)
	return nil
}
