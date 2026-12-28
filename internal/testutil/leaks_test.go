package testutil

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestCheckGoroutineLeaks_Clean(t *testing.T) {
	done := make(chan struct{})
	go func() {
		close(done)
	}()
	<-done

	AssertNoGoroutineLeaks(t)
}

func TestCheckGoroutineLeaks_DetectsLeak(t *testing.T) {
	if os.Getenv("BZ_TEST_INDUCE_LEAK") == "1" {
		started := make(chan struct{})
		func() {
			ch := make(chan struct{})
			go func() {
				close(started)
				<-ch
			}()
		}()
		<-started
		// Yield briefly so the spawned goroutine parks on <-ch before GC runs.
		time.Sleep(5 * time.Millisecond)

		err := CheckGoroutineLeaks()
		if err == nil {
			t.Fatal("expected CheckGoroutineLeaks to report the leaked goroutine")
		}
		if !strings.Contains(err.Error(), "leaked goroutine") {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}

	// Run leak induction in a subprocess so the intentionally leaked goroutine
	// cannot pollute the parent test binary.
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestCheckGoroutineLeaks_DetectsLeak$", "-test.v")
	cmd.Env = append(os.Environ(), "BZ_TEST_INDUCE_LEAK=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess leak test failed: %v\n%s", err, out)
	}
}
