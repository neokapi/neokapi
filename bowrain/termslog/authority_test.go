package termslog_test

import (
	"context"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// authorityFixture is the harbour workspace with permissions that differ by
// project: "ann" manages terms everywhere, the workspace included; "pa"
// manages terms in p-a alone; "pm" manages terms in both projects but not the
// workspace.
func authorityFixture(t *testing.T) (*bstore.PostgresStore, *sqlterms.PostgresStore, *termslog.Log) {
	t.Helper()
	cs, tb := fixture(t)
	rec := &termslog.Log{
		WorkspaceID: "ws-harbour", Content: cs,
		Principals: principalsFor(authorityPermissions, workspacePermissions),
	}
	return cs, tb.WithRecorder(rec), rec
}

// authorityPermissions are authorityFixture's project permissions.
func authorityPermissions(_ context.Context, projectID string, by platstore.Pusher) (platauth.Permission, error) {
	userID := by.UserID
	switch {
	case userID == "ann", userID == "pm":
		return platauth.PermAll, nil
	case userID == "pa" && projectID == "p-a":
		return platauth.PermAll, nil
	case userID == "tr":
		return platauth.PermViewContent | platauth.PermTranslate, nil
	}
	return platauth.PermViewContent, nil
}

// authorityGate is authorityFixture's review gate.
var authorityGate = admitRoles{Project: authorityPermissions, Workspace: workspacePermissions}

// store puts one operation in a project's log as a segment named under writer
// (with the pusher's id after it) and pushed by pushedBy, with id, as the
// server accepts it: judged by authorityFixture's gate.
func store(t *testing.T, cs *bstore.PostgresStore, projectID, writer string, pushedBy platstore.Pusher, id string) func(workspace.Op, error) {
	return func(op workspace.Op, err error) {
		t.Helper()
		require.NoError(t, err)
		op.ID = id
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		accept(t, cs, authorityGate, projectID, pushedBy,
			platstore.ContextObject{Name: workspace.SegmentName(writer+pushedBy.UserID, id), Data: data}, id)
	}
}

// storeRaw stores one operation as one segment of a project's log written
// by pushedBy without admission, as a legacy or forged object reaches a log:
// a reader admits nothing no judgement names.
func storeRaw(t *testing.T, cs *bstore.PostgresStore, projectID, writer string, pushedBy platstore.Pusher, id string) func(workspace.Op, error) {
	return func(op workspace.Op, err error) {
		t.Helper()
		require.NoError(t, err)
		op.ID = id
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		require.NoError(t, cs.PutContextObjects(t.Context(), projectID, pushedBy,
			[]platstore.ContextObject{{Name: workspace.SegmentName(writer+pushedBy.UserID, id), Data: data}}))
	}
}

func putIn(key workspace.ProjectKey, c termtypes.Concept) (workspace.Op, error) {
	return projector.TermsWrite(key, time.Now(), projector.Origin{}, projector.TermsChange{PutConcepts: []termtypes.Concept{c}})
}

// A widening lands in every project, so it needs manage_terms on the
// workspace: a member who manages terms in every project but not the
// workspace widens nothing, and the concept stays in the project that holds
// it.
func TestAuthority_AWideningNeedsTheWorkspace(t *testing.T) {
	cs, tb, rec := authorityFixture(t)
	ctx := t.Context()
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "pm"}, nextOpID())(putIn(keyA, concept("c-berth", "berth")))
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "pm"}, nextOpID())(projector.WidenConcept(keyA, time.Now(), projector.Origin{}, "c-berth"))
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-berth": {"approved", "p-a"}}, rows(t, tb))

	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "ann"}, nextOpID())(projector.WidenConcept(keyA, time.Now(), projector.Origin{}, "c-berth"))
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-berth": {"approved", "workspace"}}, rows(t, tb))
}

// A put to a concept other projects hold changes it only for someone who may
// manage terms where it lands; otherwise it stays a suggestion and the shared
// concept keeps the version that may stand everywhere.
func TestAuthority_AShareConceptChangesOnlyForWhoMayManageItEverywhere(t *testing.T) {
	cs, tb, rec := authorityFixture(t)
	ctx := t.Context()
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "ann"}, nextOpID())(putIn(keyA, concept("c-pier", "pier")))
	store(t, cs, "p-b", "kapi", platstore.Pusher{UserID: "ann"}, nextOpID())(putIn(keyB, concept("c-pier", "pier")))
	banned := concept("c-pier", "pier")
	banned.Terms[0].Status = "forbidden"
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "pa"}, nextOpID())(putIn(keyA, banned))
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-pier": {"approved", "p-a,p-b"}}, rows(t, tb),
		"pa manages terms in p-a alone, and c-pier lands in p-b too")
	folded, err := rec.Fold(ctx, cs.DB())
	require.NoError(t, err)
	require.Len(t, folded.Suggestions["p-a"], 1)
	assert.Equal(t, "pa", folded.SuggestedBy[folded.Suggestions["p-a"][0].ID].UserID)
}

// Versions of one concept in two projects are ordered by when the server
// accepted them, never by the ids a client chose.
func TestAuthority_ConflictsFollowTheServersAcceptedOrder(t *testing.T) {
	cs, tb, rec := authorityFixture(t)
	ctx := t.Context()
	late := workspace.NewOpID(time.Now().Add(24*time.Hour), "")
	early := workspace.NewOpID(time.Now().Add(-24*time.Hour), "")
	first := concept("c-quay", "quay")
	second := concept("c-quay", "quay")
	second.Terms[0].Status = "admitted"
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "ann"}, late)(putIn(keyA, first))
	store(t, cs, "p-b", "kapi", platstore.Pusher{UserID: "ann"}, early)(putIn(keyB, second))
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-quay": {"admitted", "p-a,p-b"}}, rows(t, tb),
		"the version the server accepted last stands, though its id sorts first")

	// A governed version waits for its review, in whatever order the ids
	// sort, and the concept keeps applying in both projects.
	banned := concept("c-quay", "quay")
	banned.Terms[0].Status = "forbidden"
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "ann"}, workspace.NewOpID(time.Now().Add(48*time.Hour), ""))(putIn(keyA, banned))
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-quay": {"admitted", "p-a,p-b"}}, rows(t, tb))
}

// An operation no member pushed takes effect nowhere: a claim token's push,
// under any writer name, and a terms write under the server's mark, which is
// no system write. A put that names nobody is refused, so no write can stand
// as the server's by naming nobody.
func TestAuthority_AnUnattributedOperationFailsClosed(t *testing.T) {
	cs, tb, rec := authorityFixture(t)
	ctx := t.Context()
	claim := platstore.Pusher{Claim: "p-a"}
	storeRaw(t, cs, "p-a", "kapi", claim, nextOpID())(putIn(keyA, concept("c-forged", "forged")))
	storeRaw(t, cs, "p-a", termslog.Writer, claim, nextOpID())(putIn(keyA, concept("c-claimed", "claimed")))
	// The server's mark is a store's to refuse on a terms write; one stored
	// before stores refused it takes no effect either.
	server, err := putIn(keyA, concept("c-server", "server"))
	require.NoError(t, err)
	server.ID = nextOpID()
	serverData, err := workspace.EncodeSegment([]workspace.Op{server})
	require.NoError(t, err)
	serverName := workspace.SegmentName(termslog.Writer, server.ID)
	require.ErrorIs(t, cs.PutContextObjects(ctx, "p-a", platstore.ServerPusher(),
		[]platstore.ContextObject{{Name: serverName, Data: serverData}}), platstore.ErrServerObject)
	_, err = cs.DB().ExecContext(ctx,
		`INSERT INTO context_objects (project_id, name, data, sha256, pushed_by, pushed_server) VALUES ($1, $2, $3, '', '', TRUE)`,
		"p-a", serverName, serverData)
	require.NoError(t, err)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Empty(t, rows(t, tb), "no unattributed write takes effect, the server's mark on a terms write included")

	op, err := putIn(keyA, concept("c-nobody", "nobody"))
	require.NoError(t, err)
	op.ID = nextOpID()
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	err = cs.PutContextObjects(ctx, "p-a", platstore.Pusher{}, []platstore.ContextObject{{Name: workspace.SegmentName(termslog.Writer, op.ID), Data: data}})
	require.ErrorIs(t, err, platstore.ErrUnattributedObject)
}

// One operation in two segments is attributed by the copy the server accepted
// first, and only by it. A translator's write stands as a suggestion; the
// manager pushing the same operation again reinstates it, since a judgement
// is upgraded, never downgraded, and the operation stays the translator's
// record. A manager's write pushed again by a translator stays in effect.
func TestAuthority_AttributionComesFromTheKeptCopy(t *testing.T) {
	cs, tb, rec := authorityFixture(t)
	ctx := t.Context()
	id := nextOpID()
	op, err := putIn(keyA, concept("c-copy", "copy"))
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "tr"}, id)(op, err)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Empty(t, rows(t, tb), "the translator's write stands as a suggestion")
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "ann"}, id)(op, err)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-copy": {"approved", "p-a"}}, rows(t, tb), "the manager's push of the same operation reinstates it")
	f, err := rec.Fold(ctx, cs.DB())
	require.NoError(t, err)
	assert.Empty(t, f.Suggestions["p-a"], "nothing waits once it is reinstated")

	id = nextOpID()
	op, err = putIn(keyA, concept("c-kept", "kept"))
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "ann"}, id)(op, err)
	store(t, cs, "p-a", "kapi", platstore.Pusher{UserID: "tr"}, id)(op, err)
	require.NoError(t, rec.MaterializeStore(ctx, tb))
	assert.Equal(t, map[string][2]string{"c-copy": {"approved", "p-a"}, "c-kept": {"approved", "p-a"}}, rows(t, tb),
		"the manager's write stays in effect when a translator pushes it again")
}
