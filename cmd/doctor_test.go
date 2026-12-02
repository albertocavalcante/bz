package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/albertocavalcante/bz/internal/bazelpin"
	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/module"
	"github.com/albertocavalcante/bz/internal/testutil"
)

// MockCommandRunner is used for mocking exec.Command calls
type MockCommandRunner struct {
	Output   string
	Error    error
	NotFound bool // LookPath fails as if bazel were not in PATH
	Ran      bool // Run was called
}

func (m *MockCommandRunner) LookPath(name string) (string, error) {
	if m.NotFound {
		return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
	}
	return "/usr/local/bin/" + name, nil
}

func (m *MockCommandRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	m.Ran = true
	return m.Output, m.Error
}

func setupDoctorTest(t *testing.T) string {
	t.Helper()

	// The working directory is reported with symlinks resolved (/var is a
	// link on macOS), so tests compare against the resolved path.
	tmpDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Chdir(tmpDir)

	return tmpDir
}

func resetDoctorFlags() {
	doctorFormat = "text"
	doctorRunBazel = false
}

func TestDoctorCmd_BazelInstallationCheck_Success(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()
	doctorRunBazel = true

	// Create MODULE.bazel to satisfy that check
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Create .bazelversion to satisfy that check
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check with a test server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "Bazel found at /usr/local/bin/bazel")
	assert.Contains(t, output, "bazel --version reports 7.0.0")
}

func TestDoctorCmd_BazelInstallationCheck_NotInstalled(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create MODULE.bazel to satisfy that check
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Mock bazel missing from PATH
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{NotFound: true}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check with a test server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.Error(t, err) // Should return error when issues found

	output := buf.String()
	assert.Contains(t, output, "Bazel not found")
}

func TestDoctorCmd_ModuleBazelCheck_Exists(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create MODULE.bazel
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Create .bazelversion to satisfy that check
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "MODULE.bazel found")
}

func TestDoctorCmd_ModuleBazelCheck_NotFound(t *testing.T) {
	_ = setupDoctorTest(t)
	resetDoctorFlags()

	// Don't create MODULE.bazel

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.Error(t, err) // Should return error when issues found

	output := buf.String()
	assert.Contains(t, output, "MODULE.bazel not found")
	assert.Contains(t, output, "bz init")
}

func TestDoctorCmd_BazelVersionCheck_Exists(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create MODULE.bazel
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Create .bazelversion
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "Bazel 7.0.0 selected by "+filepath.Join(tmpDir, ".bazelversion"))
	assert.Contains(t, output, "7.0.0")
}

func TestDoctorCmd_BazelVersionCheck_NotFound(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create MODULE.bazel
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Don't create .bazelversion

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err) // a missing .bazelversion is only a warning

	output := buf.String()
	assert.Contains(t, output, "No Bazel version pinned in "+tmpDir)
	assert.Contains(t, output, "No issues found (2 warnings)", "an unpinned version and an unknown Bzlmod status")
}

func TestDoctorCmd_BzlmodEnabledCheck_Enabled(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create MODULE.bazel
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Create .bazelversion to satisfy that check
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Create .bazelrc with bzlmod enabled
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelrc"),
		[]byte("common --enable_bzlmod"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "Bzlmod enabled")
}

func TestDoctorCmd_BzlmodEnabledCheck_NoBazelrc(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create MODULE.bazel
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Create .bazelversion to satisfy that check
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Don't create .bazelrc

	// Mock bazel command (Bazel 7+ has bzlmod enabled by default)
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	// Bazel 7+ has bzlmod enabled by default
	assert.Contains(t, output, "Bzlmod enabled")
}

func TestDoctorCmd_BzlmodEnabledCheck_Bazel6WithoutExplicitEnable(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create MODULE.bazel
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Create .bazelrc without explicit bzlmod flag
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelrc"),
		[]byte("build --jobs=8"),
		0o644,
	))

	// Bazel 6 does not enable Bzlmod by default
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bazelversion"), []byte("6.4.0\n"), 0o644))

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.Error(t, err) // Should return error when issues found

	output := buf.String()
	assert.Contains(t, output, "Bzlmod not enabled: Bazel 6.4.0 needs --enable_bzlmod")
}

func TestDoctorCmd_RegistryConnectivityCheck_Reachable(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create MODULE.bazel
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Create .bazelversion to satisfy that check
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check with a healthy server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "Registry reachable")
}

func TestDoctorCmd_RegistryConnectivityCheck_Unreachable(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create MODULE.bazel
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Create .bazelversion to satisfy that check
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	serverURL := testutil.RefusingURL(t)

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = serverURL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.Error(t, err) // Should return error when issues found

	output := buf.String()
	assert.Contains(t, output, "Registry unreachable")
}

func TestDoctorCmd_JSONOutput(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()
	doctorFormat = "json"

	// Create MODULE.bazel
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Create .bazelversion
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err)

	// Parse JSON output
	var result DoctorResult
	err = json.Unmarshal(buf.Bytes(), &result)
	require.NoError(t, err)

	assert.Len(t, result.Checks, 7)
	assert.Equal(t, 0, result.IssueCount)
}

func TestDoctorCmd_JSONOutput_WithIssues(t *testing.T) {
	_ = setupDoctorTest(t)
	resetDoctorFlags()
	doctorFormat = "json"

	// Don't create MODULE.bazel - this will cause an issue

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.Error(t, err) // Should return error when issues found

	// Parse JSON output
	var result DoctorResult
	err = json.Unmarshal(buf.Bytes(), &result)
	require.NoError(t, err)

	assert.Greater(t, result.IssueCount, 0)

	// Find the MODULE.bazel check
	var moduleCheck *DoctorCheck
	for i := range result.Checks {
		if result.Checks[i].Name == "module_bazel" {
			moduleCheck = &result.Checks[i]
			break
		}
	}
	require.NotNil(t, moduleCheck)
	assert.Equal(t, "fail", moduleCheck.Status)
	assert.NotEmpty(t, moduleCheck.Suggestion)
}

func TestDoctorCmd_AllChecksPassed(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create all required files
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelrc"),
		[]byte("common --enable_bzlmod"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "All checks passed")
}

func TestDoctorCmd_IssuesFound(t *testing.T) {
	_ = setupDoctorTest(t)
	resetDoctorFlags()

	// No bazel and no MODULE.bazel: two issues (.bazelversion is only a warning)
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{NotFound: true}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.Error(t, err)
	assert.Equal(t, "2 issues found", err.Error())

	output := buf.String()
	assert.Contains(t, output, "2 issues found")
}

func TestDoctorCmd_ChecksHeader(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create MODULE.bazel
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	// Create .bazelversion to satisfy that check
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Mock registry check
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	oldRegistryURL := defaultDoctorRegistryURL
	defaultDoctorRegistryURL = server.URL
	t.Cleanup(func() { defaultDoctorRegistryURL = oldRegistryURL })

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	_ = doctorCmd.RunE(doctorCmd, []string{})

	output := buf.String()
	assert.Contains(t, output, "Checking Bazel setup")
}

func TestParseBazelVersion(t *testing.T) {
	tests := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{"bazel 7.0.0", "7.0.0", false},
		{"bazel 6.4.0", "6.4.0", false},
		{"bazel 7.1.0-rc1", "7.1.0-rc1", false},
		{"Build label: 7.0.0", "7.0.0", false},
		{"", "", true},
		{"invalid output", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := parseBazelVersion(tt.input)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestMajorVersion(t *testing.T) {
	for _, tt := range []struct {
		version string
		want    int
	}{
		{"7.0.0", 7},
		{"7.0.0-rc1", 7},
		{"9.1.0", 9},
		{"6.4.0", 6},
		{"latest", -1},
		{"", -1},
		{"-1.0.0", -1},
	} {
		t.Run(tt.version, func(t *testing.T) {
			assert.Equal(t, tt.want, majorVersion(tt.version))
		})
	}
}

func TestDoctorCmd_OfflineMode_SkipsRegistryCheck(t *testing.T) {
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)

	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

	// Create required files
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Set offline mode via environment variable
	t.Setenv("BZ_OFFLINE", "1")

	// Don't set up a registry server - it should be skipped in offline mode

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err)

	output := buf.String()
	// Should indicate registry check was skipped
	assert.Contains(t, output, "Registry connectivity")
	assert.Contains(t, output, "skipped")
	assert.Contains(t, output, "offline")
}

func TestDoctorCmd_OfflineMode_JSON_SkipsRegistryCheck(t *testing.T) {
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)

	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()
	doctorFormat = "json"

	// Create required files
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "MODULE.bazel"),
		[]byte(`module(name = "test", version = "1.0.0")`),
		0o644,
	))

	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, ".bazelversion"),
		[]byte("7.0.0"),
		0o644,
	))

	// Mock bazel command
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 7.0.0",
		Error:  nil,
	}
	t.Cleanup(func() { commandRunner = oldRunner })

	// Set offline mode via environment variable
	t.Setenv("BZ_OFFLINE", "1")

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })

	err := doctorCmd.RunE(doctorCmd, []string{})
	require.NoError(t, err)

	// Parse JSON output
	var result DoctorResult
	err = json.Unmarshal(buf.Bytes(), &result)
	require.NoError(t, err)

	// Find the registry check
	var regCheck *DoctorCheck
	for i := range result.Checks {
		if result.Checks[i].Name == "registry_connectivity" {
			regCheck = &result.Checks[i]
			break
		}
	}
	require.NotNil(t, regCheck)
	assert.Equal(t, "skipped", regCheck.Status)
	assert.Contains(t, regCheck.Message, "offline")
}

// quietDoctor silences text output so checks can be called directly.
func quietDoctor(t *testing.T) {
	t.Helper()
	cli.ResetCachedConfig()
	t.Cleanup(cli.ResetCachedConfig)
	doctorFormat = "json"
	t.Cleanup(resetDoctorFlags)
}

// A failing bazel and unreadable output are different findings, and a failure
// shows its cause. A pinned release that bazel does not report is a warning.
func TestCheckBazelRuns(t *testing.T) {
	const rerun = "Run 'bazel --version' to see the full error; with Bazelisk, check that the selected version names a Bazel release"
	const bazel = "/usr/local/bin/bazel"
	pinned := bazelpin.Pin{Version: "8.4.1", Source: bazelpin.SourceBazelversion, Path: "/ws/.bazelversion"}
	for _, tc := range []struct {
		name    string
		runner  MockCommandRunner
		pin     bazelpin.Pin
		path    string
		env     map[string]string
		want    DoctorCheck
		version string
	}{
		{
			name:    "runs and reports",
			runner:  MockCommandRunner{Output: "bazel 7.4.1\n"},
			want:    DoctorCheck{Name: "bazel_runs", Status: statusPass, Message: "bazel --version reports 7.4.1"},
			version: "7.4.1",
		},
		{
			name:    "agrees with the pin",
			runner:  MockCommandRunner{Output: "bazel 8.4.1\n"},
			pin:     pinned,
			want:    DoctorCheck{Name: "bazel_runs", Status: statusPass, Message: "bazel --version reports 8.4.1"},
			version: "8.4.1",
		},
		{
			name:   "differs from the pin",
			runner: MockCommandRunner{Output: "bazel 8.4.0\n"},
			pin:    pinned,
			want: DoctorCheck{Name: "bazel_runs", Status: statusWarn, Message: "bazel reports 8.4.0 but /ws/.bazelversion pins 8.4.1",
				Suggestion: "A .bazeliskrc in your home directory, or a bazel that is not Bazelisk, can select another release"},
			version: "8.4.0",
		},
		{
			name:    "a label is not compared",
			runner:  MockCommandRunner{Output: "bazel 8.4.0\n"},
			pin:     bazelpin.Pin{Version: "8.x", Source: bazelpin.SourceEnv},
			want:    DoctorCheck{Name: "bazel_runs", Status: statusPass, Message: "bazel --version reports 8.4.0"},
			version: "8.4.0",
		},
		{
			name:   "Bazelisk cannot resolve the version",
			runner: MockCommandRunner{Output: "\n2026/12/01 10:00:00 could not resolve the version 'banana' to an actual version number\n", Error: errors.New("exit status 1")},
			want: DoctorCheck{Name: "bazel_runs", Status: statusFail,
				Message: "bazel --version failed: 2026/12/01 10:00:00 could not resolve the version 'banana' to an actual version number", Suggestion: rerun},
		},
		{
			name:   "fails without output",
			runner: MockCommandRunner{Error: errors.New("exit status 127")},
			want:   DoctorCheck{Name: "bazel_runs", Status: statusFail, Message: "bazel --version failed: exit status 127", Suggestion: rerun},
		},
		{
			name:   "control characters in the output",
			runner: MockCommandRunner{Output: "\x1b[31mboom", Error: errors.New("exit status 1")},
			want:   DoctorCheck{Name: "bazel_runs", Status: statusFail, Message: `bazel --version failed: \x1b[31mboom`, Suggestion: rerun},
		},
		{
			name:   "unparseable output",
			runner: MockCommandRunner{Output: "hello\nworld"},
			want: DoctorCheck{Name: "bazel_runs", Status: statusFail,
				Message: "Could not parse the Bazel version from: world", Suggestion: "Run 'bazel --version' manually to check"},
		},
		{
			name:   "bazel is not in PATH",
			path:   "-",
			runner: MockCommandRunner{Output: "bazel 7.4.1"},
			want:   DoctorCheck{Name: "bazel_runs", Status: statusSkipped, Message: "bazel --version not run: bazel is not in PATH"},
		},
		{
			name:   "unknown network mode",
			runner: MockCommandRunner{Output: "bazel 7.4.1"},
			env:    map[string]string{"BZ_OFFLINE": "maybe"},
			want: DoctorCheck{Name: "bazel_runs", Status: statusSkipped,
				Message: "bazel --version not run: the network mode is unknown because the configuration did not load (see the config check)"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quietDoctor(t)
			doctorRunBazel = true
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			runner := tc.runner
			oldRunner := commandRunner
			commandRunner = &runner
			t.Cleanup(func() { commandRunner = oldRunner })
			path := bazel
			if tc.path == "-" {
				path = ""
			}

			check, version := checkBazelRuns(context.Background(), io.Discard, path, tc.pin)
			assert.Equal(t, tc.want, check)
			assert.Equal(t, tc.version, version)
			assert.Equal(t, tc.want.Status != statusSkipped, runner.Ran)
		})
	}
}

func TestCheckBazelRuns_NotRunWithoutTheFlag(t *testing.T) {
	quietDoctor(t)
	runner := &MockCommandRunner{Output: "bazel 7.4.1"}
	oldRunner := commandRunner
	commandRunner = runner
	t.Cleanup(func() { commandRunner = oldRunner })

	check, version := checkBazelRuns(context.Background(), io.Discard, "/usr/local/bin/bazel", bazelpin.Pin{})

	assert.Equal(t, DoctorCheck{Name: "bazel_runs", Status: statusSkipped, Message: "bazel --version not run; pass --run-bazel"}, check)
	assert.Empty(t, version)
	assert.False(t, runner.Ran)
}

func TestCheckBazelInstalled(t *testing.T) {
	const install = "Install Bazelisk (https://github.com/bazelbuild/bazelisk), which provides the bazel command, or Bazel (https://bazel.build/install)"
	quietDoctor(t)
	t.Setenv("PATH", t.TempDir())
	check, path := checkBazelInstalled(io.Discard)
	assert.Equal(t, DoctorCheck{Name: "bazel_installed", Status: statusFail, Message: "Bazel not found in PATH", Suggestion: install}, check)
	assert.Empty(t, path)
}

// Run from a subdirectory, doctor finds MODULE.bazel upward and reads
// .bazelversion and .bazelrc from that workspace root.
func TestDoctorCmd_FindsWorkspaceRootUpward(t *testing.T) {
	quietDoctor(t)
	root := setupDoctorTest(t)
	for name, content := range map[string]string{
		"MODULE.bazel":  `module(name = "test", version = "1.0.0")`,
		".bazelversion": "7.4.1\n",
		".bazelrc":      "# Bzlmod off for now\ncommon --noenable_bzlmod\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0o644))
	}
	sub := filepath.Join(root, "pkg", "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	t.Chdir(sub)
	modulePath, err := module.Find()
	require.NoError(t, err)
	workspace := filepath.Dir(modulePath)

	moduleCheck, gotRoot := checkModuleBazel(io.Discard)
	versionCheck, pinned := checkBazelVersion(io.Discard, gotRoot)
	assert.Equal(t, DoctorCheck{Name: "module_bazel", Status: statusPass, Message: "MODULE.bazel found (" + modulePath + ")"}, moduleCheck)
	assert.Equal(t, workspace, gotRoot)
	assert.Equal(t, DoctorCheck{Name: "bazel_version", Status: statusPass, Message: "Bazel 7.4.1 selected by " + filepath.Join(workspace, ".bazelversion")}, versionCheck)
	assert.Equal(t, DoctorCheck{Name: "bzlmod_enabled", Status: statusFail, Message: "Bzlmod disabled by .bazelrc:2",
		Suggestion: "Remove the option that disables Bzlmod from that line"}, checkBzlmodEnabled(io.Discard, gotRoot, pinned.Version))
}

func TestCheckBazelVersion(t *testing.T) {
	const unpinned = "Bazelisk uses the latest Bazel release; add .bazelversion to pin one"
	const trust = "Check that you trust that host before running bazel here"
	const none = "No Bazel version pinned in {root} (USE_BAZEL_VERSION, .bazeliskrc, .bazelversion)"
	for _, tc := range []struct {
		name         string
		env          string
		bazeliskrc   string
		homerc       string
		bazelversion string
		want         DoctorCheck
		pin          bazelpin.Pin
	}{
		{name: "nothing pins one", want: DoctorCheck{Status: statusWarn, Message: none, Suggestion: unpinned}},
		{name: "empty .bazelversion", bazelversion: "\n", want: DoctorCheck{Status: statusWarn, Message: none, Suggestion: unpinned}},
		{name: ".bazelversion first line", bazelversion: "8.0.0\n# comment\n", want: DoctorCheck{Status: statusPass, Message: "Bazel 8.0.0 selected by {root}/.bazelversion"},
			pin: bazelpin.Pin{Version: "8.0.0", Source: ".bazelversion", Path: "{root}/.bazelversion"}},
		{name: ".bazeliskrc beats .bazelversion", bazeliskrc: "USE_BAZEL_VERSION=8.1.0\n", bazelversion: "8.0.0\n",
			want: DoctorCheck{Status: statusPass, Message: "Bazel 8.1.0 selected by USE_BAZEL_VERSION in {root}/.bazeliskrc"},
			pin:  bazelpin.Pin{Version: "8.1.0", Source: ".bazeliskrc", Path: "{root}/.bazeliskrc"}},
		{name: "the home .bazeliskrc beats .bazelversion", homerc: "USE_BAZEL_VERSION=8.2.0\n", bazelversion: "7.4.1\n",
			want: DoctorCheck{Status: statusPass, Message: "Bazel 8.2.0 selected by USE_BAZEL_VERSION in {home}/.bazeliskrc"},
			pin:  bazelpin.Pin{Version: "8.2.0", Source: ".bazeliskrc", Path: "{home}/.bazeliskrc"}},
		{name: "environment beats both", env: "9.0.0", bazeliskrc: "USE_BAZEL_VERSION=8.1.0\n", bazelversion: "8.0.0\n",
			want: DoctorCheck{Status: statusPass, Message: "Bazel 9.0.0 selected by USE_BAZEL_VERSION"}, pin: bazelpin.Pin{Version: "9.0.0", Source: "USE_BAZEL_VERSION"}},
		{name: "escaped", bazelversion: "7.4.1\x1b[2J", want: DoctorCheck{Status: statusPass, Message: `Bazel 7.4.1\x1b[2J selected by {root}/.bazelversion`},
			pin: bazelpin.Pin{Version: "7.4.1\x1b[2J", Source: ".bazelversion", Path: "{root}/.bazelversion"}},
		{name: "download host chosen by the repository", bazeliskrc: "BAZELISK_BASE_URL=https://dl.example\nBAZELISK_FORMAT_URL=https://dl.example/%v\n", bazelversion: "8.0.0\n",
			want: DoctorCheck{Status: statusWarn, Message: "Bazel 8.0.0 selected by {root}/.bazelversion; {root}/.bazeliskrc sets BAZELISK_BASE_URL and BAZELISK_FORMAT_URL, a download host that file chose", Suggestion: trust},
			pin: bazelpin.Pin{Version: "8.0.0", Source: ".bazelversion", Path: "{root}/.bazelversion",
				DownloadKeys: []string{"BAZELISK_BASE_URL", "BAZELISK_FORMAT_URL"}, DownloadFile: "{root}/.bazeliskrc"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quietDoctor(t)
			t.Setenv("USE_BAZEL_VERSION", tc.env)
			t.Setenv("BAZELISK_BASE_URL", "")
			t.Setenv("BAZELISK_FORMAT_URL", "")
			root, home := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			for path, content := range map[string]string{
				filepath.Join(root, ".bazeliskrc"): tc.bazeliskrc, filepath.Join(root, ".bazelversion"): tc.bazelversion, filepath.Join(home, ".bazeliskrc"): tc.homerc,
			} {
				if content != "" {
					require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
				}
			}
			expand := strings.NewReplacer("{root}", root, "{home}", home).Replace
			want := tc.want
			want.Name = "bazel_version"
			want.Message = expand(want.Message)
			wantPin := tc.pin
			wantPin.Path, wantPin.DownloadFile = expand(wantPin.Path), expand(wantPin.DownloadFile)

			check, pin := checkBazelVersion(io.Discard, root)

			assert.Equal(t, want, check)
			assert.Equal(t, wantPin, pin)
		})
	}
}

func ptr(s string) *string { return &s }

// The check combines the .bazelrc setting with the Bazel version: Bazel 9
// ignores the flag, 7 and 8 default to on, and an unknown version is reported
// as unknown rather than as enabled.
func TestCheckBzlmodEnabled(t *testing.T) {
	const unknownVersion = "Bzlmod status unknown: the Bazel version is not known and the workspace .bazelrc does not set --enable_bzlmod"
	for _, tc := range []struct {
		name    string
		bazelrc string
		version string
		want    DoctorCheck
	}{
		{"default in 7", "", "7.0.0", DoctorCheck{Status: statusPass, Message: "Bzlmod enabled (default in Bazel 7+; the workspace .bazelrc does not set it)"}},
		{"off by default in 6", "", "6.4.0", DoctorCheck{Status: statusFail, Message: "Bzlmod not enabled: Bazel 6.4.0 needs --enable_bzlmod", Suggestion: "Add 'common --enable_bzlmod' to .bazelrc"}},
		{"unknown version", "", "latest", DoctorCheck{Status: statusWarn, Message: unknownVersion}},
		{"no version", "", "", DoctorCheck{Status: statusWarn, Message: unknownVersion}},
		{"enabled", "common --enable_bzlmod", "6.4.0", DoctorCheck{Status: statusPass, Message: "Bzlmod enabled by .bazelrc:1"}},
		{"disabled in 8", "common --noenable_bzlmod", "8.4.2", DoctorCheck{Status: statusFail, Message: "Bzlmod disabled by .bazelrc:1",
			Suggestion: "Remove the option that disables Bzlmod from that line"}},
		{"always on in 9", "", "9.0.0", DoctorCheck{Status: statusPass, Message: "Bzlmod enabled (always on in Bazel 9+)"}},
		{"disabling has no effect in 9", "common --noenable_bzlmod", "9.0.0", DoctorCheck{Status: statusPass,
			Message: "Bzlmod enabled (always on in Bazel 9+; the setting at .bazelrc:1 has no effect)"}},
		{"disabled with an unknown version", "common --noenable_bzlmod", "", DoctorCheck{Status: statusWarn,
			Message: "Bzlmod disabled by .bazelrc:1 unless Bazel is 9 or newer, which ignores it; the Bazel version is not known"}},
		{"invalid .bazelrc", "common --enable_bzlmod=maybe", "8.4.2", DoctorCheck{Status: statusFail,
			Message: "Cannot evaluate the workspace .bazelrc: .bazelrc:1: --enable_bzlmod=maybe is not a boolean", Suggestion: "Bazel reports the same problem; fix the file it names"}},
		{"--config after the decision", "common --enable_bzlmod\nbuild --config=ci", "8.4.2", DoctorCheck{Status: statusWarn,
			Message: "Bzlmod status unknown: .bazelrc:2 uses --config=ci, which the workspace .bazelrc does not define", Suggestion: "Run 'bazel info --announce_rc' to see the options Bazel applies"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quietDoctor(t)
			root := t.TempDir()
			if tc.bazelrc != "" {
				require.NoError(t, os.WriteFile(filepath.Join(root, ".bazelrc"), []byte(tc.bazelrc), 0o644))
			}
			want := tc.want
			want.Name = "bzlmod_enabled"
			assert.Equal(t, want, checkBzlmodEnabled(io.Discard, root, tc.version))
		})
	}
}

// Offline, doctor does not run bazel; the pinned .bazelversion then decides
// the Bzlmod default.
func TestDoctorCmd_OfflineJSON_UsesPinnedVersion(t *testing.T) {
	quietDoctor(t)
	t.Setenv("BZ_OFFLINE", "1")
	tmpDir := setupDoctorTest(t)
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "MODULE.bazel"), []byte(`module(name = "test", version = "1.0.0")`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, ".bazelversion"), []byte("7.4.1\n"), 0o644))
	runner := &MockCommandRunner{Output: "bazel 7.4.1"}
	oldRunner := commandRunner
	commandRunner = runner
	t.Cleanup(func() { commandRunner = oldRunner })
	modulePath, err := module.Find()
	require.NoError(t, err)

	var buf bytes.Buffer
	doctorCmd.SetOut(&buf)
	t.Cleanup(func() { doctorCmd.SetOut(os.Stdout) })
	require.NoError(t, doctorCmd.RunE(doctorCmd, []string{}))

	var result DoctorResult
	require.NoError(t, json.Unmarshal(buf.Bytes(), &result))
	assert.Equal(t, DoctorResult{Checks: []DoctorCheck{
		{Name: "config", Status: statusPass, Message: "Configuration loaded; network mode offline (set by environment BZ_OFFLINE)"},
		{Name: "bazel_installed", Status: statusPass, Message: "Bazel found at /usr/local/bin/bazel (not run; pass --run-bazel to check that it starts)"},
		{Name: "module_bazel", Status: statusPass, Message: "MODULE.bazel found (" + modulePath + ")"},
		{Name: "bazel_version", Status: statusPass, Message: "Bazel 7.4.1 selected by " + filepath.Join(tmpDir, ".bazelversion")},
		{Name: "bazel_runs", Status: statusSkipped, Message: "bazel --version not run; pass --run-bazel"},
		{Name: "bzlmod_enabled", Status: statusPass, Message: "Bzlmod enabled (default in Bazel 7+; the workspace .bazelrc does not set it)"},
		{Name: "registry_connectivity", Status: statusSkipped, Message: "Registry connectivity (skipped - offline mode)"},
	}}, result)
	assert.False(t, runner.Ran, "bazel was run in offline mode")
}

// doctor runs bazel with BAZELISK_SKIP_WRAPPER set, so Bazelisk does not
// execute the workspace's tools/bazel script.
func TestRealCommandRunner_SkipsBazeliskWrapper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake bazel")
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf 'BAZELISK_SKIP_WRAPPER=%s\\n' \"$BAZELISK_SKIP_WRAPPER\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "bazel"), []byte(script), 0o755))
	t.Setenv("PATH", bin)
	t.Setenv("BAZELISK_SKIP_WRAPPER", "")

	runner := &RealCommandRunner{}
	path, err := runner.LookPath("bazel")
	require.NoError(t, err)
	out, err := runner.Run(context.Background(), path, "--version")
	require.NoError(t, err)
	assert.Equal(t, "BAZELISK_SKIP_WRAPPER=1\n", out)
}
