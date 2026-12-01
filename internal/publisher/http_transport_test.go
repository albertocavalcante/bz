package publisher

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestHTTPPublisher_OwnsItsTransport pins the root cause of an intermittent
// "http: CloseIdleConnections called" failure. A publisher left on
// http.DefaultTransport shares its connection pool with the whole process, so
// anything that flushes that pool (httptest.Server.Close in a parallel test,
// or any other caller) can fail its in-flight requests. Each publisher must
// therefore have a private transport, which also keeps the default
// transport's settings.
func TestHTTPPublisher_OwnsItsTransport(t *testing.T) {
	t.Parallel()
	a, err := NewHTTPPublisher("https://registry.invalid", nil)
	if err != nil {
		t.Fatalf("NewHTTPPublisher(a) error = %v", err)
	}
	defer a.Close()
	b, err := NewHTTPPublisher("https://registry.invalid", nil)
	if err != nil {
		t.Fatalf("NewHTTPPublisher(b) error = %v", err)
	}
	defer b.Close()

	for name, p := range map[string]*HTTPPublisher{"a": a, "b": b} {
		if p.transport == http.DefaultTransport {
			t.Fatalf("publisher %s uses the process-wide http.DefaultTransport", name)
		}
	}
	if a.transport == b.transport {
		t.Fatal("two publishers share one transport; closing one would disturb the other")
	}

	def := http.DefaultTransport.(*http.Transport)
	if at := a.transport.(*http.Transport); at.Proxy == nil && def.Proxy != nil {
		t.Error("cloned transport lost the default proxy settings")
	}
}

// A server that never answers fails the request after the publisher's
// timeout instead of hanging the sync.
func TestHTTPPublisher_Timeout(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))
	defer srv.Close()

	pub, err := NewHTTPPublisher(srv.URL, nil)
	if err != nil {
		t.Fatalf("NewHTTPPublisher() error = %v", err)
	}
	defer pub.Close()
	if pub.timeout != httpTimeout {
		t.Fatalf("timeout = %v, want %v", pub.timeout, httpTimeout)
	}
	pub.timeout = 50 * time.Millisecond

	_, err = pub.Exists(context.Background(), "m/a.json")
	if want := "HEAD " + srv.URL + "/m/a.json: no response within 50ms"; err == nil || err.Error() != want {
		t.Errorf("Exists() error = %v, want %s", err, want)
	}
}

// failingRoundTripper stands in for an instrumented default transport and
// counts CloseIdleConnections calls.
type failingRoundTripper struct{ closes *int }

func (failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("the replaced default transport was used")
}

func (f failingRoundTripper) CloseIdleConnections() { *f.closes++ }

// TestHTTPPublisher_ReplacedDefaultTransport checks the shared rule of
// httpclient.Transport: a replaced http.DefaultTransport (instrumentation, a
// test double) cannot be cloned and is used as is, and Close leaves it alone.
//
// It mutates a global, so it deliberately does not call t.Parallel(). That is
// safe: the testing package runs sequential tests to completion before it
// resumes any parallel test (which pauses at its t.Parallel() call), so no
// other test in this package can observe the swap.
func TestHTTPPublisher_ReplacedDefaultTransport(t *testing.T) {
	orig := http.DefaultTransport
	closes := 0
	http.DefaultTransport = failingRoundTripper{closes: &closes}
	t.Cleanup(func() { http.DefaultTransport = orig })

	pub, err := NewHTTPPublisher("https://registry.invalid", nil)
	if err != nil {
		t.Fatalf("NewHTTPPublisher() error = %v", err)
	}
	err = pub.Put(context.Background(), "m/a.json", []byte("x"))
	if want := "PUT https://registry.invalid/m/a.json: the replaced default transport was used"; err == nil || err.Error() != want {
		t.Errorf("Put() error = %v, want %s", err, want)
	}
	if err := pub.Close(); err != nil {
		t.Errorf("Close() error = %v", err)
	}
	if closes != 0 {
		t.Errorf("Close() flushed the replaced default transport %d times", closes)
	}
}
