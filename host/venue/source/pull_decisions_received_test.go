package source

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A decision a pull reads from the venue's ledger is recorded here, and the
// project's context push leaves it out: the venue holds it, and sending it
// back would carry it as this pusher's write, which a venue refuses from a
// pusher who may not decide. A decision made in the checkout still travels.
func TestPull_ADecisionFromTheVenueIsNotPushedBack(t *testing.T) {
	ctx := context.Background()
	srv := newRefServer(t, "proj1", ref.Ref{Content: 5})
	conn := keyedCheckout(t, srv)
	up(t, conn)
	filed := filedAs(t, conn, keyedItem, "greeting")
	srv.pulled = []venue.UnitDecision{{
		ItemName: keyedItem, Unit: filed, Variant: "fr",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
		DecidedBy: "reviewer@example.test", Updated: "2026-10-06T10:00:00Z",
	}}
	res, err := conn.Pull(ctx, venueconn.PullOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, res.DecisionsStaged)

	w, err := conn.app.Projector(ctx, conn.project.Root)
	require.NoError(t, err)
	require.True(t, w.Logged(), "the checkout records its decisions in the workspace log")
	ws, err := conn.app.Workspace(ctx)
	require.NoError(t, err)

	origins := func(ops []workspace.Op) []state.EntryOrigin {
		var out []state.EntryOrigin
		for _, op := range ops {
			if op.Kind != projector.KindDecision {
				continue
			}
			var body struct {
				Steps []struct {
					Entries []state.JournalEntry `json:"entries"`
				} `json:"steps"`
			}
			require.NoError(t, json.Unmarshal(op.Payload, &body))
			for _, s := range body.Steps {
				for _, e := range s.Entries {
					out = append(out, e.Origin)
				}
			}
		}
		return out
	}
	held, err := ws.Select(ctx, workspace.OpQuery{Project: w.Key()})
	require.NoError(t, err)
	require.Equal(t, []state.EntryOrigin{state.OriginVenue}, origins(held),
		"the log holds the pulled decision, so a rebuild replays it")

	approveFrench(t, conn, keyedItem, "farewell")

	remote := workspace.NewFileRemote(t.TempDir())
	_, err = ws.NewSync(remote, w.Key(), w.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds}).Push(ctx)
	require.NoError(t, err)
	names, err := remote.List(ctx, workspace.RemoteLogDir)
	require.NoError(t, err)
	var pushed []workspace.Op
	for _, name := range names {
		data, err := remote.Get(ctx, name)
		require.NoError(t, err)
		ops, err := workspace.DecodeSegment(data, w.Key())
		require.NoError(t, err)
		pushed = append(pushed, ops...)
	}
	assert.Equal(t, []state.EntryOrigin{state.OriginLocal}, origins(pushed),
		"the push carries the checkout's own decision and not the venue's")
}
