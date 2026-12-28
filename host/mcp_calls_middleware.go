//go:build !js

package host

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCPCallsMiddleware counts each call that a tool of the server ran for
// (MCPToolCalls). Any other call is not counted: one of an unknown
// tool, or one with an argument that the tool does not take.
func (a *App) MCPCallsMiddleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			// A tool that fails returns a result with IsError set. An error
			// here means that no tool ran.
			if call, ok := req.(*mcp.CallToolRequest); ok && err == nil {
				a.mcpCalls.add(call.Params.Name)
			}
			return res, err
		}
	}
}
