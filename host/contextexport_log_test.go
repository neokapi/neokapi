package host

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// The context a push carries is the project's operation log: the one the
// projector writes and the stores are projections of, which holds the context
// operations kapi records as well as the store writes they lead to. An App
// left to choose its own workspace (no SetWorkspaceRoot) records an
// observation and keeps it, and the package holds the observation, the keep,
// and the terms write the keep made.
func TestProjectContextPackage_CarriesTheProjectsOperationLog(t *testing.T) {
	isolateCheckExecution(t)
	// No data root named: a test binary then keeps each checkout's context in
	// a workspace of its own, which is where a second log could hide.
	t.Setenv("KAPI_DATA_DIR", "")
	app := &App{SourceLang: "en"}
	t.Cleanup(app.Shutdown)
	root := contextOpsProject(t, "ctxexportlog")
	ctx := t.Context()

	rule := proposeUtilise(t, app, root, agentIn("s-export"))
	kept, err := app.KeepContextOperation(ctx, ContextKeepRequest{Actor: person, Project: recipeOf(root), ID: rule.ID})
	require.NoError(t, err)

	pkg, _, err := app.ProjectContextPackage(ctx, recipeOf(root))
	require.NoError(t, err)
	key := workspace.ProjectKey(projectIDFor("ctxexportlog"))
	var ops []workspace.Op
	for _, doc := range pkg.Layout {
		if !strings.HasPrefix(doc.Path, workspace.RemoteLogDir) {
			continue
		}
		seg, err := workspace.DecodeSegment(doc.Data, key)
		require.NoError(t, err)
		ops = append(ops, seg...)
	}
	ids := map[string]string{}
	kinds := map[string]int{}
	for _, op := range ops {
		ids[op.ID] = op.Kind
		kinds[op.Kind]++
	}
	assert.Equal(t, contextop.OpKindPrefix+string(contextop.KindObserve), ids[rule.ID], "the observation travels")
	assert.Equal(t, contextop.OpKindPrefix+string(contextop.KindKeep), ids[kept.ID], "the keep travels")
	assert.Positive(t, kinds[projector.KindTerms], "the terms write the keep made travels")
}
