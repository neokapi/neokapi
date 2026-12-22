package protocol

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	contentv1 "github.com/neokapi/neokapi/core/proto/content/v1"
	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

func blocks(n, size int) []*contentv1.ContentBlock {
	out := make([]*contentv1.ContentBlock, n)
	for i := range out {
		out[i] = &contentv1.ContentBlock{Id: "b" + strconv.Itoa(i), Name: strings.Repeat("x", size)}
	}
	return out
}

func checkRequest(inputs map[string]*functionv1.Blob) *functionv1.InvokeRequest {
	return &functionv1.InvokeRequest{
		AbiVersion: functionv1.AbiVersion_ABI_VERSION_1,
		Inputs:     inputs,
		Kind:       &functionv1.InvokeRequest_Check{Check: &functionv1.CheckRequest{TargetLocale: "nb"}},
	}
}

// do encodes a call, hands it to the session and decodes the reply.
func do(t *testing.T, s *Session, c *functionv1.HostCall) (*functionv1.HostReply, error) {
	t.Helper()
	raw, err := proto.Marshal(c)
	require.NoError(t, err)
	out, err := s.Handle(context.Background(), raw)
	if err != nil {
		return nil, err
	}
	reply := &functionv1.HostReply{}
	require.NoError(t, proto.Unmarshal(out, reply))
	return reply, nil
}

func next(t *testing.T, s *Session) *functionv1.BlockBatch {
	t.Helper()
	r, err := do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_NextBatch{NextBatch: &functionv1.NextBatch{}}})
	require.NoError(t, err)
	return r.GetBlocks()
}

func input(t *testing.T, s *Session) *functionv1.InvokeRequest {
	t.Helper()
	r, err := do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_GetInput{GetInput: &functionv1.GetInput{}}})
	require.NoError(t, err)
	return r.GetInput()
}

func TestBatchesByCountAndBytes(t *testing.T) {
	ctx := context.Background()
	t.Run("count", func(t *testing.T) {
		s, err := New(ctx, Config{Limits: Limits{BatchBlocks: 3}, Request: checkRequest(nil), Blocks: Slice(blocks(7, 1))})
		require.NoError(t, err)
		first := input(t, s).GetCheck().GetFirstBatch()
		assert.Len(t, first.GetBlocks(), 3)
		assert.True(t, first.GetMore())
		assert.Len(t, next(t, s).GetBlocks(), 3)
		last := next(t, s)
		assert.Len(t, last.GetBlocks(), 1)
		assert.False(t, last.GetMore())
		end := next(t, s)
		assert.Empty(t, end.GetBlocks())
		assert.False(t, end.GetMore())
	})
	t.Run("bytes", func(t *testing.T) {
		// Each block encodes to just over 1 KiB, so two fit a 2.5 KiB batch.
		s, err := New(ctx, Config{Limits: Limits{BatchBytes: 2560}, Request: checkRequest(nil), Blocks: Slice(blocks(5, 1024))})
		require.NoError(t, err)
		assert.Len(t, input(t, s).GetCheck().GetFirstBatch().GetBlocks(), 2)
		assert.Len(t, next(t, s).GetBlocks(), 2)
		assert.Len(t, next(t, s).GetBlocks(), 1)
	})
	t.Run("a block over the byte cap travels alone", func(t *testing.T) {
		s, err := New(ctx, Config{Limits: Limits{BatchBytes: 100}, Request: checkRequest(nil), Blocks: Slice(blocks(2, 1000))})
		require.NoError(t, err)
		assert.Len(t, input(t, s).GetCheck().GetFirstBatch().GetBlocks(), 1)
		assert.Len(t, next(t, s).GetBlocks(), 1)
	})
}

func TestFindingsMustNameDeliveredBlocks(t *testing.T) {
	ctx := context.Background()
	var got []*functionv1.Finding
	s, err := New(ctx, Config{
		Limits:     Limits{BatchBlocks: 1},
		Request:    checkRequest(nil),
		Blocks:     Slice(blocks(2, 1)),
		OnFindings: func(f []*functionv1.Finding) error { got = append(got, f...); return nil },
	})
	require.NoError(t, err)
	emit := func(f *functionv1.Finding) error {
		_, err := do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_EmitFindings{EmitFindings: &functionv1.EmitFindings{Findings: []*functionv1.Finding{f}}}})
		return err
	}
	require.NoError(t, emit(&functionv1.Finding{BlockId: "b0"}))
	require.ErrorIs(t, emit(&functionv1.Finding{BlockId: "b1"}), ErrABI, "b1 has not been delivered")
	next(t, s)
	require.NoError(t, emit(&functionv1.Finding{BlockId: "b1", Locale: "nb"}))
	require.ErrorIs(t, emit(&functionv1.Finding{BlockId: "b1", Locale: "de"}), ErrABI, "de is not under check")
	assert.Len(t, got, 2)
}

func TestBlobAccess(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryBlobs()
	mine := store.Put("text/plain", []byte("hello world"))
	other := store.Put("text/plain", []byte("someone else's"))
	s, err := New(ctx, Config{Request: checkRequest(map[string]*functionv1.Blob{"in": mine}), Blobs: store})
	require.NoError(t, err)

	read := func(handle string, off int64, n int32) (*functionv1.HostReply, error) {
		return do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_BlobRead{BlobRead: &functionv1.BlobRead{Handle: handle, Offset: off, Length: n}}})
	}
	r, err := read(mine.GetHandle(), 6, 100)
	require.NoError(t, err)
	assert.Equal(t, "world", string(r.GetData().GetData()))
	assert.True(t, r.GetData().GetEof())

	r, err = read(other.GetHandle(), 0, 100)
	require.NoError(t, err)
	assert.Contains(t, r.GetError(), "no readable blob", "a handle the request did not name is refused")
	assert.Empty(t, r.GetData().GetData())

	r, err = do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_BlobWrite{BlobWrite: &functionv1.BlobWrite{Handle: mine.GetHandle(), Data: []byte("x")}}})
	require.NoError(t, err)
	assert.Contains(t, r.GetError(), "no writable blob", "an input cannot be written")

	r, err = do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_BlobCreate{BlobCreate: &functionv1.BlobCreate{MediaType: "image/png"}}})
	require.NoError(t, err)
	h := r.GetBlob().GetHandle()

	r, err = do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_EmitBlob{EmitBlob: &functionv1.EmitBlob{Name: "out", Handle: h}}})
	require.NoError(t, err)
	assert.Contains(t, r.GetError(), "still open")

	_, err = do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_BlobWrite{BlobWrite: &functionv1.BlobWrite{Handle: h, Data: []byte("png")}}})
	require.NoError(t, err)
	r, err = do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_BlobClose{BlobClose: &functionv1.BlobClose{Handle: h}}})
	require.NoError(t, err)
	assert.EqualValues(t, 3, r.GetBlob().GetSize())

	r, err = do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_BlobWrite{BlobWrite: &functionv1.BlobWrite{Handle: h, Data: []byte("more")}}})
	require.NoError(t, err)
	assert.Contains(t, r.GetError(), "no writable blob", "a closed blob cannot be written")

	r, err = do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_EmitBlob{EmitBlob: &functionv1.EmitBlob{Name: "out", Handle: h}}})
	require.NoError(t, err)
	assert.Empty(t, r.GetError())
	assert.Equal(t, "image/png", s.Emitted["out"].GetMediaType())
}

func TestCallLimits(t *testing.T) {
	ctx := context.Background()
	s, err := New(ctx, Config{Limits: Limits{MaxHostCalls: 2, MaxCallBytes: 64}, Request: checkRequest(nil)})
	require.NoError(t, err)
	_, err = do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_Log{Log: &functionv1.Log{Message: strings.Repeat("x", 100)}}})
	require.ErrorIs(t, err, ErrCallTooLarge)
	input(t, s)
	_, err = do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_GetInput{GetInput: &functionv1.GetInput{}}})
	require.ErrorIs(t, err, ErrHostCallLimit)
}

// boundedLog keeps up to max bytes, as the runtime's capped log does.
type boundedLog struct {
	buf  strings.Builder
	max  int
	full bool
}

func (l *boundedLog) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); len(p) > room {
		l.buf.Write(p[:max(room, 0)])
		l.full = true
		return len(p), nil
	}
	l.buf.Write(p)
	return len(p), nil
}

func (l *boundedLog) Full() bool { return l.full }

func TestLogLineIsRefusedOnceTheLogIsFull(t *testing.T) {
	log := &boundedLog{max: 20}
	s, err := New(context.Background(), Config{Request: checkRequest(nil), Log: log})
	require.NoError(t, err)
	line := func(msg string) *functionv1.HostReply {
		r, err := do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_Log{Log: &functionv1.Log{Level: functionv1.Log_LEVEL_INFO, Message: msg}}})
		require.NoError(t, err)
		return r
	}
	assert.Empty(t, line("first").GetError(), "a line the log keeps")
	assert.Equal(t, ErrLogFull, line("second line").GetError(), "the line the log had no whole room for")
	assert.Equal(t, ErrLogFull, line("third").GetError())
	assert.Equal(t, "INFO first\nINFO seco", log.buf.String())
}

func TestFindingLimitsCountTheWholeInvocation(t *testing.T) {
	ctx := context.Background()
	emit := func(s *Session, n int, msg string) error {
		fs := make([]*functionv1.Finding, n)
		for i := range fs {
			fs[i] = &functionv1.Finding{BlockId: "b0", Message: msg}
		}
		_, err := do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_EmitFindings{EmitFindings: &functionv1.EmitFindings{Findings: fs}}})
		return err
	}
	t.Run("count", func(t *testing.T) {
		kept := 0
		s, err := New(ctx, Config{
			Limits:     Limits{MaxFindings: 5},
			Request:    checkRequest(nil),
			Blocks:     Slice(blocks(1, 1)),
			OnFindings: func(f []*functionv1.Finding) error { kept += len(f); return nil },
		})
		require.NoError(t, err)
		require.NoError(t, emit(s, 3, "x"))
		require.ErrorIs(t, emit(s, 3, "x"), ErrFindingLimit, "six findings over two calls")
		assert.Equal(t, 3, kept, "the batch that crossed the cap reached no sink")
	})
	t.Run("bytes", func(t *testing.T) {
		s, err := New(ctx, Config{Limits: Limits{MaxFindingBytes: 1000}, Request: checkRequest(nil), Blocks: Slice(blocks(1, 1))})
		require.NoError(t, err)
		require.NoError(t, emit(s, 1, strings.Repeat("x", 600)))
		require.ErrorIs(t, emit(s, 1, strings.Repeat("x", 600)), ErrFindingLimit)
	})
}

func TestBlobCountLimit(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryBlobs()
	in := store.Put("text/plain", []byte("x"))
	s, err := New(ctx, Config{Limits: Limits{MaxBlobs: 2}, Request: checkRequest(map[string]*functionv1.Blob{"in": in}), Blobs: store})
	require.NoError(t, err)
	create := func() error {
		_, err := do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_BlobCreate{BlobCreate: &functionv1.BlobCreate{}}})
		return err
	}
	require.NoError(t, create())
	require.NoError(t, create())
	require.ErrorIs(t, create(), ErrBlobLimit)

	emit := func(name string) error {
		_, err := do(t, s, &functionv1.HostCall{Call: &functionv1.HostCall_EmitBlob{EmitBlob: &functionv1.EmitBlob{Name: name, Handle: in.GetHandle()}}})
		return err
	}
	require.NoError(t, emit("a"))
	require.NoError(t, emit("b"))
	require.NoError(t, emit("a"), "a name already emitted is replaced, not added")
	require.ErrorIs(t, emit("c"), ErrBlobLimit)
}
