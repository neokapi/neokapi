package client

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// NoResponseLine is the line a person reads while requests are repeated.
const NoResponseLine = "No response from the server. Trying again."

// Repeats is how a command repeats its requests while the server is away for
// a moment, such as during a deployment. A zero field has its default.
type Repeats struct {
	// Tell receives NoResponseLine when the server goes away.
	Tell func(line string)
	// First is the pause before the first repeat. Each later pause is twice
	// as long, up to Longest.
	First, Longest time.Duration
	// Limit is how long the requests are repeated after the first failure.
	Limit time.Duration
}

const (
	defaultFirstPause   = time.Second
	defaultLongestPause = 20 * time.Second
	defaultRepeatLimit  = 2 * time.Minute
)

// WithRepeats returns a context whose requests are repeated when the server
// is away: a 502, 503 or 504, or a broken connection. A request is repeated
// only when a second one has the same effect as the first: a GET, and a write
// marked with sameEffect. A connection that was never made sent nothing, so
// any request is repeated after it. A 4xx is never repeated.
//
// The limit covers one absence of the server, however many requests fall into
// it. After the limit each request is sent once, until one gets a response.
//
// A context that has repeats keeps its own.
func WithRepeats(ctx context.Context, r Repeats) context.Context {
	if repeatsOf(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, repeatsKey{}, newOutage(r))
}

type repeatsKey struct{}

func repeatsOf(ctx context.Context) *outage {
	o, _ := ctx.Value(repeatsKey{}).(*outage)
	return o
}

type sameEffectKey struct{}

// sameEffect marks a writing request that the server applies once however
// often it arrives, so it may be repeated. Check the server's handler before
// you mark a request.
func sameEffect(req *http.Request) *http.Request {
	return req.WithContext(context.WithValue(req.Context(), sameEffectKey{}, true))
}

func hasSameEffect(req *http.Request) bool {
	if req.Method == http.MethodGet || req.Method == http.MethodHead {
		return true
	}
	marked, _ := req.Context().Value(sameEffectKey{}).(bool)
	return marked
}

// outage is what the requests of one command share about the server being
// away.
type outage struct {
	Repeats

	mu    sync.Mutex
	since time.Time // when the server went away, zero while it responds
	told  time.Time // when Tell was last called
}

func newOutage(r Repeats) *outage {
	r.First = cmp.Or(r.First, defaultFirstPause)
	r.Longest = cmp.Or(r.Longest, defaultLongestPause)
	r.Limit = cmp.Or(r.Limit, defaultRepeatLimit)
	return &outage{Repeats: r}
}

// over records a response of the server.
func (o *outage) over() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.since = time.Time{}
}

// allows reports whether a request that failed first at began may be sent
// again after pause.
func (o *outage) allows(began time.Time, pause time.Duration) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	if o.since.IsZero() {
		o.since = now
	}
	next := now.Add(pause)
	if next.After(o.since.Add(o.Limit)) || next.After(began.Add(o.Limit)) {
		return false
	}
	if o.Tell != nil && (o.told.IsZero() || now.Sub(o.told) > o.Limit) {
		o.told = now
		o.Tell(NoResponseLine)
	}
	return true
}

// tries is the repeats of one request, or of one stream.
type tries struct {
	*outage
	began time.Time
	pause time.Duration
}

func (o *outage) tries() *tries { return &tries{outage: o, pause: o.First} }

// wait pauses before the next try, for atLeast or longer. It returns false
// without a pause when the limit has passed, and the error of ctx when that
// ends during the pause.
func (t *tries) wait(ctx context.Context, atLeast time.Duration) (bool, error) {
	if t.began.IsZero() {
		t.began = time.Now()
	}
	pause := max(t.pause, atLeast)
	if !t.allows(t.began, pause) {
		return false, nil
	}
	t.pause = min(2*t.pause, t.Longest)
	return true, sleep(ctx, pause)
}

// rest pauses before a stream that the server closed is opened again.
func (t *tries) rest(ctx context.Context) error {
	t.began = time.Time{}
	pause := t.pause
	t.pause = min(2*t.pause, t.Longest)
	return sleep(ctx, pause)
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// send sends req on hc. With WithRepeats in the request's context it sends the
// request again while the server is away, and returns the last response or
// error when the limit has passed.
func send(hc *http.Client, req *http.Request) (*http.Response, error) {
	o := repeatsOf(req.Context())
	if o == nil {
		return hc.Do(req)
	}
	same := hasSameEffect(req)
	tries := o.tries()
	for {
		resp, err := hc.Do(req)
		if same && err == nil {
			resp, err = received(resp)
		}
		away, atLeast := serverAway(resp, err)
		if !away {
			if err == nil {
				o.over()
			}
			return resp, err
		}
		if !same && !neverConnected(err) {
			return resp, err
		}
		next, ok := again(req)
		if !ok || endsBefore(req.Context(), max(tries.pause, atLeast)) {
			return resp, err
		}
		if ok, ctxErr := tries.wait(req.Context(), atLeast); !ok {
			return resp, err
		} else if ctxErr != nil {
			closeBody(resp)
			return nil, ctxErr
		}
		closeBody(resp)
		req = next
	}
}

// endsBefore reports whether the deadline of ctx comes before pause is over.
// The caller then gets the response it has, rather than no response.
func endsBefore(ctx context.Context, pause time.Duration) bool {
	end, ok := ctx.Deadline()
	return ok && time.Now().Add(pause).After(end)
}

func closeBody(resp *http.Response) {
	if resp != nil {
		resp.Body.Close()
	}
}

// again returns req with its body from the start.
func again(req *http.Request) (*http.Request, bool) {
	next := req.Clone(req.Context())
	if req.Body == nil || req.Body == http.NoBody {
		return next, true
	}
	if req.GetBody == nil {
		return nil, false
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, false
	}
	next.Body = body
	return next, true
}

// maxReceived is how much of a response is read before it is passed on.
const maxReceived = 32 << 20

// received reads the body of resp, so a connection that breaks in the middle
// of a response is an error of the request and is repeated like one that
// breaks before it. What lies beyond maxReceived is read from the connection.
func received(resp *http.Response) (*http.Response, error) {
	read, err := io.ReadAll(io.LimitReader(resp.Body, maxReceived+1))
	if err != nil {
		resp.Body.Close()
		return nil, &url.Error{Op: resp.Request.Method, URL: resp.Request.URL.Redacted(), Err: fmt.Errorf("read the response: %w", err)}
	}
	putBack(resp, read)
	return resp, nil
}

// putBack puts the bytes read from the body of resp in front of the rest.
func putBack(resp *http.Response, read []byte) {
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(read), resp.Body), resp.Body}
}

// serverAway reports whether a request found no server for the moment, and
// how long the response says to wait.
//
// A 502, 503 or 504 of a gateway says so. The server sends a 503 of its own
// for a part it runs without, such as a missing blob store, and that does not
// pass. Its own 503 for a state that passes has a Retry-After header.
func serverAway(resp *http.Response, err error) (away bool, atLeast time.Duration) {
	if err != nil {
		return broken(err), 0
	}
	if !gatewayStatus(resp.StatusCode) {
		return false, 0
	}
	if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds >= 0 {
		return true, time.Duration(seconds) * time.Second
	}
	return !ownRefusal(resp), 0
}

// gatewayStatus reports a status that a gateway sends when it gets no
// response from the server behind it.
func gatewayStatus(code int) bool {
	switch code {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// ownRefusal reports whether resp has the server's error envelope
// (NewStatusError) and leaves its body unread.
func ownRefusal(resp *http.Response) bool {
	read, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	putBack(resp, read)
	var env struct {
		Error string `json:"error"`
	}
	return json.Unmarshal(read, &env) == nil && env.Error != ""
}

// neverConnected reports a request for which no connection was made, so the
// server has none of it. An address that does not resolve is not one: that is
// a wrong address, or a machine that is offline.
func neverConnected(err error) bool {
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return false
	}
	op, ok := errors.AsType[*net.OpError](err)
	return ok && op.Op == "dial"
}

// broken reports whether err is a connection that broke or was not made. A
// request that ran into its time limit is not one: the server may still work
// on it, and a second one would add to that.
func broken(err error) bool {
	if neverConnected(err) {
		return true
	}
	if op, ok := errors.AsType[*net.OpError](err); ok {
		return (op.Op == "read" || op.Op == "write") && !op.Timeout()
	}
	if _, ok := errors.AsType[streamReset](err); ok {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return slices.ContainsFunc(closedByServer, func(text string) bool { return strings.Contains(err.Error(), text) })
}

// closedByServer is the text of the errors that net/http has no exported type
// or value for: the server closed the connection while the request was sent,
// as a server that stops does.
var closedByServer = []string{
	"http: server closed idle connection",
	"http2: server sent GOAWAY",
	"http2: client connection lost",
}

// streamReset is the reset of one HTTP/2 stream, which is how a gateway breaks
// off a response there. The error of net/http has an As method that fills any
// struct of this shape.
type streamReset struct {
	StreamID uint32
	Code     uint32
	Cause    error
}

func (e streamReset) Error() string { return "the HTTP/2 stream was reset" }
