//go:build unix

package project

import (
	"io/fs"
	"syscall"
)

// FileNumber is the inode of the file st describes, so a directory replaced
// by another with the same modification time is listed again.
func FileNumber(st fs.FileInfo) uint64 {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return uint64(s.Ino) //nolint:unconvert // Ino is narrower on some platforms
	}
	return 0
}
