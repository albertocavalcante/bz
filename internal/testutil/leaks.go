package testutil

import (
	"bytes"
	"fmt"
	"runtime/pprof"
	"strings"
	"testing"
)

// GoroutineLeaks runs Go's runtime goroutine-leak detector (the built-in
// "goroutineleak" pprof profile added in Go 1.27) and returns the number of
// leaked goroutines along with their formatted stack traces.
func GoroutineLeaks() (int, string) {
	prof := pprof.Lookup("goroutineleak")
	if prof == nil {
		return 0, ""
	}
	// WriteTo with debug=1 triggers the leak-detecting GC pass and writes only
	// leaked goroutine stacks.
	var buf bytes.Buffer
	_ = prof.WriteTo(&buf, 1)
	count := prof.Count()
	if count == 0 {
		return 0, ""
	}
	return count, strings.TrimSpace(buf.String())
}

// CheckGoroutineLeaks returns a non-nil error describing any leaked goroutines
// detected by the runtime's "goroutineleak" profile. It is safe to call from
// TestMain after m.Run() completes.
func CheckGoroutineLeaks() error {
	count, report := GoroutineLeaks()
	if count == 0 {
		return nil
	}
	return fmt.Errorf("detected %d leaked goroutine(s):\n%s", count, report)
}

// AssertNoGoroutineLeaks fails the test if Go's runtime goroutine-leak profile
// reports any unreachable blocked goroutines.
func AssertNoGoroutineLeaks(t testing.TB) {
	t.Helper()
	if err := CheckGoroutineLeaks(); err != nil {
		t.Error(err)
	}
}
