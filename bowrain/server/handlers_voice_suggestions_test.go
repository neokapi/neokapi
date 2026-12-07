package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

const voiceSuggestKey = workspace.ProjectKey("prj_voicesuggestaaaaaaaaaaaaaaaa")

// A voice edit pushed by a member who may only view the project is a
// suggestion: the workspace's profile stays as it was, the project's voice
// suggestions list it, and a member who manages voice keeps it, after which it
// takes effect. A member of another workspace reads nothing through the route,
// and a viewer cannot keep it.
func TestVoiceSuggestions_AViewersPushIsKeptByAManager(t *testing.T) {
	srv, token := newTestServer(t)
	ctx := t.Context()
	cs := withPostgresTerms(t, srv)
	vs, err := bvoice.NewPostgresVoiceStore(cs.DB())
	require.NoError(t, err)
	srv.VoiceStore = vs
	boundProject(t, cs, "p-suggest", voiceSuggestKey)
	attacker := addWorkspaceWithOwner(t, srv, "attacker-ws", "attacker", "attacker-user", "attacker@example.com")
	viewer := &platauth.User{ID: "viewer-user", Email: "viewer@example.com", Name: "Vi"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, viewer))
	require.NoError(t, srv.AuthStore.AddMember(ctx, "test-ws", viewer.ID, platauth.RoleViewer))
	viewerToken, err := platauth.GenerateToken(viewer, "test-secret", time.Hour)
	require.NoError(t, err)

	rec := memoryReq(t, srv, http.MethodPost, "/api/v1/test/voice-profiles", token, `{"name":"House","description":"Plain."}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	op, err := projector.VoiceWrite(voiceSuggestKey, time.Now(), projector.Origin{},
		[]*coreprofile.VoiceProfile{{ID: "house", Name: "House", Description: "Shouty!"}}, nil)
	require.NoError(t, err)
	op.ID = workspace.NewOpID(time.Now(), "")
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	// A translator, who may not manage voice, pushes it: stored as the push
	// route stores it, through admission.
	translator := &platauth.User{ID: "translator-user", Email: "translator@example.com", Name: "Tr"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, translator))
	require.NoError(t, srv.AuthStore.AddMember(ctx, "test-ws", translator.ID, platauth.RoleMember))
	pr, err := srv.principals().OfPusher(ctx, "test-ws", "p-suggest", platstore.Member(translator.ID))
	require.NoError(t, err)
	_, err = srv.admitContext(ctx, "p-suggest", voiceSuggestKey, pr, admission.Batch{
		Ops: []workspace.Op{op}, Pushed: true,
		Objects: []platstore.ContextObject{{Name: workspace.SegmentName("kapivi", op.ID), Data: data}},
	})
	require.NoError(t, err)
	require.NoError(t, srv.materializeVoice(ctx, "test-ws"))

	description := func() string {
		t.Helper()
		got, err := srv.voiceIn("test-ws").GetProfile(ctx, "house")
		require.NoError(t, err)
		return got.Description
	}
	assert.Equal(t, "Plain.", description(), "a translator's push is a suggestion")

	rec = memoryReq(t, srv, http.MethodGet, "/api/v1/test/p-suggest/voice/suggestions", token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var listed VoiceSuggestionsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listed))
	require.Len(t, listed.Suggestions, 1)
	sg := listed.Suggestions[0]
	assert.Equal(t, op.ID, sg.ID)
	assert.Equal(t, translator.ID, sg.By)
	require.Len(t, sg.Change.Put, 1)
	assert.Equal(t, "Shouty!", sg.Change.Put[0].Description)

	assert.Equal(t, http.StatusNotFound,
		do(t, srv, http.MethodGet, "/api/v1/attacker/p-suggest/voice/suggestions", attacker, ""),
		"another workspace's member reads nothing")
	assert.Equal(t, http.StatusForbidden,
		do(t, srv, http.MethodPost, "/api/v1/test/p-suggest/voice/suggestions/"+op.ID+"/keep", viewerToken, ""),
		"a viewer keeps nothing")
	assert.Equal(t, http.StatusForbidden,
		do(t, srv, http.MethodPost, "/api/v1/test/voice-profiles/rebuild", viewerToken, ""),
		"nor rebuilds the workspace's profiles")

	assert.Equal(t, http.StatusNoContent,
		do(t, srv, http.MethodPost, "/api/v1/test/p-suggest/voice/suggestions/"+op.ID+"/keep", token, ""))
	assert.Equal(t, "Shouty!", description(), "the kept write takes effect")
	rec = memoryReq(t, srv, http.MethodGet, "/api/v1/test/p-suggest/voice/suggestions", token, "")
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listed))
	assert.Empty(t, listed.Suggestions)

	assert.Equal(t, http.StatusNoContent,
		do(t, srv, http.MethodPost, "/api/v1/test/voice-profiles/rebuild", token, ""))
	assert.Equal(t, "Shouty!", description(), "a rebuild folds the same logs to the same rows")
}
