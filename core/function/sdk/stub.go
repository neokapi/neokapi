//go:build !wasip1

package sdk

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/neokapi/neokapi/core/function/protocol"
	contentv1 "github.com/neokapi/neokapi/core/proto/content/v1"
	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

// Stub runs the registered handler in-process, in place of a WebAssembly
// host. It drives the same protocol.Session the host runs, and encodes every
// crossing as protobuf, so a handler tested through Stub meets the host it
// meets in a module: the same batches, the same checks on findings, the same
// blob rules.
type Stub struct {
	// Function is the name passed to the handler.
	Function string
	// Config holds the settings passed to the handler.
	Config map[string]string
	// Inputs are blobs the handler may read, by name.
	Inputs map[string]StubBlob
	// Limits bound the session; zero fields take the host's defaults. A
	// small BatchBlocks makes a test cross batch boundaries.
	Limits protocol.Limits
}

// StubBlob is an input blob for Stub.
type StubBlob struct {
	MediaType string
	Data      []byte
}

// StubResult is what a handler produced through Stub.
type StubResult struct {
	Findings []*functionv1.Finding
	// Blobs holds the bytes of each emitted blob, by name.
	Blobs map[string][]byte
	// Log holds the handler's log lines.
	Log string
	// Batches counts the block batches delivered.
	Batches int
}

// Check runs the registered check handler over blocks. The error is the one
// the function answered with, or the session's when the handler broke the
// protocol.
func (s Stub) Check(sourceLocale, targetLocale string, blocks []*contentv1.ContentBlock) (*StubResult, error) {
	ctx := context.Background()
	store := protocol.NewMemoryBlobs()
	inputs := map[string]*functionv1.Blob{}
	for name, b := range s.Inputs {
		inputs[name] = store.Put(b.MediaType, b.Data)
	}
	res := &StubResult{Blobs: map[string][]byte{}}
	var log strings.Builder
	sess, err := protocol.New(ctx, protocol.Config{
		Limits: s.Limits,
		Request: &functionv1.InvokeRequest{
			AbiVersion: functionv1.AbiVersion_ABI_VERSION_1,
			Function:   s.Function,
			Config:     s.Config,
			Inputs:     inputs,
			Kind: &functionv1.InvokeRequest_Check{Check: &functionv1.CheckRequest{
				SourceLocale: sourceLocale,
				TargetLocale: targetLocale,
			}},
		},
		Blocks: protocol.Slice(blocks),
		Blobs:  store,
		OnFindings: func(f []*functionv1.Finding) error {
			res.Findings = append(res.Findings, f...)
			return nil
		},
		Log: &log,
	})
	if err != nil {
		return nil, err
	}
	h := &stubHost{ctx: ctx, session: sess}
	run(h)
	res.Log, res.Batches = log.String(), sess.Batches
	if h.failure != nil {
		return res, h.failure
	}
	if sess.Output == nil {
		return res, errors.New("the function returned without a response")
	}
	if msg := sess.Output.GetError(); msg != "" {
		return res, errors.New(msg)
	}
	for name, b := range sess.Emitted {
		res.Blobs[name], _ = store.Bytes(b.GetHandle())
	}
	return res, nil
}

// stubHost passes each call to the session as encoded bytes. A call the
// session rejects ends the invocation in a module; here every later call
// fails with the same error, and Check reports it.
type stubHost struct {
	ctx     context.Context
	session *protocol.Session
	failure error
}

func (h *stubHost) call(c *functionv1.HostCall) (*functionv1.HostReply, error) {
	if h.failure != nil {
		return nil, h.failure
	}
	raw, err := proto.Marshal(c)
	if err != nil {
		return nil, err
	}
	out, err := h.session.Handle(h.ctx, raw)
	if err != nil {
		h.failure = err
		return nil, err
	}
	reply := &functionv1.HostReply{}
	if err := proto.Unmarshal(out, reply); err != nil {
		return nil, err
	}
	if reply.GetError() != "" {
		return reply, errHost(reply.GetError())
	}
	return reply, nil
}
