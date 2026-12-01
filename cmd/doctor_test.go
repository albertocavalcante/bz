package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/albertocavalcante/bz/internal/cli"
	"github.com/albertocavalcante/bz/internal/module"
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

	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	return tmpDir
}

func resetDoctorFlags() {
	doctorJSON = false
}

func TestDoctorCmd_BazelInstallationCheck_Success(t *testing.T) {
	tmpDir := setupDoctorTest(t)
	resetDoctorFlags()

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
	assert.Contains(t, output, "Bazel installed")
	assert.Contains(t, output, "7.0.0")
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
	assert.Contains(t, output, ".bazelversion found")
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
	assert.Contains(t, output, ".bazelversion not found in "+tmpDir)
	assert.Contains(t, output, "No issues found (1 warning)")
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

	// Mock bazel command for version 6.x (bzlmod not enabled by default)
	oldRunner := commandRunner
	commandRunner = &MockCommandRunner{
		Output: "bazel 6.4.0",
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

	// Start a server and close it immediately to simulate unreachable
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	serverURL := server.URL
	server.Close()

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
	doctorJSON = true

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

	assert.Len(t, result.Checks, 6)
	assert.Equal(t, 0, result.IssueCount)
}

func TestDoctorCmd_JSONOutput_WithIssues(t *testing.T) {
	_ = setupDoctorTest(t)
	resetDoctorFlags()
	doctorJSON = true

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
	doctorJSON = true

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
	doctorJSON = true
	t.Cleanup(resetDoctorFlags)
}

// A missing bazel, a failing bazel and unreadable output are different
// findings, and a failure shows its cause.
func TestCheckBazelInstalled(t *testing.T) {
	const install = "Install Bazelisk (https://github.com/bazelbuild/bazelisk), which provides the bazel command, or Bazel (https://bazel.build/install)"
	const rerun = "Run 'bazel --version' to see the full error; with Bazelisk, check that .bazelversion names a Bazel release"
	for _, tc := range []struct {
		name    string
		runner  MockCommandRunner
		offline bool
		env     map[string]string
		want    DoctorCheck
		version string
	}{
		{
			name:    "installed",
			runner:  MockCommandRunner{Output: "bazel 7.4.1\n"},
			want:    DoctorCheck{Name: "bazel_installed", Status: statusPass, Message: "Bazel installed (7.4.1)"},
			version: "7.4.1",
		},
		{
			name:   "not in PATH",
			runner: MockCommandRunner{NotFound: true},
			want:   DoctorCheck{Name: "bazel_installed", Status: statusFail, Message: "Bazel not found in PATH", Suggestion: install},
		},
		{
			name:   "Bazelisk cannot resolve .bazelversion",
			runner: MockCommandRunner{Output: "\n2026/12/01 10:00:00 could not resolve the version 'banana' to an actual version number\n", Error: errors.New("exit status 1")},
			want: DoctorCheck{Name: "bazel_installed", Status: statusFail,
				Message: "bazel --version failed: 2026/12/01 10:00:00 could not resolve the version 'banana' to an actual version number", Suggestion: rerun},
		},
		{
			name: "Bazelisk download fails after its progress line",
			runner: MockCommandRunner{Output: "2026/12/01 10:00:00 Downloading https://releases.bazel.build/7.4.2/release/bazel-7.4.2-darwin-arm64...\n" +
				"2026/12/01 10:00:01 could not download Bazel: HTTP GET https://releases.bazel.build/7.4.2/release/bazel-7.4.2-darwin-arm64 failed with error 404\n", Error: errors.New("exit status 1")},
			want: DoctorCheck{Name: "bazel_installed", Status: statusFail,
				Message: "bazel --version failed: 2026/12/01 10:00:01 could not download Bazel: HTTP GET https://releases.bazel.build/7.4.2/release/bazel-7.4.2-darwin-arm64 failed with error 404", Suggestion: rerun},
		},
		{
			name:   "fails without output",
			runner: MockCommandRunner{Error: errors.New("exit status 127")},
			want:   DoctorCheck{Name: "bazel_installed", Status: statusFail, Message: "bazel --version failed: exit status 127", Suggestion: rerun},
		},
		{
			name:   "control characters in the output",
			runner: MockCommandRunner{Output: "\x1b[31mboom", Error: errors.New("exit status 1")},
			want:   DoctorCheck{Name: "bazel_installed", Status: statusFail, Message: `bazel --version failed: \x1b[31mboom`, Suggestion: rerun},
		},
		{
			name:   "unparseable output",
			runner: MockCommandRunner{Output: "hello\nworld"},
			want: DoctorCheck{Name: "bazel_installed", Status: statusFail,
				Message: "Could not parse the Bazel version from: world", Suggestion: "Run 'bazel --version' manually to check"},
		},
		{
			name:   "unknown network mode does not run bazel",
			runner: MockCommandRunner{Output: "bazel 7.4.1"},
			env:    map[string]string{"BZ_OFFLINE": "maybe"},
			want: DoctorCheck{Name: "bazel_installed", Status: statusSkipped,
				Message: "Bazel found at /usr/local/bin/bazel (version not checked: running bazel can download a release through Bazelisk, and the network mode is offline or unknown)"},
		},
		{
			name:    "offline does not run bazel",
			runner:  MockCommandRunner{Output: "bazel 7.4.1"},
			offline: true,
			want: DoctorCheck{Name: "bazel_installed", Status: statusSkipped,
				Message: "Bazel found at /usr/local/bin/bazel (version not checked: running bazel can download a release through Bazelisk, and the network mode is offline or unknown)"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quietDoctor(t)
			if tc.offline {
				t.Setenv("BZ_OFFLINE", "1")
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			runner := tc.runner
			oldRunner := commandRunner
			commandRunner = &runner
			t.Cleanup(func() { commandRunner = oldRunner })

			check, version := checkBazelInstalled(context.Background(), io.Discard)
			assert.Equal(t, tc.want, check)
			assert.Equal(t, tc.version, version)
			if tc.want.Status == statusSkipped {
				assert.False(t, runner.Ran, "bazel was run")
			}
		})
	}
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
	assert.Equal(t, DoctorCheck{Name: "bazelversion_file", Status: statusPass, Message: ".bazelversion found (7.4.1)"}, versionCheck)
	assert.Equal(t, DoctorCheck{Name: "bzlmod_enabled", Status: statusFail, Message: "Bzlmod disabled by .bazelrc:2",
		Suggestion: "Remove the option that disables Bzlmod from that line"}, checkBzlmodEnabled(io.Discard, gotRoot, pinned))
}

func TestCheckBazelVersion(t *testing.T) {
	const unpinned = "Bazelisk uses the latest Bazel release without it; add .bazelversion to pin one"
	for _, tc := range []struct {
		name    string
		content *string
		want    DoctorCheck
		pinned  string
	}{
		{"missing", nil, DoctorCheck{Name: "bazelversion_file", Status: statusWarn, Message: ".bazelversion not found in %s", Suggestion: unpinned}, ""},
		{"empty", ptr("\n"), DoctorCheck{Name: "bazelversion_file", Status: statusWarn, Message: ".bazelversion is empty",
			Suggestion: "Bazelisk uses the latest Bazel release; write a version such as 7.4.1 to pin one"}, ""},
		{"first line", ptr("8.0.0\n# comment\n"), DoctorCheck{Name: "bazelversion_file", Status: statusPass, Message: ".bazelversion found (8.0.0)"}, "8.0.0"},
		{"escaped", ptr("7.4.1\x1b[2J"), DoctorCheck{Name: "bazelversion_file", Status: statusPass, Message: `.bazelversion found (7.4.1\x1b[2J)`}, "7.4.1\x1b[2J"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quietDoctor(t)
			root := t.TempDir()
			if tc.content != nil {
				require.NoError(t, os.WriteFile(filepath.Join(root, ".bazelversion"), []byte(*tc.content), 0o644))
			}
			want := tc.want
			if strings.Contains(want.Message, "%s") {
				want.Message = fmt.Sprintf(want.Message, root)
			}
			check, pinned := checkBazelVersion(io.Discard, root)
			assert.Equal(t, want, check)
			assert.Equal(t, tc.pinned, pinned)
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
		{"undefined config", "common --enable_bzlmod\nbuild --config=ci", "8.4.2", DoctorCheck{Status: statusWarn,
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
		{Name: "bazel_installed", Status: statusSkipped, Message: "Bazel found at /usr/local/bin/bazel (version not checked: running bazel can download a release through Bazelisk, and the network mode is offline or unknown)"},
		{Name: "config", Status: statusPass, Message: "Configuration loaded"},
		{Name: "module_bazel", Status: statusPass, Message: "MODULE.bazel found (" + modulePath + ")"},
		{Name: "bazelversion_file", Status: statusPass, Message: ".bazelversion found (7.4.1)"},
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
