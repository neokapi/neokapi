//go:build !darwin && !linux

package host

import "os"

// TypedAhead reports false: kapi cannot tell on this platform.
func TypedAhead(*os.File) bool { return false }
