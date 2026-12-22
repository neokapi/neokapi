// Package protocol is the host side of the function/v1 conversation, apart
// from any WebAssembly runtime: it answers the host calls of one invocation.
// The wazero host (core/function) and the SDK's native stub
// (core/function/sdk) both drive a Session, so a function tested natively
// meets the same host as one running in a module.
//
// A Session streams. Blocks reach the guest in batches pulled from a
// BlockSource, findings leave as the guest emits them, and large or binary
// data moves by blob handle through a BlobStore in bounded chunks. Neither
// side holds a whole collection.
package protocol

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"google.golang.org/protobuf/proto"

	contentv1 "github.com/neokapi/neokapi/core/proto/content/v1"
	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

// Errors that end an invocation. A host call that breaks a limit or the ABI
// gets no reply; the caller stops the guest and reports the error.
var (
	// ErrHostCallLimit: the guest made more than Limits.MaxHostCalls calls.
	ErrHostCallLimit = errors.New("function: host call limit reached")
	// ErrCallTooLarge: one host call exceeded Limits.MaxCallBytes.
	ErrCallTooLarge = errors.New("function: host call too large")
	// ErrBlobLimit: the guest wrote more than Limits.MaxBlobBytes, or created or
	// emitted more than Limits.MaxBlobs blobs.
	ErrBlobLimit = errors.New("function: blob limit reached")
	// ErrFindingLimit: the guest emitted more than Limits.MaxFindings findings
	// or Limits.MaxFindingBytes of them.
	ErrFindingLimit = errors.New("function: finding limit reached")
	// ErrABI: the guest broke the ABI, by the shape of a call or by what it
	// named in one.
	ErrABI = errors.New("function: ABI violation")
)

// Limits bound what the guest may ask of a session. A zero field takes its
// default.
type Limits struct {
	// MaxCallBytes caps the encoded size of one host call. Default 4 MiB.
	MaxCallBytes int
	// MaxHostCalls caps the host calls of one invocation. Default 10,000.
	MaxHostCalls int
	// BatchBlocks caps the blocks in one batch. Default 256.
	BatchBlocks int
	// BatchBytes caps the encoded size of one batch. A block larger than the
	// cap travels alone. Default 1 MiB.
	BatchBytes int
	// ChunkBytes caps the bytes one blob read returns. Default 1 MiB.
	ChunkBytes int
	// MaxBlobBytes caps the bytes the guest may write to blobs. Default 64 MiB.
	MaxBlobBytes int64
	// MaxBlobs caps the blobs the guest may create, and the names it may emit
	// blobs under. Default 64.
	MaxBlobs int
	// MaxFindings caps the findings one invocation may emit. Default 10,000.
	MaxFindings int
	// MaxFindingBytes caps the encoded size of all the findings one invocation
	// emits. Default 16 MiB.
	MaxFindingBytes int
}

// WithDefaults returns l with each zero field set to its default.
func (l Limits) WithDefaults() Limits {
	if l.MaxCallBytes == 0 {
		l.MaxCallBytes = 4 << 20
	}
	if l.MaxHostCalls == 0 {
		l.MaxHostCalls = 10_000
	}
	if l.BatchBlocks == 0 {
		l.BatchBlocks = 256
	}
	if l.BatchBytes == 0 {
		l.BatchBytes = 1 << 20
	}
	if l.ChunkBytes == 0 {
		l.ChunkBytes = 1 << 20
	}
	if l.MaxBlobBytes == 0 {
		l.MaxBlobBytes = 64 << 20
	}
	if l.MaxBlobs == 0 {
		l.MaxBlobs = 64
	}
	if l.MaxFindings == 0 {
		l.MaxFindings = 10_000
	}
	if l.MaxFindingBytes == 0 {
		l.MaxFindingBytes = 16 << 20
	}
	return l
}

// BlockSource yields the blocks of an invocation one at a time. Next returns
// io.EOF after the last block.
type BlockSource interface {
	Next(ctx context.Context) (*contentv1.ContentBlock, error)
}

// Slice is a BlockSource over blocks already in memory.
func Slice(blocks []*contentv1.ContentBlock) BlockSource { return &sliceSource{blocks: blocks} }

type sliceSource struct {
	blocks []*contentv1.ContentBlock
	next   int
}

func (s *sliceSource) Next(context.Context) (*contentv1.ContentBlock, error) {
	if s.next >= len(s.blocks) {
		return nil, io.EOF
	}
	b := s.blocks[s.next]
	s.next++
	return b, nil
}

// Config describes one invocation.
type Config struct {
	Limits Limits
	// Request is the invocation's request. For a check, the session fills
	// CheckRequest.first_batch from Blocks.
	Request *functionv1.InvokeRequest
	// Blocks feeds a check. Nil is an empty stream.
	Blocks BlockSource
	// Blobs holds the bytes behind every handle. Nil refuses blob calls.
	Blobs BlobStore
	// OnFindings receives each emitted batch of findings, already checked
	// against the blocks delivered. An error ends the invocation.
	OnFindings func([]*functionv1.Finding) error
	// Log receives the guest's log lines. Nil discards them. A writer that is
	// also a FullLog ends the guest's logging once it is full.
	Log io.Writer
}

// FullLog is a log that keeps a bounded amount. Once Full reports true, the
// session answers each log line with ErrLogFull, and the SDK sends no more
// lines, so a guest that keeps logging spends no host call on a line the log
// would drop.
type FullLog interface {
	Full() bool
}

// ErrLogFull is the reply error to a log line the log had no room for.
const ErrLogFull = "log full"

// Session answers the host calls of one invocation. It is not safe for
// concurrent use; one guest drives it.
type Session struct {
	cfg       Config
	limits    Limits
	input     []byte
	pending   *contentv1.ContentBlock // a block read past the end of the last batch
	exhausted bool
	delivered map[string]bool
	readable  map[string]bool // handles the guest may read: inputs and closed blobs
	writable  map[string]bool // handles the guest created and has not closed
	written   int64
	created   int // blobs the guest created
	findings  int // findings emitted
	findingsB int // encoded bytes of the findings emitted

	// Output is the response the guest ended with; nil until SetOutput.
	Output *functionv1.InvokeResponse
	// Emitted holds the blobs the guest emitted, by name.
	Emitted map[string]*functionv1.Blob
	// Calls counts the host calls answered or refused.
	Calls int
	// Batches counts the block batches delivered, the inline one included.
	Batches int
}

// New prepares a session. For a check it reads the first batch from
// cfg.Blocks into the request.
func New(ctx context.Context, cfg Config) (*Session, error) {
	s := &Session{
		cfg:       cfg,
		limits:    cfg.Limits.WithDefaults(),
		delivered: map[string]bool{},
		readable:  map[string]bool{},
		writable:  map[string]bool{},
		Emitted:   map[string]*functionv1.Blob{},
	}
	req := proto.CloneOf(cfg.Request)
	for _, b := range req.GetInputs() {
		s.readable[b.GetHandle()] = true
	}
	if check := req.GetCheck(); check != nil {
		batch, err := s.nextBatch(ctx)
		if err != nil {
			return nil, err
		}
		check.FirstBatch = batch
	}
	in, err := proto.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("function: encode request: %w", err)
	}
	s.input = in
	return s, nil
}

// Handle answers one encoded host call with an encoded reply. An error ends
// the invocation: the guest broke a limit or the ABI, or a source, store or
// sink failed.
func (s *Session) Handle(ctx context.Context, raw []byte) ([]byte, error) {
	s.Calls++
	if s.Calls > s.limits.MaxHostCalls {
		return nil, fmt.Errorf("%w: more than %d calls", ErrHostCallLimit, s.limits.MaxHostCalls)
	}
	if len(raw) > s.limits.MaxCallBytes {
		return nil, fmt.Errorf("%w: %d bytes, limit %d", ErrCallTooLarge, len(raw), s.limits.MaxCallBytes)
	}
	call := &functionv1.HostCall{}
	if err := proto.Unmarshal(raw, call); err != nil {
		return nil, fmt.Errorf("%w: decode host call: %w", ErrABI, err)
	}
	reply, err := s.answer(ctx, call)
	if err != nil {
		return nil, err
	}
	out, err := proto.Marshal(reply)
	if err != nil {
		return nil, fmt.Errorf("function: encode reply: %w", err)
	}
	return out, nil
}

func refuse(format string, args ...any) *functionv1.HostReply {
	return &functionv1.HostReply{Error: fmt.Sprintf(format, args...)}
}

func (s *Session) answer(ctx context.Context, call *functionv1.HostCall) (*functionv1.HostReply, error) {
	switch k := call.GetCall().(type) {
	case *functionv1.HostCall_GetInput:
		req := &functionv1.InvokeRequest{}
		if err := proto.Unmarshal(s.input, req); err != nil {
			return nil, fmt.Errorf("function: decode request: %w", err)
		}
		return &functionv1.HostReply{Reply: &functionv1.HostReply_Input{Input: req}}, nil
	case *functionv1.HostCall_SetOutput:
		s.Output = k.SetOutput.GetResponse()
		if s.Output == nil {
			s.Output = &functionv1.InvokeResponse{}
		}
		return &functionv1.HostReply{}, nil
	case *functionv1.HostCall_Log:
		if s.cfg.Log != nil {
			level := strings.TrimPrefix(k.Log.GetLevel().String(), "LEVEL_")
			_, _ = fmt.Fprintf(s.cfg.Log, "%s %s\n", level, k.Log.GetMessage())
			if f, ok := s.cfg.Log.(FullLog); ok && f.Full() {
				return refuse(ErrLogFull), nil
			}
		}
		return &functionv1.HostReply{}, nil
	case *functionv1.HostCall_NextBatch:
		if s.cfg.Request.GetCheck() == nil {
			return refuse("this invocation has no blocks"), nil
		}
		batch, err := s.nextBatch(ctx)
		if err != nil {
			return nil, err
		}
		return &functionv1.HostReply{Reply: &functionv1.HostReply_Blocks{Blocks: batch}}, nil
	case *functionv1.HostCall_EmitFindings:
		return s.emitFindings(k.EmitFindings.GetFindings())
	case *functionv1.HostCall_BlobRead:
		return s.blobRead(ctx, k.BlobRead)
	case *functionv1.HostCall_BlobCreate:
		return s.blobCreate(ctx, k.BlobCreate)
	case *functionv1.HostCall_BlobWrite:
		return s.blobWrite(ctx, k.BlobWrite)
	case *functionv1.HostCall_BlobClose:
		return s.blobClose(ctx, k.BlobClose)
	case *functionv1.HostCall_EmitBlob:
		return s.emitBlob(ctx, k.EmitBlob)
	default:
		return nil, fmt.Errorf("%w: unknown host call", ErrABI)
	}
}

// nextBatch reads blocks until the batch reaches its block or byte cap. A
// block that would cross the byte cap waits for the next batch, unless the
// batch is empty, so a block larger than the cap travels alone.
func (s *Session) nextBatch(ctx context.Context) (*functionv1.BlockBatch, error) {
	batch := &functionv1.BlockBatch{}
	size := 0
	for len(batch.Blocks) < s.limits.BatchBlocks {
		b := s.pending
		s.pending = nil
		if b == nil {
			if s.exhausted || s.cfg.Blocks == nil {
				s.exhausted = true
				break
			}
			next, err := s.cfg.Blocks.Next(ctx)
			if errors.Is(err, io.EOF) {
				s.exhausted = true
				break
			}
			if err != nil {
				return nil, fmt.Errorf("function: read blocks: %w", err)
			}
			b = next
		}
		n := proto.Size(b)
		if len(batch.Blocks) > 0 && size+n > s.limits.BatchBytes {
			s.pending = b
			break
		}
		batch.Blocks = append(batch.Blocks, b)
		s.delivered[b.GetId()] = true
		size += n
	}
	batch.More = !s.exhausted || s.pending != nil
	s.Batches++
	return batch, nil
}

func (s *Session) emitFindings(findings []*functionv1.Finding) (*functionv1.HostReply, error) {
	check := s.cfg.Request.GetCheck()
	if check == nil {
		return nil, fmt.Errorf("%w: findings emitted by an invocation that is not a check", ErrABI)
	}
	for _, f := range findings {
		if !s.delivered[f.GetBlockId()] {
			return nil, fmt.Errorf("%w: a finding names block %q, which has not been delivered", ErrABI, f.GetBlockId())
		}
		if f.GetLocale() != "" && f.GetLocale() != check.GetTargetLocale() {
			return nil, fmt.Errorf("%w: a finding names locale %q, which is not under check", ErrABI, f.GetLocale())
		}
		// The caps count the whole invocation, so a sink that keeps what it
		// receives holds at most MaxFindings findings of MaxFindingBytes.
		s.findings++
		s.findingsB += proto.Size(f)
		if s.findings > s.limits.MaxFindings {
			return nil, fmt.Errorf("%w: more than %d findings", ErrFindingLimit, s.limits.MaxFindings)
		}
		if s.findingsB > s.limits.MaxFindingBytes {
			return nil, fmt.Errorf("%w: more than %d bytes of findings", ErrFindingLimit, s.limits.MaxFindingBytes)
		}
	}
	if s.cfg.OnFindings != nil && len(findings) > 0 {
		if err := s.cfg.OnFindings(findings); err != nil {
			return nil, err
		}
	}
	return &functionv1.HostReply{}, nil
}

// Limits returns the limits the session enforces, defaults filled in.
func (s *Session) Limits() Limits { return s.limits }
