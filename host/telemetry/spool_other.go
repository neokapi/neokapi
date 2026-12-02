//go:build !notelemetry && !unix

package telemetry

// processExited cannot ask about another process on this platform, so a
// claim waits for claimStale.
func processExited(int) bool { return false }
