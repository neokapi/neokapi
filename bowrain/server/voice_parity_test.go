package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/devenvtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
	"github.com/neokapi/neokapi/host/facetest/fixture"
)

// editedFjordline is the fixture's voice profile with one field changed, as a
// person writes it in `kapi voice edit` and in the web editor.
const editedFjordline = `name: Fjordline
description: Plain, exact writing for people who read closely.
tone:
  personality: [clear, restrained]
  formality: neutral
`

// One voice edit, made once in the web and once in kapi, is one history.
//
// Two copies of the same project start from the same operation log. In one, a
// person approves a translation in kapi and then edits the voice profile with
// `kapi voice edit`. In the other, the project lives on the server: the same
// person approves the same translation in the web and makes the same edit
// through the voice profile route. The server keys the profile by the name
// slug kapi keys it by. Both approvals record one governing fingerprint, the
// server's decision context reconstructs the web approval as made under the
// context it names, both logs record the same edit and the same voice.write,
// and both fold to a profile with one fingerprint, which the server's rows
// hold.
func TestVoiceParity_AWebEditIsTheSameHistoryAsAKapiEdit(t *testing.T) {
	ctx := t.Context()

	// kapi, on a data root of its own: the context operations and the store
	// writes share the machine's workspace.
	devenvtest.DataRoot(t)
	p := facetest.Write(t)
	a := &host.App{}
	a.ActAs(host.TestPerson)
	a.InitRegistries()
	t.Cleanup(a.Shutdown)
	cmd := host.NewEnvCommand(ctx, "parity")
	host.AddProjectFlag(cmd)
	host.AddResourceFlags(cmd)
	require.NoError(t, cmd.Flags().Set("project", p.Recipe))
	facetest.ApproveDecision(t, p)
	person, err := a.ContextNeighbours(ctx, cmd, contextnav.NeighboursRequest{Node: contextnav.Ref{Kind: contextnav.KindPerson}})
	require.NoError(t, err)
	localID, err := host.DecisionArg(fixture.DecisionRef(t, person))
	require.NoError(t, err)
	local, err := a.ContextDecisionContext(ctx, cmd, contextnav.DecisionContextRequest{Decision: localID})
	require.NoError(t, err)
	require.Equal(t, contextnav.CheckMatches, local.Check)
	require.NotEmpty(t, local.Decision.GoverningFingerprint)
	document := local.Decision.Path
	if document == "" {
		document = local.Decision.Document
	}

	editor := filepath.Join(t.TempDir(), "editor.sh")
	require.NoError(t, os.WriteFile(editor, []byte("#!/bin/sh\ncat > \"$1\" <<'KAPIEOF'\n"+editedFjordline+"KAPIEOF\n"), 0o700))
	t.Setenv("VISUAL", editor)
	edited, err := a.EditVoiceProfile(ctx, cmd, host.VoiceEditRequest{Profile: "Fjordline"})
	require.NoError(t, err)
	require.True(t, edited.Changed)
	require.Equal(t, fixture.VoiceID, edited.ID)
	kapiPackage := contextPackage(t, a, p.Recipe)

	// The server: a second copy of the project on a data root of its own,
	// pushed before anything was decided, with the workspace's voice
	// profiles folded from the projects' logs.
	devenvtest.AnotherDataRoot(t)
	before := facetest.Write(t)
	b := &host.App{}
	b.ActAs(host.TestPerson)
	b.InitRegistries()
	t.Cleanup(b.Shutdown)
	srv, token := newTestServer(t)
	cs := withPostgresTerms(t, srv)
	vs, err := bvoice.NewPostgresVoiceStore(cs.DB())
	require.NoError(t, err)
	srv.VoiceStore = vs
	hs := httptest.NewServer(srv.GetEcho())
	t.Cleanup(hs.Close)
	proj := &platstore.Project{
		Name: "Fjordline", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, cs.CreateProject(ctx, proj))
	pushRecipe(t, cs, proj.ID, before.Recipe)
	require.NoError(t, contextRemote(t, hs.URL, "test", proj.ID, token).Put(ctx, contextPackage(t, b, before.Recipe)...))

	// The web approval of the same translation.
	blk := &model.Block{ID: fixture.DecisionKey, Translatable: true}
	blk.SetSourceText("Berth")
	blk.SetTargetText("nb", "Kai")
	require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: document, Format: "json"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", document, []*model.Block{blk}))
	rows, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "main", ItemName: document, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	sb, err := cs.GetBlock(ctx, proj.ID, "main", rows[0].ID)
	require.NoError(t, err)
	body, err := json.Marshal(change.Set{Ops: []change.Op{
		decide(at(document, rows[0].ID, "nb"), platstore.TargetRevision(sb, "nb"), change.OutcomeEstablish)}})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, do(t, srv, http.MethodPost,
		"/api/v1/test/projects/"+proj.ID+"/streams/main/changes", token, string(body)))
	decisions, err := cs.ListUnitDecisions(ctx, proj.ID, "main")
	require.NoError(t, err)
	require.Len(t, decisions, 1)
	web := decisions[0]
	assert.Equal(t, local.Decision.GoverningFingerprint, web.GoverningFingerprint,
		"the web approval records the fingerprint the kapi approval recorded")

	// The push brought the checkout's profile into the workspace, under the
	// id kapi stores it under. The web: the same edit through the route.
	rec := memoryReq(t, srv, http.MethodGet, "/api/v1/test/voice-profiles/"+fixture.VoiceID, token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var stored VoiceProfileResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &stored))
	require.NotEmpty(t, stored.Revision)
	save, err := voiceSave(*stored.VoiceProfile,
		`{"name":"Fjordline","description":"Plain, exact writing for people who read closely.","tone":{"personality":["clear","restrained"],"formality":"neutral"}}`)
	require.NoError(t, err)
	rec = memoryReq(t, srv, http.MethodPatch, "/api/v1/test/voice-profiles/"+fixture.VoiceID, token, save)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The decision context of the web approval, after the edit, names the
	// context the approval was made under.
	rec = memoryReq(t, srv, http.MethodGet, "/api/v1/test/"+proj.ID+"/context/decision?decision="+
		url.QueryEscape(contextnav.DecisionRefID(web.ItemName, web.Unit, web.Variant)), token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var answer contextnav.DecisionContextAnswer
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	require.NotNil(t, answer.Then)
	assert.Equal(t, contextnav.CheckMatches, answer.Check, "%v then=%s now=%s recorded=%s",
		answer.Notes, answer.Then.Fingerprint, answer.Now.Fingerprint, web.GoverningFingerprint)

	// The kapi log, read as the server reads a pushed log: the checkout's
	// package on a project of its own.
	kapiCopy := &platstore.Project{
		Name: "Fjordline kapi", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
		WorkspaceID: "test-ws", Properties: map[string]string{},
	}
	require.NoError(t, cs.CreateProject(ctx, kapiCopy))
	require.NoError(t, contextRemote(t, hs.URL, "test", kapiCopy.ID, token).Put(ctx, kapiPackage...))

	// The same log: an edit record naming the same change and fingerprint,
	// and a voice.write putting the same profile under the same id.
	webEdit, webWrite := lastVoiceWrite(t, srv, proj.ID)
	kapiEdit, kapiWrite := lastVoiceWrite(t, srv, kapiCopy.ID)
	assert.Equal(t, kapiEdit.Profile, webEdit.Profile)
	assert.Equal(t, kapiEdit.Wrote, webEdit.Wrote, "the edit records name one fingerprint")
	assert.Equal(t, kapiEdit.Changes, webEdit.Changes, "and one change")
	require.Len(t, webWrite.Put, 1)
	require.Len(t, kapiWrite.Put, 1)
	assert.Equal(t, kapiWrite.Put[0].ID, webWrite.Put[0].ID)
	assert.Equal(t, voiceFingerprint(t, kapiWrite.Put[0]), voiceFingerprint(t, webWrite.Put[0]))

	// The same profile, folded from either log, and in the server's rows.
	serverLog, key, err := srv.ProjectLog(ctx, proj.ID)
	require.NoError(t, err)
	kapiLog, kapiKey, err := srv.ProjectLog(ctx, kapiCopy.ID)
	require.NoError(t, err)
	fromServer, err := projector.VoiceProfilesAsOf(ctx, serverLog, key, time.Time{})
	require.NoError(t, err)
	fromKapi, err := projector.VoiceProfilesAsOf(ctx, kapiLog, kapiKey, time.Time{})
	require.NoError(t, err)
	require.Contains(t, fromServer, fixture.VoiceID)
	require.Contains(t, fromKapi, fixture.VoiceID)
	fingerprint := voiceFingerprint(t, fromKapi[fixture.VoiceID])
	assert.Equal(t, fingerprint, voiceFingerprint(t, fromServer[fixture.VoiceID]))
	row, err := srv.voiceIn("test-ws").GetProfile(ctx, fixture.VoiceID)
	require.NoError(t, err)
	assert.Equal(t, fingerprint, voiceFingerprint(t, row), "the row is what the logs fold to")
}

// pushRecipe stores the recipe's governance on the project, as a push does.
func pushRecipe(t *testing.T, cs *bstore.PostgresStore, projectID, recipePath string) {
	t.Helper()
	ctx := t.Context()
	recipe, err := project.Load(recipePath)
	require.NoError(t, err)
	doc, digest, err := project.EncodeGovernance(recipe)
	require.NoError(t, err)
	require.NoError(t, cs.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(ctx, &platstore.ProjectGovernance{
			ProjectID: projectID, Stream: "main", Digest: digest, Document: doc,
		})
	}))
}

// contextPackage is a checkout's context package as a push carries it.
func contextPackage(t *testing.T, a *host.App, recipePath string) []workspace.Object {
	t.Helper()
	pkg, _, err := a.ProjectContextPackage(t.Context(), recipePath)
	require.NoError(t, err)
	var objects []workspace.Object
	for _, d := range pkg.Layout {
		objects = append(objects, workspace.Object{Name: d.Path, Data: d.Data})
	}
	return objects
}

// lastVoiceWrite is the newest voice edit record a project's ledger holds and
// the newest voice.write its log holds.
func lastVoiceWrite(t *testing.T, s *Server, projectID string) (*contextop.VoiceEdit, projector.VoiceChange) {
	t.Helper()
	ctx := t.Context()
	ledger, err := s.ContextLedger(ctx, projectID, LedgerMember{})
	require.NoError(t, err)
	records, err := ledger.Records(ctx, contextop.Filter{Kinds: []contextop.Kind{contextop.KindEdit}})
	require.NoError(t, err)
	var edit *contextop.VoiceEdit
	var newest time.Time
	for _, r := range records {
		if r.Voice != nil && !r.At.Before(newest) {
			edit, newest = r.Voice, r.At
		}
	}
	require.NotNil(t, edit, "the log records the edit")
	log, key, err := s.ProjectLog(ctx, projectID)
	require.NoError(t, err)
	ops, err := log.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindVoice})
	require.NoError(t, err)
	require.NotEmpty(t, ops, "and the voice.write")
	change, err := projector.VoiceChangeOf(ctx, log, ops[len(ops)-1])
	require.NoError(t, err)
	return edit, change
}

// voiceFingerprint is the fingerprint of what a profile says.
func voiceFingerprint(t *testing.T, p *coreprofile.VoiceProfile) string {
	t.Helper()
	fp, err := contextop.VoiceFingerprint(coreprofile.Authored(p))
	require.NoError(t, err)
	return fp
}
