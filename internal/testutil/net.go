package testutil

import (
	"net"
	"testing"
)

// RefusingURL returns the http:// URL of a listener that accepts connections
// and closes them at once, so every request to it fails. Unlike the address
// of a closed test server, its port stays held until the test ends, so no
// other listener can take it over and answer.
func RefusingURL(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		// Close on any Accept error too, so connections are refused rather
		// than left waiting on a port nothing accepts from.
		defer func() { _ = l.Close() }()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return "http://" + l.Addr().String()
}
