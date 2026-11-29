package server

import (
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
)

// The server pings a connection that has been silent for grpcKeepaliveTime and
// closes it when no answer comes within grpcKeepaliveTimeout. A client that
// vanishes without closing its connection (a laptop that sleeps, a proxy that
// drops it silently) otherwise holds its Subscribe stream, and the stream's
// event subscription, until TCP keepalive or the load balancer notices, which
// can take hours.
const (
	grpcKeepaliveTime    = 30 * time.Second
	grpcKeepaliveTimeout = 10 * time.Second
	// grpcMinClientPing is the shortest ping interval a client may use. The
	// library's default is five minutes, and a client that pings more often
	// is sent GOAWAY, so a client with its own keepalive would lose its
	// connection.
	grpcMinClientPing = 10 * time.Second
)

// GRPCKeepaliveOptions are the keepalive settings of the Bowrain gRPC server.
func GRPCKeepaliveOptions() []grpc.ServerOption {
	return grpcKeepaliveOptions(grpcKeepaliveTime, grpcKeepaliveTimeout, grpcMinClientPing)
}

func grpcKeepaliveOptions(idle, timeout, minClientPing time.Duration) []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: idle, Timeout: timeout}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             minClientPing,
			PermitWithoutStream: true,
		}),
	}
}
