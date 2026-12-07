package server

import "runtime/debug"

// raceBuild reports whether the test binary was built with the race
// detector. Its instrumentation allocates on top of what the code under test
// does, so allocation bounds measured from runtime.MemStats need their own
// value there. The build records the flag, so no build tag is needed.
var raceBuild = func() bool {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return false
	}
	for _, s := range info.Settings {
		if s.Key == "-race" {
			return s.Value == "true"
		}
	}
	return false
}()
