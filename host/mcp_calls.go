package host

import (
	"cmp"
	"slices"
	"sync"
)

// MCPToolCall is how often one tool was called in this kapi mcp session.
// Plugin is the plugin that adds the tool, and empty for a tool of kapi.
type MCPToolCall struct {
	Plugin string
	Tool   string
	Calls  int
}

// mcpToolCalls counts the tool calls of a kapi mcp session.
type mcpToolCalls struct {
	mu    sync.Mutex
	calls map[string]int
	// plugins maps the name of a tool to the plugin that adds it.
	plugins map[string]string
}

func (c *mcpToolCalls) add(tool string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls == nil {
		c.calls = map[string]int{}
	}
	c.calls[tool]++
}

func (c *mcpToolCalls) fromPlugin(tool, plugin string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.plugins == nil {
		c.plugins = map[string]string{}
	}
	c.plugins[tool] = plugin
}

// MCPToolCalls returns the tools that were called in this kapi mcp session, by
// name. It is empty for every other command.
func (a *App) MCPToolCalls() []MCPToolCall {
	c := &a.mcpCalls
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]MCPToolCall, 0, len(c.calls))
	for tool, n := range c.calls {
		out = append(out, MCPToolCall{Plugin: c.plugins[tool], Tool: tool, Calls: n})
	}
	slices.SortFunc(out, func(x, y MCPToolCall) int { return cmp.Compare(x.Tool, y.Tool) })
	return out
}
