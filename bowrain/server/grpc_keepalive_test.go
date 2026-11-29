package server

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/neokapi/neokapi/bowrain/proto/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// blackholeProxy forwards TCP traffic between a client and a server until it
// is frozen. Frozen, it keeps both connections open and discards what either
// side sends, as a network path that dies without closing does.
type blackholeProxy struct {
	ln     net.Listener
	target string
	frozen atomic.Bool
	wg     sync.WaitGroup
}

func newBlackholeProxy(t *testing.T, target string) *blackholeProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &blackholeProxy{ln: ln, target: target}
	p.wg.Add(1)
	go p.serve()
	t.Cleanup(func() {
		_ = ln.Close()
		p.wg.Wait()
	})
	return p
}

func (p *blackholeProxy) serve() {
	defer p.wg.Done()
	for {
		client, err := p.ln.Accept()
		if err != nil {
			return
		}
		backend, err := net.Dial("tcp", p.target)
		if err != nil {
			_ = client.Close()
			continue
		}
		p.wg.Add(2)
		go p.pipe(backend, client)
		go p.pipe(client, backend)
	}
}

// pipe copies src to dst while the proxy is open and discards it once frozen.
// It returns when either side closes, and closes both.
func (p *blackholeProxy) pipe(dst, src net.Conn) {
	defer p.wg.Done()
	defer func() { _ = dst.Close(); _ = src.Close() }()
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 && !p.frozen.Load() {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// A client whose connection dies without closing loses its Subscribe stream
// once the server's keepalive ping goes unanswered, and the stream's event
// subscriptions are released with it.
func TestGRPCKeepalive_EndsTheStreamOfAClientThatVanished(t *testing.T) {
	bus := newCountingEventBus()
	srv := grpc.NewServer(grpcKeepaliveOptions(100*time.Millisecond, 100*time.Millisecond, 10*time.Millisecond)...)
	pb.RegisterNeokapiServiceServer(srv, &GRPCServer{srv: &Server{EventBus: bus}})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Stop)

	proxy := newBlackholeProxy(t, ln.Addr().String())
	conn, err := grpc.NewClient("passthrough:///"+proxy.ln.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := pb.NewNeokapiServiceClient(conn).Subscribe(ctx, &pb.SubscribeRequest{EventTypes: []string{"block.updated"}})
	require.NoError(t, err)
	_ = stream

	subscribed := func() bool {
		bus.mu.Lock()
		defer bus.mu.Unlock()
		return bus.subCalls == 1
	}
	require.Eventually(t, subscribed, 5*time.Second, 10*time.Millisecond, "the stream never subscribed")

	proxy.frozen.Store(true)

	released := func() bool {
		bus.mu.Lock()
		defer bus.mu.Unlock()
		return len(bus.unsubbed) == 1 && len(bus.active) == 0
	}
	require.Eventually(t, released, 5*time.Second, 20*time.Millisecond,
		"the server kept the stream of a client that stopped answering")
}
