package voicelog_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/bowrain/voicelog"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

const (
	keyA = workspace.ProjectKey("prj_voicelogaaaaaaaaaaaaaaaaaaaa")
	keyB = workspace.ProjectKey("prj_voicelogbbbbbbbbbbbbbbbbbbbb")
	ws   = "ws-harbour"
)

// rolePermissions gives "ann" every permission, "vi" the view permission
// alone, and anyone else none.
func rolePermissions(_ context.Context, _, userID string) (platauth.Permission, error) {
	switch userID {
	case "ann":
		return platauth.PermAll, nil
	case "vi":
		return platauth.PermViewContent, nil
	}
	return 0, nil
}

// fixture is a workspace with two bound projects, its voice store, and the
// voice read model over their logs.
func fixture(t *testing.T) (*bstore.PostgresStore, *platvoice.PostgresVoiceStore, *voicelog.Log) {
	t.Helper()
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	as, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	require.NoError(t, as.CreateWorkspace(ctx, &platauth.Workspace{ID: ws, Name: "Harbour", Slug: "harbour", Type: platauth.WorkspaceTypeTeam}))
	for id, key := range map[string]workspace.ProjectKey{"p-a": keyA, "p-b": keyB} {
		require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
			ID: id, Name: id, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
			WorkspaceID: ws, Properties: map[string]string{},
		}))
		_, err := cs.BindContextKey(ctx, id, string(key))
		require.NoError(t, err)
	}
	vs, err := platvoice.NewPostgresVoiceStore(db)
	require.NoError(t, err)
	return cs, vs, &voicelog.Log{WorkspaceID: ws, Content: cs, Gate: fixtureGate}
}

var lastOpID string

func nextOpID() string {
	lastOpID = workspace.NewOpID(time.Now(), lastOpID)
	return lastOpID
}

// push stores a voice.write of project key in its log as a segment pushed by
// member, as a push from a checkout lands it. It returns the operation.
func push(t *testing.T, cs *bstore.PostgresStore, projectID string, key workspace.ProjectKey, member string, put ...*coreprofile.VoiceProfile) workspace.Op {
	t.Helper()
	op, err := projector.VoiceWrite(key, time.Now(), projector.Origin{}, put, nil)
	require.NoError(t, err)
	return pushOp(t, cs, projectID, member, op)
}

func pushOp(t *testing.T, cs *bstore.PostgresStore, projectID, member string, op workspace.Op) workspace.Op {
	t.Helper()
	op.ID = nextOpID()
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	// As the server accepts a push: the gate judges it on the same
	// transaction (termslog.RecordVerdicts).
	require.NoError(t, cs.PutContextObjectsThen(t.Context(), projectID, platstore.Pusher{UserID: member},
		[]platstore.ContextObject{{Name: workspace.SegmentName("kapi"+member, op.ID), Data: data}},
		func(ctx context.Context, q bstore.Runner) error {
			_, err := termslog.RecordVerdicts(ctx, q, fixtureGate, projectID, []string{op.ID})
			return err
		}))
	return op
}

// fixtureGate is the review gate of fixture's read model.
var fixtureGate = &termslog.Gate{Project: rolePermissions}

func house(desc string) *coreprofile.VoiceProfile {
	return &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: desc}
}

// descriptions reads the workspace's profiles as the rows hold them.
func descriptions(t *testing.T, vs *platvoice.PostgresVoiceStore) map[string]string {
	t.Helper()
	all, err := vs.ListProfiles(t.Context(), ws)
	require.NoError(t, err)
	out := map[string]string{}
	for _, p := range all {
		out[p.ID] = p.Description
	}
	return out
}

// The rows are what the logs fold to. A write by a member who may not manage
// voice stands as a suggestion and changes no row, until a person keeps it.
// Each kept revision is a version. Folding the logs again into empty rows
// gives the same rows.
func TestReadModel_TheRowsAreTheGatedFold(t *testing.T) {
	cs, vs, l := fixture(t)
	ctx := t.Context()
	materialize := func() {
		t.Helper()
		require.NoError(t, l.MaterializeStore(ctx, vs))
	}

	push(t, cs, "p-a", keyA, "ann", house("Plain."))
	materialize()
	assert.Equal(t, map[string]string{"house": "Plain."}, descriptions(t, vs))

	viewers := push(t, cs, "p-a", keyA, "vi", house("Shouty!"))
	materialize()
	assert.Equal(t, map[string]string{"house": "Plain."}, descriptions(t, vs), "a viewer's write is a suggestion")
	folded, err := l.Fold(ctx, cs.DB())
	require.NoError(t, err)
	require.Len(t, folded.Suggestions["p-a"], 1)
	assert.Equal(t, "vi", folded.SuggestedBy[viewers.ID].UserID)

	rd, err := termslog.ReadGated(ctx, cs.LedgerReadsOn(cs.DB()), l.Gate, "p-a", keyA)
	require.NoError(t, err)
	kept, err := projector.KeepSuggestion(ctx, rd.Reader, folded.Suggestions["p-a"][0], time.Now())
	require.NoError(t, err)
	pushOp(t, cs, "p-a", "ann", kept)
	materialize()
	scoped := vs.InWorkspace(ws)
	got, err := scoped.GetProfile(ctx, "house")
	require.NoError(t, err)
	assert.Equal(t, "Shouty!", got.Description)
	assert.Equal(t, 2, got.Version)
	assert.Equal(t, "ann", got.UpdatedBy, "the member who kept it wrote it")
	versions, err := scoped.ListProfileVersions(ctx, "house")
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, "Plain.", versions[0].Snapshot.Description)

	// A profile in another project's log applies across the workspace.
	push(t, cs, "p-b", keyB, "ann", &coreprofile.VoiceProfile{ID: "promo", Name: "Promo", Description: "Bright."})
	materialize()
	want := map[string]string{"house": "Shouty!", "promo": "Bright."}
	assert.Equal(t, want, descriptions(t, vs))

	// The rows hold nothing the logs do not.
	_, err = cs.DB().ExecContext(ctx, `DELETE FROM voice_profiles; DELETE FROM voice_profile_versions`)
	require.NoError(t, err)
	materialize()
	assert.Equal(t, want, descriptions(t, vs))
	versions, err = scoped.ListProfileVersions(ctx, "house")
	require.NoError(t, err)
	assert.Len(t, versions, 1, "the versions come back from the log")
}

// A profile the server kept under a server id, which no log holds, is seeded
// into each bound project's log as the server's own write and comes back
// under its name slug. One a log already holds is not seeded again. Two names
// spelling one slug both survive.
func TestSeed_ProfilesNoLogHoldsMoveIntoTheLogs(t *testing.T) {
	cs, vs, l := fixture(t)
	ctx := t.Context()
	push(t, cs, "p-a", keyA, "ann", house("From kapi."))
	for _, row := range []struct{ id, name, desc string }{
		{"01legacyhouse", "House", "From the server."},
		{"01legacybrand", "Brand Voice", "Warm."},
		{"01legacybrand2", "brand voice", "Warmer."},
	} {
		_, err := cs.DB().ExecContext(ctx,
			`INSERT INTO voice_profiles_legacy (id, workspace_id, name, description, tone, style, examples, locales, channels, personas, autonomy, constraints, min_score, version, created_at, updated_at, created_by, updated_by, revision)
			 VALUES ($1, $2, $3, $4, '{}', '{}', '[]', '{}', '{}', '{}', '{}', '[]', 0, 3, NOW(), NOW(), 'old', 'old', 'r')`,
			row.id, ws, row.name, row.desc)
		require.NoError(t, err)
		time.Sleep(time.Millisecond) // created_at orders the seed
	}

	require.NoError(t, l.MaterializeStore(ctx, vs))
	assert.Equal(t, map[string]string{
		"house":         "From kapi.",
		"brand-voice":   "Warm.",
		"brand-voice-2": "Warmer.",
	}, descriptions(t, vs), "the log's version stands; the rest are seeded")

	for _, p := range []struct {
		id  string
		key workspace.ProjectKey
	}{{"p-a", keyA}, {"p-b", keyB}} {
		rd, err := termslog.ReadGated(ctx, cs.LedgerReadsOn(cs.DB()), l.Gate, p.id, p.key)
		require.NoError(t, err)
		held, err := projector.VoiceProfilesAsOf(ctx, rd.Reader, p.key, time.Time{})
		require.NoError(t, err)
		assert.Contains(t, held, "brand-voice", p.id)
		assert.Contains(t, held, "brand-voice-2", p.id)
		if p.id == "p-b" {
			assert.NotContains(t, held, "house", "a profile one log holds is that log's, and is seeded nowhere")
		}
	}
	legacy, err := vs.InWorkspace(ws).LegacyProfiles(ctx)
	require.NoError(t, err)
	assert.Empty(t, legacy, "the seed deletes what it moved")
}

// A workspace with a project no push has bound keeps its rows as written: the
// seed writes the legacy profiles to the rows directly, under their slugs.
func TestSeed_AnUnboundProjectGetsTheRowsDirectly(t *testing.T) {
	cs, vs, l := fixture(t)
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p-web", Name: "web", DefaultSourceLanguage: "en", WorkspaceID: ws, Properties: map[string]string{},
	}))
	projected, err := l.Projected(ctx, cs.DB())
	require.NoError(t, err)
	assert.False(t, projected)
	_, err = cs.DB().ExecContext(ctx,
		`INSERT INTO voice_profiles_legacy (id, workspace_id, name, description, tone, style, examples, locales, channels, personas, autonomy, constraints, min_score, version, created_at, updated_at, created_by, updated_by, revision)
		 VALUES ('01legacy', $1, 'House', 'Plain.', '{}', '{}', '[]', '{}', '{}', '{}', '{}', '[]', 0, 1, NOW(), NOW(), '', '', 'r')`, ws)
	require.NoError(t, err)

	require.NoError(t, voicelog.SeedAll(ctx, vs, cs, func(string) *termslog.Gate { return l.Gate }))
	assert.Equal(t, map[string]string{"house": "Plain."}, descriptions(t, vs))
	workspaces, err := vs.LegacyWorkspaces(ctx)
	require.NoError(t, err)
	assert.Empty(t, workspaces)
}
