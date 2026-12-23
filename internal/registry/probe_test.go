package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProbeStatuses(t *testing.T) {
	tests := []struct {
		status       int
		reachable    bool
		markerAbsent bool
	}{
		{http.StatusOK, true, false},
		{http.StatusForbidden, true, false},
		{http.StatusNotFound, true, true},
		{http.StatusUnauthorized, false, false},
		{http.StatusInternalServerError, false, false},
		{http.StatusServiceUnavailable, false, false},
	}
	for _, tt := range tests {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tt.status)
		}))
		got := Probe(context.Background(), srv.URL+"/", "", time.Second)
		srv.Close()
		if got.StatusCode != tt.status || got.Reachable != tt.reachable || got.MarkerMissing != tt.markerAbsent || got.Err != nil {
			t.Errorf("status %d: got %+v", tt.status, got)
		}
	}
}

func TestProbeRefusesCrossHostRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/x", http.StatusFound)
	}))
	defer srv.Close()
	if got := Probe(context.Background(), srv.URL, "", time.Second); got.Err == nil || got.Reachable {
		t.Errorf("redirect to another host was followed: %+v", got)
	}
}

func TestProbeHead405Then(t *testing.T) {
	for _, tt := range []struct {
		get       int
		reachable bool
		missing   bool
	}{{http.StatusMethodNotAllowed, false, false}, {http.StatusNotFound, true, true}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.WriteHeader(tt.get)
		}))
		got := Probe(context.Background(), srv.URL, "", time.Second)
		srv.Close()
		if got.StatusCode != tt.get || got.Reachable != tt.reachable || got.MarkerMissing != tt.missing {
			t.Errorf("GET %d: got %+v", tt.get, got)
		}
	}
}

func TestProbeFollowsSameOriginRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+MarkerFile {
			http.Redirect(w, r, "/moved.json", http.StatusFound)
		}
	}))
	defer srv.Close()
	if got := Probe(context.Background(), srv.URL, "", time.Second); !got.Reachable || got.MarkerMissing || got.Err != nil {
		t.Errorf("got %+v", got)
	}
}

func TestProbeCancelledContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := Probe(ctx, srv.URL, "", time.Second); got.Err == nil || got.Reachable {
		t.Errorf("got %+v", got)
	}
}
