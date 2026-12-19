package mcp

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/neokapi/neokapi/bowrain/core/store"
)

// refuseReservedStream refuses a tool call whose arguments name the reserved
// stream value, so every tool that takes a stream refuses it the same way.
func refuseReservedStream() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if call, ok := req.(*mcp.CallToolRequest); ok && call.Params != nil {
				var args struct {
					Stream     string `json:"stream"`
					StreamName string `json:"stream_name"`
				}
				// Arguments that do not parse are the tool's to refuse.
				if json.Unmarshal(call.Params.Arguments, &args) == nil &&
					(store.ReservedStream(args.Stream) || store.ReservedStream(args.StreamName)) {
					return nil, store.ErrReservedStream
				}
			}
			return next(ctx, method, req)
		}
	}
}
