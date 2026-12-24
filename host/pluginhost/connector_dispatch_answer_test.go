//go:build !js

package pluginhost

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// An instruction from the daemon stands alone. Any other failure names the
// call it came from.
func TestDaemonError(t *testing.T) {
	require.EqualError(t, daemonError("Push", status.Error(codes.FailedPrecondition, "change server.url in kapi.yaml")),
		"change server.url in kapi.yaml")
	require.EqualError(t, daemonError("Push", status.Error(codes.Unknown, "disk full")),
		"daemon Push: rpc error: code = Unknown desc = disk full")
}
