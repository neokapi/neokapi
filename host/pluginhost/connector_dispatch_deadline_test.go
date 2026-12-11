//go:build !js

package pluginhost

import (
	"context"
	"net"
	"testing"
	"time"

	pb "github.com/neokapi/neokapi/core/plugin/proto/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// slowConnector answers every call after delay, unless the caller gives up.
type slowConnector struct {
	pb.UnimplementedSourceConnectorServiceServer
	delay time.Duration
}

func (s slowConnector) wait(ctx context.Context) error {
	select {
	case <-time.After(s.delay):
		return nil
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	}
}

func (s slowConnector) Status(ctx context.Context, _ *pb.StatusRequest) (*pb.StatusResponse, error) {
	return &pb.StatusResponse{}, s.wait(ctx)
}

func (s slowConnector) Pull(ctx context.Context, _ *pb.PullRequest) (*pb.PullResponse, error) {
	return &pb.PullResponse{}, s.wait(ctx)
}

func (s slowConnector) Push(ctx context.Context, _ *pb.PushRequest) (*pb.PushResponse, error) {
	return &pb.PushResponse{}, s.wait(ctx)
}

func slowConnectorClient(t *testing.T, delay time.Duration) *DaemonClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	pb.RegisterSourceConnectorServiceServer(server, slowConnector{delay: delay})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	conn, err := grpc.NewClient("passthrough:///connector-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = conn.Close()
		server.Stop()
		_ = listener.Close()
		<-done
	})
	return &DaemonClient{Conn: conn}
}

// A pull or push takes as long as the project's content does: a fresh runner
// pulling a large project ran past the deadline that guards the reporting
// calls, and the pull was lost. Only status and ls keep that deadline.
func TestPushAndPullOutlastTheReportingDeadline(t *testing.T) {
	old := connectorRPCTimeout
	connectorRPCTimeout = 50 * time.Millisecond
	t.Cleanup(func() { connectorRPCTimeout = old })

	client := slowConnectorClient(t, 300*time.Millisecond)
	d := NewGenericSourceConnectorDispatcher("test")

	for _, op := range []string{"pull", "push"} {
		require.NoError(t, d.Dispatch(t.Context(), client, SourceConnectorCall{Op: op}), op)
	}

	err := d.Dispatch(t.Context(), client, SourceConnectorCall{Op: "status"})
	require.Equal(t, codes.DeadlineExceeded, status.Code(err), "status keeps its deadline: %v", err)

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err = d.Dispatch(ctx, client, SourceConnectorCall{Op: "pull"})
	require.Error(t, err, "a pull still stops when kapi's own context ends")
}

