package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
)

// voiceOnly is a sign-in store that knows one workspace and the voice it binds.
type voiceOnly struct {
	auth.AuthStore
	bound string
}

func (v voiceOnly) GetWorkspace(_ context.Context, id string) (*platauth.Workspace, error) {
	return &platauth.Workspace{ID: id, VoiceProfileID: v.bound}, nil
}

// A translation is drafted, checked and held to the ship gate with one voice.
// Each of the three reads the bindings of the collection, the stream, the
// project and the workspace in the same order, so at every level they name the
// same profile.
func TestVoice_DraftsChecksAndGateReadOneBinding(t *testing.T) {
	levels := []string{"workspace", "project", "stream", "collection"}
	profiles := map[string]*coreprofile.VoiceProfile{}
	for _, l := range levels {
		profiles["bp-"+l] = &coreprofile.VoiceProfile{ID: "bp-" + l, Name: l, Scope: originTestWS}
	}
	bound := func(on bool, level string) map[string]string {
		if !on {
			return map[string]string{}
		}
		return map[string]string{coreprofile.PropertyProfileID: "bp-" + level}
	}
	for n := range levels {
		t.Run(levels[n], func(t *testing.T) {
			ctx := t.Context()
			srv, cs, _ := newOriginTestServer(t)
			srv.wsStores.termsFactory = func() terms.Store { return &testTermStore{terms.NewInMemoryStore()} }
			srv.VoiceStore = &editorFakeVoiceStore{profiles: profiles}
			srv.AuthStore = voiceOnly{bound: "bp-workspace"}

			proj := seedOriginProject(t, cs, "ladder")
			proj.Properties = bound(n >= 1, "project")
			require.NoError(t, cs.UpdateProject(ctx, proj))
			seedCheckStream(t, cs, proj.ID, "main")
			if n >= 2 {
				_, err := cs.DB().ExecContext(ctx, `UPDATE streams SET properties = ? WHERE project_id = ? AND name = 'main'`,
					`{"`+coreprofile.PropertyProfileID+`":"bp-stream"}`, proj.ID)
				require.NoError(t, err)
			}
			col := &platstore.Collection{ProjectID: proj.ID, Name: "docs", Kind: platstore.CollectionUploaded, Stream: "main", ConnectorConfig: bound(n >= 3, "collection")}
			require.NoError(t, cs.CreateCollection(ctx, col))
			require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: "a.txt", Format: "txt", ItemType: "file", CollectionID: col.ID}))

			drafts, err := jobs.TranslateBinding{
				Store: cs, Voice: srv.VoiceStore, WorkspaceDefault: srv.editorVoiceContext().WorkspaceDefault,
				Project: proj, WorkspaceID: originTestWS, ProjectID: proj.ID, Stream: "main", ItemName: "a.txt", TargetLocale: "fr",
			}.Resolve(ctx)
			require.NoError(t, err)
			checks, err := srv.checksAtPoint(ctx, proj.ID, "main", "a.txt", originTestWS, "acme", "fr")
			require.NoError(t, err)
			gate, err := srv.readGateVoices(ctx, proj, "main", originTestWS, []model.LocaleID{"fr"}, func(model.LocaleID) []coreprofile.TermRule { return nil })
			require.NoError(t, err)

			for who, got := range map[string]*coreprofile.VoiceProfile{
				"the draft": drafts.Profile, "the checks": checks.Voice, "the ship gate": gate.in(gate.collection("a.txt"), "fr").profile,
			} {
				if assert.NotNil(t, got, who) {
					assert.Equal(t, "bp-"+levels[n], got.ID, who)
				}
			}
		})
	}
}
