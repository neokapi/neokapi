//go:build linux || darwin

package function

import (
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// cpuClock measures the CPU time the calling thread gets. start locks the
// goroutine to its OS thread, so the thread's CPU clock counts only this
// invocation's work (and any garbage collection assist it runs); stop
// unlocks it.
type cpuClock struct {
	start time.Duration
	ok    bool
}

func startCPUClock() *cpuClock {
	runtime.LockOSThread()
	t, ok := threadCPUTime()
	return &cpuClock{start: t, ok: ok}
}

// stop returns the CPU time since start, and false when the platform could
// not say.
func (c *cpuClock) stop() (time.Duration, bool) {
	defer runtime.UnlockOSThread()
	t, ok := threadCPUTime()
	if !ok || !c.ok {
		return 0, false
	}
	return t - c.start, true
}

func threadCPUTime() (time.Duration, bool) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_THREAD_CPUTIME_ID, &ts); err != nil {
		return 0, false
	}
	return time.Duration(ts.Nano()), true
}
