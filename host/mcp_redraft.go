//go:build !js

package host

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// context_redraft over MCP: the tool `kapi context redraft` is the command
// for, through the same host function (App.Redraft).

func init() {
	RegisterMCPToolFactory(registerRedraftMCPTools)
	DeclareMCPPathArgs("context_redraft", MCPArgProjectRelative, "file")
}

type contextRedraftInput struct {
	Decision string `json:"decision,omitempty" jsonschema:"the block and language as a decision: decision:<document|unit|variant> or the bare id"`
	Block    string `json:"block,omitempty" jsonschema:"the block as block:<content key> or the bare key; give locale with it"`
	Locale   string `json:"locale,omitempty" jsonschema:"the language to draft the block into; a decision includes its own"`
	File     string `json:"file,omitempty" jsonschema:"the project-relative file that contains the block, when two files contain its content key"`
	Local    bool   `json:"local,omitempty" jsonschema:"in a project whose kapi.yaml declares a server, draft on this machine; the draft reaches the server with the next push"`
	Project  string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml, its root directory, or any path inside it (default: the project the MCP server started in)"`
}

func registerRedraftMCPTools(server *mcp.Server, a *App) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "context_redraft",
		Description: "Draft one block again into one language, at a person's request: one pass of the project's " +
			"own flow over the block's file, with the governance in force now, the block's prior version and any " +
			"reviewer notes in the prompt. The content memory and kept drafts are not used for it, and no other block " +
			"is sent to a provider. The draft waits for review; the edit is recorded with the origin flow:redraft. " +
			"Give the block as `decision` (decision:<document|unit|variant>), or as `block` with `locale`. " +
			"Returns the new draft.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in contextRedraftInput) (*mcp.CallToolResult, *RedraftResult, error) {
		path, err := a.mcpProjectPath(ctx, in.Project)
		if err != nil {
			return nil, nil, err
		}
		res, err := a.Redraft(ctx, path, RedraftRequest{
			Decision: in.Decision, Block: in.Block, Document: in.File, Locale: in.Locale, Local: in.Local,
		})
		if err != nil {
			return nil, nil, err
		}
		return nil, res, nil
	})
}
