// Package sdk is the Go side of a function: the code a function author links
// into a module built with mainline Go for GOOS=wasip1.
//
// A check function registers its handler in an init function and leaves main
// empty. It reads blocks as a stream and reports findings as it goes:
//
//	func init() { sdk.HandleCheck(check) }
//	func main() {}
//
//	func check(ctx *sdk.Context, req *sdk.CheckRequest) error {
//		for b, err := range req.Blocks() {
//			if err != nil {
//				return err
//			}
//			… ctx.Report(finding) …
//		}
//		return nil
//	}
//
// Built with
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o check.wasm .
//
// the package supplies the module's one export and calls the host through its
// one import (see core/proto/function/v1/function.proto). Blocks arrive in
// batches and blobs in chunks, so the function's memory does not grow with
// the size of what it reads.
//
// Outside wasip1, Stub runs the same handler in-process against the host's
// own session, so the function's `go test` exercises it without WebAssembly.
package sdk

import (
	"errors"
	"fmt"
	"iter"

	"google.golang.org/protobuf/proto"

	contentv1 "github.com/neokapi/neokapi/core/proto/content/v1"
	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

// CheckFunc runs a check. It reads req.Blocks and reports findings with
// ctx.Report. An error means the function could not do its work; problems in
// the content are findings.
type CheckFunc func(ctx *Context, req *CheckRequest) error

var checkHandler CheckFunc

// HandleCheck registers the module's check handler. Call it from init.
func HandleCheck(fn CheckFunc) { checkHandler = fn }

// flushBytes is the encoded size of buffered findings that triggers an emit.
const flushBytes = 256 << 10

// Context is what a handler knows about its invocation, and its way to
// report, log and handle blobs.
type Context struct {
	// Function is the name the function was declared under.
	Function string
	// Config holds the settings its declaration passed.
	Config map[string]string

	h        host
	inputs   map[string]*functionv1.Blob
	buffered []*functionv1.Finding
	bufBytes int
	// logDone is set once the host refused a log line: its log is full, and
	// later lines would cost a host call each and be dropped.
	logDone bool
}

// Logf writes one line to the invocation's log at info level. Once the
// host's log is full, lines are dropped here without a host call.
func (c *Context) Logf(format string, args ...any) {
	c.log(functionv1.Log_LEVEL_INFO, format, args)
}

// Warnf writes one line to the invocation's log at warning level, as Logf
// does.
func (c *Context) Warnf(format string, args ...any) {
	c.log(functionv1.Log_LEVEL_WARN, format, args)
}

func (c *Context) log(level functionv1.Log_Level, format string, args []any) {
	if c.logDone {
		return
	}
	// A refused log line changes nothing the function returns, so the error
	// is not surfaced to the handler. The host refuses a line when its log is
	// full, and no later line would be kept.
	if _, err := c.h.call(&functionv1.HostCall{Call: &functionv1.HostCall_Log{
		Log: &functionv1.Log{Level: level, Message: fmt.Sprintf(format, args...)},
	}}); err != nil {
		c.logDone = true
	}
}

// Report adds findings to the invocation's output. Findings are buffered and
// sent in groups; each must name a block already read from the request.
func (c *Context) Report(findings ...*functionv1.Finding) error {
	for _, f := range findings {
		c.buffered = append(c.buffered, f)
		c.bufBytes += proto.Size(f)
	}
	if c.bufBytes >= flushBytes {
		return c.flush()
	}
	return nil
}

func (c *Context) flush() error {
	if len(c.buffered) == 0 {
		return nil
	}
	_, err := c.h.call(&functionv1.HostCall{Call: &functionv1.HostCall_EmitFindings{
		EmitFindings: &functionv1.EmitFindings{Findings: c.buffered},
	}})
	c.buffered, c.bufBytes = nil, 0
	return err
}

// CheckRequest is a check over a stream of blocks.
type CheckRequest struct {
	SourceLocale string
	// TargetLocale names the language under check; empty checks the source.
	TargetLocale string

	h     host
	first *functionv1.BlockBatch
}

// Blocks yields the blocks of the check, fetching each batch from the host
// when the previous one is used up. A host error ends the sequence with that
// error.
func (r *CheckRequest) Blocks() iter.Seq2[*contentv1.ContentBlock, error] {
	return func(yield func(*contentv1.ContentBlock, error) bool) {
		batch := r.first
		r.first = nil
		for batch != nil {
			for _, b := range batch.GetBlocks() {
				if !yield(b, nil) {
					return
				}
			}
			if !batch.GetMore() {
				return
			}
			reply, err := r.h.call(&functionv1.HostCall{Call: &functionv1.HostCall_NextBatch{NextBatch: &functionv1.NextBatch{}}})
			if err != nil {
				yield(nil, err)
				return
			}
			batch = reply.GetBlocks()
		}
	}
}

// host is one end of the import: the WebAssembly import in a wasip1 build,
// an in-process session in Stub.
type host interface {
	call(*functionv1.HostCall) (*functionv1.HostReply, error)
}

// run performs one invocation against h: read the request, dispatch it, hand
// back the response. It returns the export's status: 0 when a response was
// delivered, 1 when not even that was possible.
func run(h host) int32 {
	reply, err := h.call(&functionv1.HostCall{Call: &functionv1.HostCall_GetInput{GetInput: &functionv1.GetInput{}}})
	var resp *functionv1.InvokeResponse
	switch {
	case err != nil:
		resp = &functionv1.InvokeResponse{Error: "read input: " + err.Error()}
	case reply.GetInput() == nil:
		resp = &functionv1.InvokeResponse{Error: "read input: the host sent no request"}
	default:
		resp = dispatch(h, reply.GetInput())
	}
	if _, err := h.call(&functionv1.HostCall{Call: &functionv1.HostCall_SetOutput{
		SetOutput: &functionv1.SetOutput{Response: resp},
	}}); err != nil {
		return 1
	}
	return 0
}

func dispatch(h host, req *functionv1.InvokeRequest) (resp *functionv1.InvokeResponse) {
	if req.GetAbiVersion() != functionv1.AbiVersion_ABI_VERSION_1 {
		return &functionv1.InvokeResponse{Error: fmt.Sprintf("this function speaks ABI version 1, the host sent %d", req.GetAbiVersion())}
	}
	ctx := &Context{Function: req.GetFunction(), Config: req.GetConfig(), h: h, inputs: req.GetInputs()}
	defer func() {
		if r := recover(); r != nil {
			resp = &functionv1.InvokeResponse{Error: fmt.Sprintf("function panicked: %v", r)}
		}
	}()
	var err error
	switch kind := req.GetKind().(type) {
	case *functionv1.InvokeRequest_Check:
		if checkHandler == nil {
			return &functionv1.InvokeResponse{Error: "this function does not handle checks"}
		}
		err = checkHandler(ctx, &CheckRequest{
			SourceLocale: kind.Check.GetSourceLocale(),
			TargetLocale: kind.Check.GetTargetLocale(),
			h:            h,
			first:        kind.Check.GetFirstBatch(),
		})
	default:
		return &functionv1.InvokeResponse{Error: "the request names no kind this function handles"}
	}
	if ferr := ctx.flush(); err == nil {
		err = ferr
	}
	if err != nil {
		return &functionv1.InvokeResponse{Error: err.Error()}
	}
	return &functionv1.InvokeResponse{}
}

// errHost is the error a refused host call carries.
func errHost(msg string) error { return errors.New("host: " + msg) }
