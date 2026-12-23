package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// registryMarkerEnv isolates the environment and points BZ_REGISTRY at url.
func registryMarkerEnv(t *testing.T, url string) {
	t.Helper()
	syncEnv(t)
	t.Setenv("BZ_REGISTRY", url)
}

// doctorRegistryCheck runs doctor with --format=json and returns its
// registry_connectivity check. Other checks may fail on this machine, so the
// check is read, not the exit code.
func doctorRegistryCheck(t *testing.T) DoctorCheck {
	t.Helper()
	stdout, stderr, _ := runCLI(t, "doctor", "--format=json")
	var result DoctorResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("doctor JSON: %v\nstdout=%s\nstderr=%s", err, stdout, stderr)
	}
	for _, c := range result.Checks {
		if c.Name == "registry_connectivity" {
			return c
		}
	}
	t.Fatalf("no registry_connectivity check in %s", stdout)
	return DoctorCheck{}
}

// A registry that has modules/ but no bazel_registry.json (what a bz mod sync
// file mirror looks like) is up: the marker file is optional.
func TestRegistryMarker_ModulesOnlyRegistryIsReachable(t *testing.T) {
	srv := httptest.NewServer(http.FileServer(http.Dir(fixtureOrigin(t))))
	defer srv.Close()
	registryMarkerEnv(t, srv.URL)

	stdout, stderr, code := runCLI(t, "registry", "ping", srv.URL)
	if code != 0 || !strings.Contains(stdout, "Status: OK") || !strings.Contains(stdout, "no bazel_registry.json") {
		t.Errorf("ping: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}

	stdout, stderr, code = runCLI(t, "registry", "ping", srv.URL, "--format=json")
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || code != 0 {
		t.Fatalf("ping json: code=%d err=%v stdout=%s stderr=%s", code, err, stdout, stderr)
	}
	if got["status"] != "ok" || got["note"] != "no bazel_registry.json (optional)" {
		t.Errorf("ping json = %v", got)
	}

	c := doctorRegistryCheck(t)
	if c.Status != statusPass || !strings.Contains(c.Message, "reachable") ||
		!strings.Contains(c.Message, "no bazel_registry.json") {
		t.Errorf("doctor check = %+v", c)
	}
}

// A registry that serves bazel_registry.json gets no note.
func TestRegistryMarker_PresentMarkerHasNoNote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bazel_registry.json" {
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	registryMarkerEnv(t, srv.URL)

	stdout, _, code := runCLI(t, "registry", "ping", srv.URL)
	if code != 0 || strings.Contains(stdout, "bazel_registry.json") {
		t.Errorf("ping: code=%d stdout=%s", code, stdout)
	}
	c := doctorRegistryCheck(t)
	if c.Status != statusPass || strings.Contains(c.Message, "bazel_registry.json") {
		t.Errorf("doctor check = %+v", c)
	}
}

// A server without HEAD (405) is retried with GET by ping and by doctor.
func TestRegistryMarker_Head405RetriesGet(t *testing.T) {
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		gets.Add(1)
	}))
	defer srv.Close()
	registryMarkerEnv(t, srv.URL)

	if _, _, code := runCLI(t, "registry", "ping", srv.URL); code != 0 {
		t.Errorf("ping exit code = %d", code)
	}
	if gets.Load() != 1 {
		t.Errorf("ping GETs = %d, want 1", gets.Load())
	}
	c := doctorRegistryCheck(t)
	if c.Status != statusPass {
		t.Errorf("doctor check = %+v", c)
	}
	if gets.Load() != 2 {
		t.Errorf("GETs after doctor = %d, want 2", gets.Load())
	}
}

// 5xx and 401 are still failures: the server answered, but not as a registry.
func TestRegistryMarker_ErrorStatusesStillFail(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusUnauthorized} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))
		registryMarkerEnv(t, srv.URL)

		stdout, _, code := runCLI(t, "registry", "ping", srv.URL)
		if code == 0 || !strings.Contains(stdout, "Status: ERROR") {
			t.Errorf("%d ping: code=%d stdout=%s", status, code, stdout)
		}
		c := doctorRegistryCheck(t)
		if c.Status != statusFail || !strings.Contains(c.Message, fmt.Sprintf("HTTP %d", status)) {
			t.Errorf("%d doctor check = %+v", status, c)
		}
		srv.Close()
	}
}

// A redirect to another host is refused; doctor says why, not "check your
// internet connection".
func TestRegistryMarker_DoctorShowsRefusedRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/x", http.StatusFound)
	}))
	defer srv.Close()
	registryMarkerEnv(t, srv.URL)

	c := doctorRegistryCheck(t)
	if c.Status != statusFail || !strings.Contains(c.Suggestion, "redirect leaves the registry origin") ||
		!strings.Contains(c.Suggestion, "BZ_REGISTRY") || strings.Contains(c.Suggestion, "internet connection") {
		t.Errorf("doctor check = %+v", c)
	}
}
