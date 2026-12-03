//go:build !unix

package project

import "io/fs"

// FileNumber is zero where the platform names no file number; the
// modification time alone then stands for a directory's listing.
func FileNumber(fs.FileInfo) uint64 { return 0 }
