package voicelog_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/bowrain/voicelog"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// roles is a set of project permissions a test changes as it goes.
type roles struct {
	mu   sync.Mutex
	perm map[string]platauth.Permission
}

func (r *roles) set(user string, p platauth.Permission) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.perm[user] = p
}

func (r *roles) project(_ context.Context, projectID string, by platstore.Pusher) (platauth.Permission, error) {
	user := by.UserID
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.perm[projectID+"/"+user]; ok {
		return p, nil
	}
	return r.perm[user], nil
}

// acceptVoice stores a voice.write of project key pushed by member, judged by
// g on the same transaction, as the server accepts a push.
func acceptVoice(t *testing.T, cs *bstore.PostgresStore, g *termslog.Gate, projectID string, key workspace.ProjectKey, member string, put ...*coreprofile.VoiceProfile) workspace.Op {
	t.Helper()
	op, err := projector.VoiceWrite(key, time.Now(), projector.Origin{}, put, nil)
	require.NoError(t, err)
	op.ID = nextOpID()
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	require.NoError(t, cs.PutContextObjectsThen(t.Context(), projectID, platstore.Pusher{UserID: member},
		[]platstore.ContextObject{{Name: workspace.SegmentName("kapi"+member, op.ID), Data: data}},
		func(ctx context.Context, q bstore.Runner) error {
			_, err := termslog.RecordVerdicts(ctx, q, g, projectID, []string{op.ID})
			return err
		}))
	return op
}

// A voice write is judged once, when the server accepts it. A role revoked
// afterwards neither reverts the profile nor deletes its row; a role granted
// to the author of a refused write does not make it stand.
func TestGate_AVoiceWriteIsJudgedOnceWhenAccepted(t *testing.T) {
	cs, vs, _ := fixture(t)
	ctx := t.Context()
	r := &roles{perm: map[string]platauth.Permission{"mo": platauth.PermAll, "tr": platauth.PermViewContent}}
	g := &termslog.Gate{Project: r.project}
	l := &voicelog.Log{WorkspaceID: ws, Content: cs, Gate: g}

	acceptVoice(t, cs, g, "p-a", keyA, "mo", house("Plain."))
	acceptVoice(t, cs, g, "p-a", keyA, "tr", house("Shouty!"))
	acceptVoice(t, cs, g, "p-b", keyB, "mo", &coreprofile.VoiceProfile{ID: "promo", Name: "Promo", Description: "Bright."})
	require.NoError(t, l.MaterializeStore(ctx, vs))
	want := map[string]string{"house": "Plain.", "promo": "Bright."}
	require.Equal(t, want, descriptions(t, vs))

	r.set("mo", platauth.PermViewContent)
	r.set("tr", platauth.PermAll)
	require.NoError(t, l.MaterializeStore(ctx, vs))
	assert.Equal(t, want, descriptions(t, vs), "a role changed after acceptance changes no row")
}

// A profile applies across the workspace, so a voice write needs manage_voice
// in every bound project, judged when the server accepts it.
func TestGate_AVoiceWriteNeedsEveryBoundProjectOnAcceptance(t *testing.T) {
	cs, vs, _ := fixture(t)
	ctx := t.Context()
	r := &roles{perm: map[string]platauth.Permission{"ann": platauth.PermAll, "p-a/pa": platauth.PermAll}}
	g := &termslog.Gate{Project: r.project}
	l := &voicelog.Log{WorkspaceID: ws, Content: cs, Gate: g}

	acceptVoice(t, cs, g, "p-a", keyA, "ann", house("Plain."))
	pas := acceptVoice(t, cs, g, "p-a", keyA, "pa", house("Loud."))
	require.NoError(t, l.MaterializeStore(ctx, vs))
	assert.Equal(t, map[string]string{"house": "Plain."}, descriptions(t, vs), "pa manages voice in p-a alone")
	f, err := l.Fold(ctx, cs.DB())
	require.NoError(t, err)
	require.Len(t, f.Suggestions["p-a"], 1)
	assert.Equal(t, pas.ID, f.Suggestions["p-a"][0].ID)
}

// A profile written to the rows while a project of the workspace was unbound
// is in no log. When the last project is bound, the first fold seeds it into
// the logs as the row holds it, and the row stays.
func TestSeed_ARowWrittenWhileUnboundSurvivesTheSwitch(t *testing.T) {
	cs, vs, l := fixture(t)
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
		ID: "p-web", Name: "web", DefaultSourceLanguage: "en", WorkspaceID: ws, Properties: map[string]string{},
	}))
	projected, err := l.Projected(ctx, cs.DB())
	require.NoError(t, err)
	require.False(t, projected)
	require.NoError(t, vs.InWorkspace(ws).PutDirect(ctx, &coreprofile.VoiceProfile{ID: "house", Name: "House", Description: "Written directly."}))
	require.NoError(t, l.MaterializeStore(ctx, vs))
	require.Equal(t, map[string]string{"house": "Written directly."}, descriptions(t, vs))

	_, err = cs.BindContextKey(ctx, "p-web", "prj_voicelogwebwebwebwebwebwebwe")
	require.NoError(t, err)
	require.NoError(t, l.MaterializeStore(ctx, vs))
	assert.Equal(t, map[string]string{"house": "Written directly."}, descriptions(t, vs), "the switch keeps the row")

	rd, err := termslog.ReadGated(ctx, cs.LedgerReadsOn(cs.DB()), l.Gate, "p-web", "prj_voicelogwebwebwebwebwebwebwe")
	require.NoError(t, err)
	held, err := projector.VoiceProfilesAsOf(ctx, rd.Reader, "prj_voicelogwebwebwebwebwebwebwe", time.Time{})
	require.NoError(t, err)
	require.Contains(t, held, "house", "the logs hold the profile now")
	assert.Equal(t, "Written directly.", held["house"].Description)
}
