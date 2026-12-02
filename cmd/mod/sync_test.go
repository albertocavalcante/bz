package mod

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/cli"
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

func TestSync_EnvIsReadOnlyForNamesTheUserConfigAllows(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "bz.star")
	require.NoError(t, os.WriteFile(cfg, []byte(`sync.workflow(
    name = "w" + env("BZ_TEST_SUFFIX"),
    origin = registry.http("https://bcr.bazel.build"),
    destination = registry.file("./out"),
    modules = ["a"],
)
`), 0o644))
	t.Setenv("BZ_TEST_SUFFIX", "1")
	syncList, syncConfig = true, cfg
	var out bytes.Buffer
	syncCmd.SetOut(&out)
	t.Cleanup(func() {
		syncCmd.SetOut(os.Stdout)
		syncList, syncConfig = false, ""
		cli.ResetCachedConfig()
	})
	userFile := cli.UserConfigPath()
	require.NotEmpty(t, userFile)

	cli.ResetCachedConfig()
	err := syncCmd.RunE(syncCmd, nil)
	require.EqualError(t, err, "loading config: executing config file: "+cfg+":2:21: env: reading \"BZ_TEST_SUFFIX\" is not allowed\n"+
		"  help: a bz.star may only read variables listed in the user config; add env_allow = [\"BZ_TEST_SUFFIX\"] under [starlark] in "+userFile)

	require.NoError(t, os.MkdirAll(filepath.Dir(userFile), 0o700))
	require.NoError(t, os.WriteFile(userFile, []byte("[starlark]\nenv_allow = [\"BZ_TEST_SUFFIX\"]\n"), 0o600))
	t.Cleanup(func() { _ = os.Remove(userFile) })
	cli.ResetCachedConfig()
	require.NoError(t, syncCmd.RunE(syncCmd, nil))
	assert.Equal(t, "Available workflows:\n  w1\n", out.String())
}

func TestSync_BearerTokenEnvNameIsRefusedBeforeAnyRequest_EvenOnDryRun(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	t.Setenv("BZ_REVIEW_SECRET", "hunter2")
	cfg := filepath.Join(t.TempDir(), "bz.star")
	require.NoError(t, os.WriteFile(cfg, []byte(`sync.workflow(
    name = "w",
    origin = registry.http("`+server.URL+`"),
    destination = registry.http_put(url = "`+server.URL+`", auth = auth.bearer_token(env = "BZ_REVIEW_SECRET")),
    modules = ["a"],
)
`), 0o644))
	syncConfig, syncDryRun = cfg, true
	t.Cleanup(func() { syncConfig, syncDryRun = "", false; cli.ResetCachedConfig() })
	cli.ResetCachedConfig()

	err := syncCmd.RunE(syncCmd, []string{"w"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), `env: reading "BZ_REVIEW_SECRET" is not allowed`)
	assert.Contains(t, err.Error(), "help: a bz.star may only read variables listed in the user config")
	assert.Zero(t, requests.Load(), "no request may leave before the config is accepted")
}
