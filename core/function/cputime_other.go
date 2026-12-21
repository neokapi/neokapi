//go:build !(linux || darwin)

package function

import "time"

// cpuClock reports no CPU time where the platform has no per-thread clock.
type cpuClock struct{}

func startCPUClock() *cpuClock { return &cpuClock{} }

func (c *cpuClock) stop() (time.Duration, bool) { return 0, false }
