//go:build race

package server

// raceBuild reports whether the race detector is compiled in. Its
// instrumentation allocates on top of what the code under test does, so
// allocation bounds measured from runtime.MemStats need their own value here.
const raceBuild = true
