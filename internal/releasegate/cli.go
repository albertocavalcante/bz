package releasegate

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const usage = `usage: releasegate <command>

commands:
  tag <name>                              validate a release tag
  checksums --dir D                       verify archives and write D/checksums.txt
  publish --dir D --tag T --commit SHA [--dry-run]
                                          upload, verify and publish a prerelease
                                          (repository from GITHUB_REPOSITORY)
`

// Main runs the releasegate command line and returns the exit code.
func Main(ctx context.Context, args []string, env func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "tag":
		err = runTag(args[1:])
	case "checksums":
		err = runChecksums(args[1:], stdout)
	case "publish":
		err = runPublish(ctx, args[1:], env, stdout)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n%s", args[0], usage)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func runTag(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("tag takes exactly one argument, the tag name")
	}
	return ValidateTag(args[0])
}

func runChecksums(args []string, stdout io.Writer) error {
	fs := newFlags("checksums")
	dir := fs.String("dir", "", "release directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		return fmt.Errorf("--dir is required")
	}
	sums, err := VerifyChecksums(os.DirFS(*dir))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*dir, checksumsFile), []byte(sums), 0o644); err != nil {
		return err
	}
	fmt.Fprint(stdout, sums)
	return nil
}

func runPublish(ctx context.Context, args []string, env func(string) string, stdout io.Writer) error {
	fs := newFlags("publish")
	dir := fs.String("dir", "", "release directory")
	tag := fs.String("tag", "", "release tag")
	commit := fs.String("commit", "", "commit the archives were built from")
	dry := fs.Bool("dry-run", false, "print the planned calls and make none")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *tag == "" || *commit == "" {
		return fmt.Errorf("--dir, --tag and --commit are required")
	}
	repo := env("GITHUB_REPOSITORY")
	if repo == "" {
		return fmt.Errorf("GITHUB_REPOSITORY is not set\nhelp: set it to owner/name")
	}
	return Publish(ctx, NewGH(), os.DirFS(*dir), PublishOptions{
		Dir: *dir, Repo: repo, Tag: *tag, Commit: *commit, DryRun: *dry, Out: stdout,
	})
}
