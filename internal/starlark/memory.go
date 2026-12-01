package starlark

import (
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

// watchMemory cancels the thread when the heap grows by more than the memory
// budget while a file executes, and returns the function that stops it.
// go.starlark.net has no allocation limit of its own: it only caps a single
// allocation at 1 GiB (starlark/eval.go, maxAlloc) and counts steps.
//
// The heap is process-wide and polled, so the limit is approximate: a single
// operation can allocate up to that 1 GiB cap before the next poll, and other
// goroutines' allocations count. It protects against a runaway loop, not
// against a determined script.
func (i *Interpreter) watchMemory() func() {
	if i.memoryBudget == 0 {
		return func() {}
	}
	baseline := heapObjects()
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(memoryPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if heapObjects() > baseline && heapObjects()-baseline > i.memoryBudget {
					i.thread.Cancel(memoryLimitReason)
					return
				}
			}
		}
	}()
	return func() {
		close(done)
		<-stopped
	}
}
