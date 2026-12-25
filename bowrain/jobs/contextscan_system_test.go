package jobs

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	fwterms "github.com/neokapi/neokapi/terms"
)

// TestContextScanWorker_FilesCandidatesOnTheServersAccount runs a scan
// against a terms store that records every write in the project's log, as
// the worker's does. The scan files its candidates as a system write: the
// candidates are rows, and the log holds the write under the server's mark.
func TestContextScanWorker_FilesCandidatesOnTheServersAccount(t *testing.T) {
	f := newContextScanFixture(t)
	ctx := t.Context()
	cs, err := bstore.NewPostgresStoreFromDB(f.db)
	require.NoError(t, err)
	const (
		projectID = "proj-scan-sys"
		wsID      = "ws-demo"
		key       = workspace.ProjectKey("prj_scansys")
	)
	storekeytest.Workspace(t, f.db, wsID, "acme")
	f.deps.ContentStore = cs
	f.deps.TermsResolver = TermsResolverFunc(func(workspaceID string) (fwterms.Terminology, error) {
		opened, err := sqlterms.NewPostgresStoreFromDB(f.db, storekeytest.Of(t, f.db, workspaceID))
		if err != nil {
			return nil, err
		}
		return opened.WithRecorder(&termslog.Log{WorkspaceID: wsID, Content: cs, Tool: "bowrain-worker"}), nil
	})
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID: projectID, Name: "Scan Test", DefaultSourceLanguage: "en-US", WorkspaceID: wsID,
	}))
	_, err = cs.BindContextKey(ctx, projectID, string(key))
	require.NoError(t, err)
	collection := &store.Collection{
		ProjectID: projectID, Name: "docs", Kind: store.CollectionConnected, Owner: venue.ContextOwnerRecipe,
	}
	require.NoError(t, cs.CreateCollection(ctx, collection))
	lines := []string{
		"Kapifiles describe a Flowgraph. Every Flowgraph runs on Kapifiles.",
		"A Flowgraph has steps. Kapifiles name them.",
	}
	for i := range 3 {
		name := fmt.Sprintf("docs/page-%d.md", i)
		require.NoError(t, cs.StoreItem(ctx, projectID, "main", &store.Item{
			Name: name, Format: "markdown", ItemType: "file", CollectionID: collection.ID,
		}))
		blocks := make([]*model.Block, len(lines))
		for j, line := range lines {
			blocks[j] = model.NewBlock(fmt.Sprintf("p-%d-%d", i, j), line)
		}
		require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", name, blocks))
	}

	job := f.seedJob(t, wsID, ContextScanRequest{Project: projectID, ProfileName: "Scan Voice"})
	require.NoError(t, processContextScanJob(ctx, f.deps, job.ID))
	got, err := f.deps.Store.GetContextScanJob(ctx, job.ID)
	require.NoError(t, err)
	require.Equal(t, ContextScanStatusCompleted, got.Status, "error: %s", got.Error)

	tb, err := sqlterms.NewPostgresStoreFromDB(f.db, storekeytest.Key(t, "acme"))
	require.NoError(t, err)
	concepts, err := tb.Concepts(ctx)
	require.NoError(t, err)
	var filed []string
	for _, cp := range concepts {
		if termcandidate.IsCandidate(cp, "en") {
			filed = append(filed, cp.ID)
		}
	}
	require.NotEmpty(t, filed, "the candidates are rows")

	entries, err := admission.ReadProjectLog(ctx, cs, projectID, key)
	require.NoError(t, err)
	var system int
	for _, e := range entries {
		if e.Op.Kind == projector.KindTerms {
			assert.True(t, admission.SystemWrite(e), "the filing is a system write: %+v", e.PushedBy)
			assert.Equal(t, store.ServerPusher(), e.PushedBy)
			system++
		}
	}
	assert.Positive(t, system, "the log holds the filing")

	untrusted, err := cs.UntrustedServerWorkspaces(ctx)
	require.NoError(t, err)
	assert.NotContains(t, untrusted, wsID, "a scan filing under the server's mark is trusted at start")
}
