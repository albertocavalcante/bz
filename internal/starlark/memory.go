package starlark

import (
	"runtime"
	"runtime/metrics"
	"time"
)

// memoryLimitReason is the reason passed to Thread.Cancel; go.starlark.net
// reports it as "Starlark computation <cancel spelling> <reason>" (see errors.go).
const memoryLimitReason = "exceeded the memory budget"

const memoryPollInterval = 10 * time.Millisecond

// heapObjects is the number of bytes occupied by heap objects, live or not yet
// swept (the Go runtime's "/memory/classes/heap/objects:bytes").
func heapObjects() uint64 {
	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(samples)
	for _, sample := range samples {
		if sample.Value.Kind() == metrics.KindUint64 {
			return sample.Value.Uint64()
		}
	}
	return 0
}

// heapExceeded reports whether heap h is more than budget bytes above baseline.
// The heap can shrink below the baseline (a collection sweeps what was there
// before), so the difference is never taken unless h is larger.
func heapExceeded(h, baseline, budget uint64) bool {
	return h > baseline && h-baseline > budget
}

// watchMemory cancels the thread when the heap grows by more than the memory
// budget while a file executes. The returned function stops the watchdog and
// reports whether it had already canceled the thread.
//
// go.starlark.net has no allocation limit of its own. Its maxAlloc (1 GiB,
// starlark/eval.go) caps only `*` repetition: `+` on strings, lists and tuples
// and the list() and tuple() builtins allocate whatever size they are asked
// for in one step. The watchdog therefore stops gradual growth only. A single
// operation can allocate without bound before the next poll, and the heap is
// process-wide, so other goroutines' allocations count against the budget.
func (i *Interpreter) watchMemory() func() bool {
	if i.memoryBudget == 0 {
		return func() bool { return false }
	}
	read := i.heapReader
	if read == nil {
		read = heapObjects
	}
	// Collect first so the baseline is live data: a collection during the run
	// would otherwise subtract garbage that was in the baseline and hide growth.
	runtime.GC()
	baseline := read()
	done := make(chan struct{})
	stopped := make(chan struct{})
	fired := false
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(memoryPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if heapExceeded(read(), baseline, i.memoryBudget) {
					i.thread.Cancel(memoryLimitReason)
					fired = true
					return
				}
			}
		}
	}()
	return func() bool {
		close(done)
		<-stopped
		return fired
	}
}

// endMemoryWatch stops the watchdog. A cancel that fired just as the script
// finished successfully must not leave the thread canceled for the next file.
func (i *Interpreter) endMemoryWatch(stop func() bool, execErr error) {
	if stop() && execErr == nil {
		i.thread.Uncancel()
	}
}
