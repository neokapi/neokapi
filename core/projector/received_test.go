package projector_test

import (
	"encoding/json"

	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// What a pull copied from the venue into the project, the translation it
// wrote to a file and the terms it read, stays in the log and is never pushed
// back: the venue holds it. The same writes made here travel.
func TestAPullsWritesAreNotPushed(t *testing.T) {
	p, ws, _ := open(t)
	ctx := t.Context()

	pulled := flowEdit("d-pulled", 1, 0)
	pulled.Origin = projector.Origin{By: projector.OriginPull}
	_, err := p.RecordEdit(ctx, pulled)
	require.NoError(t, err)
	require.NoError(t, p.With(projector.Origin{By: projector.OriginPull}).Terms().
		AddConcept(ctx, termtypes.Concept{ID: "c-pulled", Domain: "venue"}))

	_, err = p.RecordEdit(ctx, flowEdit("d-local", 1, 0))
	require.NoError(t, err)
	require.NoError(t, p.Terms().AddConcept(ctx, termtypes.Concept{ID: "c-local", Domain: "here"}))

	held, err := ws.Select(ctx, workspace.OpQuery{Project: key})
	require.NoError(t, err)
	byID := map[string]workspace.Op{}
	for _, op := range held {
		byID[op.ID] = op
	}

	remote := workspace.NewFileRemote(t.TempDir())
	_, err = ws.NewSync(remote, key, p.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds}).Push(ctx)
	require.NoError(t, err)
	names, err := remote.List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)
	var origins []string
	for _, name := range names {
		data, err := remote.Get(ctx, name)
		require.NoError(t, err)
		ops, err := workspace.DecodeSegment(data, key)
		require.NoError(t, err)
		for _, op := range ops {
			require.Contains(t, byID, op.ID)
			origins = append(origins, op.Kind+" "+originOf(t, op))
		}
	}
	assert.ElementsMatch(t, []string{projector.KindEdit + " flow:up", projector.KindTerms + " "}, origins,
		"only the writes made here are pushed")
}

// originOf is the By of an operation's recorded origin, "" for none.
func originOf(t *testing.T, op workspace.Op) string {
	t.Helper()
	var body struct {
		Origin projector.Origin `json:"origin"`
	}
	require.NoError(t, json.Unmarshal(op.Payload, &body))
	return body.Origin.By
}
