//go:build darwin || linux

package host

import (
	"os"

	"golang.org/x/sys/unix"
)

// TypedAhead reports whether the terminal f has a line that nobody has read
// yet. A person can type while a command runs, and that line is meant for their
// shell and not for a question of kapi.
func TypedAhead(f *os.File) bool {
	n, err := unix.IoctlGetInt(int(f.Fd()), ioctlInputWaiting)
	return err == nil && n > 0
}
