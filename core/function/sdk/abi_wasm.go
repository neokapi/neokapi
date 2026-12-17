//go:build wasm

// The import and export are the same in any GOARCH=wasm build. A function is
// built for GOOS=wasip1; the host refuses a GOOS=js module at compile time,
// because it imports the JavaScript runtime.

package sdk

import (
	"unsafe"

	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
	"google.golang.org/protobuf/proto"
)

// hostCall is the module's one import. It passes the encoded HostCall at
// req and receives the encoded HostReply into resp. A non-negative result is
// the reply's length. A negative result is the length the reply needs when
// it does not fit in respCap; the host keeps the reply, and a call with an
// empty request (reqLen 0) collects it.
//
//go:wasmimport kapi_function_v1 call
func hostCall(req unsafe.Pointer, reqLen uint32, resp unsafe.Pointer, respCap uint32) int64

// invoke is the module's one export. The host calls it once per invocation.
//
//go:wasmexport kapi_function_v1_invoke
func invoke() int32 { return run(wasmHost{}) }

// The host calls invoke through the export, which static analysis does not
// follow; this reference keeps it and what it calls reachable for linters.
var _ = invoke

// replyBuf receives host replies. It grows when a reply needs more room.
var replyBuf = make([]byte, 64<<10)

type wasmHost struct{}

func (wasmHost) call(c *functionv1.HostCall) (*functionv1.HostReply, error) {
	req, err := proto.Marshal(c)
	if err != nil {
		return nil, err
	}
	n := hostCall(unsafe.Pointer(unsafe.SliceData(req)), uint32(len(req)), unsafe.Pointer(unsafe.SliceData(replyBuf)), uint32(len(replyBuf)))
	if n < 0 {
		replyBuf = make([]byte, -n)
		n = hostCall(nil, 0, unsafe.Pointer(unsafe.SliceData(replyBuf)), uint32(len(replyBuf)))
		if n < 0 {
			return nil, errHost("the reply did not fit the buffer it asked for")
		}
	}
	reply := &functionv1.HostReply{}
	if err := proto.Unmarshal(replyBuf[:n], reply); err != nil {
		return nil, err
	}
	if reply.GetError() != "" {
		return reply, errHost(reply.GetError())
	}
	return reply, nil
}
