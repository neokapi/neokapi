package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/bowrain/admission"

	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/bowrain/voicewrite"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// voiceRevisionOf is the current revision of a profile of workspace wsID,
// the base a client that read it names when it writes.
func voiceRevisionOf(t *testing.T, s *Server, wsID, id string) string {
	t.Helper()
	store, ok := s.voiceIn(wsID).(voiceRevisions)
	require.True(t, ok, "the voice store keeps revisions")
	revs, err := store.Revisions(t.Context(), []string{id})
	require.NoError(t, err)
	return revs[id]
}

// voiceRevisionNamed is the revision of the workspace profile named name, or
// empty when there is none.
func voiceRevisionNamed(t *testing.T, s *Server, wsID, name string) string {
	t.Helper()
	profiles, err := s.VoiceStore.ListProfiles(t.Context(), wsID)
	require.NoError(t, err)
	for _, p := range profiles {
		if strings.EqualFold(p.Name, name) {
			return voiceRevisionOf(t, s, wsID, p.ID)
		}
	}
	return ""
}

// withBaseRevision adds base_revision to a JSON body that names none, as a
// client that read the profile at that revision sends it.
func withBaseRevision(t *testing.T, body, base string) string {
	t.Helper()
	if base == "" || strings.Contains(body, `"base_revision"`) {
		return body
	}
	var fields map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &fields))
	fields["base_revision"] = base
	out, err := json.Marshal(fields)
	require.NoError(t, err)
	return string(out)
}

// createVoiceProfile creates p as the server's own write (writeVoiceProfile),
// recorded in the projects' logs where the workspace keeps them.
func createVoiceProfile(t *testing.T, s *Server, p *coreprofile.VoiceProfile) {
	t.Helper()
	// Written by a member who manages voice profiles, as the route writes.
	writer := principal.Principal{Kind: principal.Person, UserID: "voice-writer", WorkspaceID: p.Scope,
		Project: platauth.PermAll, Workspace: platauth.PermAll}
	projects, err := s.ContentStore.ListWorkspaceProjects(t.Context(), p.Scope)
	require.NoError(t, err)
	var ids []string
	for _, proj := range projects {
		ids = append(ids, proj.ID)
	}
	everywhere, err := writer.InProjects(ids, func(string) (principal.Principal, error) { return writer, nil })
	require.NoError(t, err)
	res, err := s.writeVoiceProfile(principal.WithContext(t.Context(), everywhere), p.Scope, voicewrite.Write{
		After: p, Actor: optypes.Actor{Kind: optypes.ActorPerson}, Note: "written by the test",
		PushedBy: writer.Pusher(),
	})
	require.NoError(t, err)
	require.NotNil(t, res.Profile)
	p.ID = res.Profile.ID
}

// updateVoiceProfileAt writes p as a write no edit record names: a profile
// put a member who manages voice profiles pushed with nothing beside it.
// Where the voice rows share the logs' database, it is a voice.write
// admitted to each bound project's log as that member's. Otherwise it writes
// the row on its current revision.
func updateVoiceProfileAt(ctx context.Context, t *testing.T, s *Server, p *coreprofile.VoiceProfile) error {
	t.Helper()
	vs, vok := s.VoiceStore.(*bvoice.PostgresVoiceStore)
	cs, cok := postgresContentStore(s.ContentStore)
	if vok && cok && vs.DB() == cs.DB() {
		projects, err := cs.LedgerReadsOn(cs.DB()).WorkspaceProjects(ctx, p.Scope)
		require.NoError(t, err)
		writer := principal.Principal{Kind: principal.Person, UserID: "voice-writer", WorkspaceID: p.Scope,
			Project: platauth.PermAll, Workspace: platauth.PermAll}
		put := coreprofile.Authored(p)
		put.ID = coreprofile.Slug(p.Name)
		at := time.Now()
		var parts []admission.Part
		for _, proj := range projects {
			if proj.Key == "" {
				continue
			}
			op, err := projector.VoiceWrite(workspace.ProjectKey(proj.Key), at, projector.Origin{By: "test"}, []*coreprofile.VoiceProfile{put}, nil)
			require.NoError(t, err)
			op.ID = workspace.NewOpID(at, "")
			parts = append(parts, admission.Part{Project: admission.Project{ID: proj.ID, Key: workspace.ProjectKey(proj.Key)}, Batch: admission.Batch{Ops: []workspace.Op{op}, Answer: true}})
		}
		require.NoError(t, cs.InContextTx(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
			_, err := admission.AdmitAnswer(ctx, tx, writer, parts)
			return err
		}))
		return s.materializeVoice(ctx, p.Scope)
	}
	store, ok := s.voiceIn(p.Scope).(interface {
		UpdateProfileAt(ctx context.Context, p *coreprofile.VoiceProfile, base string) error
	})
	require.True(t, ok, "the voice store checks the revision an update names")
	return store.UpdateProfileAt(ctx, p, voiceRevisionOf(t, s, p.Scope, p.ID))
}
