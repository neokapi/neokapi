//go:build !notelemetry && unix

package telemetry

import (
	"errors"
	"syscall"
)

// processExited reports whether no process with pid exists. Signal 0 checks
// for the process without sending anything; a permission error means it
// exists under another user.
func processExited(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}
