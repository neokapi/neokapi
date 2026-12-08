package host

import (
	"fmt"
	"testing"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

func TestZZDebug(t *testing.T) {
	app, _ := contextOpsApp(t)
	root := contextOpsProject(t, "ctxops-settle")
	proposeUtilise(t, app, root, agentIn("s1"))
	_, err := app.RecordContextCorrection(t.Context(), ContextCorrectRequest{
		Actor: agentIn("s2"), Project: recipeOf(root), From: "utilise", To: "use",
		Evidence: []contextop.Evidence{{Path: "config/app.yaml", Unit: "farewell"}},
	})
	fmt.Println("err", err)
	ws, _ := app.Workspace(t.Context())
	ops, _ := ws.Select(t.Context(), workspace.OpQuery{})
	for _, op := range ops {
		fmt.Println(op.ID, op.Kind, string(op.Payload)[:min(200, len(op.Payload))])
	}
}
