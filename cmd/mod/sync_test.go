package mod

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/modsync"
)

func TestResolveWorkflowName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		flag    string
		flagSet bool
		args    []string
		want    string
		wantErr bool
	}{
		{name: "flag only", flag: "mirror", flagSet: true, want: "mirror"},
		{name: "positional only", args: []string{"mirror"}, want: "mirror"},
		{name: "both agree", flag: "mirror", flagSet: true, args: []string{"mirror"}, want: "mirror"},
		{name: "both differ", flag: "a", flagSet: true, args: []string{"b"}, wantErr: true},
		{name: "neither", wantErr: true},
		{name: "empty flag", flag: "", flagSet: true, wantErr: true},
		{name: "empty flag with positional", flag: "", flagSet: true, args: []string{"x"}, wantErr: true},
		{name: "empty positional", args: []string{""}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := resolveWorkflowName(tt.flag, tt.flagSet, tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWriteFailures(t *testing.T) {
	t.Parallel()
	const advice = "\nnote: bz does not follow redirects when publishing\nhelp: point registry.http_put(url = ...) at it"
	failure := func(subject, text string) error {
		return &modsync.Failure{Subject: subject, Err: errors.New(text)}
	}
	for _, tc := range []struct {
		name string
		errs []error
		want string
	}{
		{
			name: "distinct causes",
			errs: []error{failure("rules_go@1.0", "write source.json: HTTP 500"), failure("module gazelle", "get metadata: not found")},
			want: "  - rules_go@1.0: write source.json: HTTP 500\n" +
				"  - module gazelle: get metadata: not found\n",
		},
		{
			name: "identical cause",
			errs: []error{failure("rules_go@1.0", "MODULE.bazel is empty or invalid"), failure("rules_go@1.1", "MODULE.bazel is empty or invalid")},
			want: "  - rules_go@1.0, rules_go@1.1: MODULE.bazel is empty or invalid\n",
		},
		{
			name: "shared note and help",
			errs: []error{failure("rules_go@1.0", "HEAD /rules_go/1.0: redirected"+advice), failure("rules_go@1.1", "HEAD /rules_go/1.1: redirected"+advice)},
			want: "  - rules_go@1.0: HEAD /rules_go/1.0: redirected\n" +
				"  - rules_go@1.1: HEAD /rules_go/1.1: redirected\n" +
				"    note: bz does not follow redirects when publishing\n" +
				"    help: point registry.http_put(url = ...) at it\n",
		},
		{
			name: "groups in order of first appearance",
			errs: []error{failure("a@1", "HEAD /a/1: redirected"+advice), failure("b@1", "write: HTTP 500"), failure("c@1", "HEAD /c/1: redirected"+advice)},
			want: "  - a@1: HEAD /a/1: redirected\n" +
				"  - c@1: HEAD /c/1: redirected\n" +
				"    note: bz does not follow redirects when publishing\n" +
				"    help: point registry.http_put(url = ...) at it\n" +
				"  - b@1: write: HTTP 500\n",
		},
		{
			name: "control characters are escaped",
			errs: []error{failure("module bad\x1b]0;x\x07", "invalid module name"), failure("rules_go@1.0", "HEAD /x: redirected to http://a\x1b[31m/x"+"\nnote: from \x1b[2Jserver")},
			want: "  - module bad\\x1b]0;x\\x07: invalid module name\n" +
				"  - rules_go@1.0: HEAD /x: redirected to http://a\\x1b[31m/x\n" +
				"    note: from \\x1b[2Jserver\n",
		},
		{
			name: "error without a subject",
			errs: []error{context.Canceled},
			want: "  - context canceled\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out strings.Builder
			writeFailures(&out, tc.errs)
			if out.String() != tc.want {
				t.Errorf("output:\n%s\nwant:\n%s", out.String(), tc.want)
			}
		})
	}
}

func TestSyncList_EscapesWorkflowTextFromTheConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "bz.star")
	require.NoError(t, os.WriteFile(cfg, []byte(`sync.workflow(
    name = "w\x1b[2J",
    description = "d\x1b]0;x\x07",
    origin = registry.http("https://bcr.bazel.build"),
    destination = registry.file("./out"),
    modules = ["a"],
)
`), 0o644))
	var out bytes.Buffer
	syncCmd.SetOut(&out)
	syncList, syncConfig = true, cfg
	t.Cleanup(func() { syncCmd.SetOut(os.Stdout); syncList, syncConfig = false, "" })

	require.NoError(t, syncCmd.RunE(syncCmd, nil))

	assert.Equal(t, "Available workflows:\n  w\\x1b[2J - d\\x1b]0;x\\x07\n", out.String())
}
