package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// logEntries are the entries of one kind in a project's log, oldest first, as a
// checkout reads them.
func logEntries(t *testing.T, env *matrixEnv, projectID string, key workspace.ProjectKey, kind string) []workspace.Op {
	t.Helper()
	remote := contextRemote(t, env.hs.URL, "test", projectID, env.bearer[pViewer])
	names, err := remote.List(t.Context(), workspace.RemoteLogDir)
	require.NoError(t, err)
	var out []workspace.Op
	for _, name := range names {
		data, err := remote.Get(t.Context(), name)
		require.NoError(t, err)
		ops, err := workspace.DecodeSegment(data, key)
		require.NoError(t, err)
		for _, op := range ops {
			if op.Kind == kind {
				out = append(out, op)
			}
		}
	}
	workspace.SortOps(out)
	return out
}

// A person saves in Bowrain what somebody else changed in a checkout. The push
// from the checkout is refused on both of its routes, the row stays, and the
// checkout can read who wrote the other version. A push of another field lands
// beside the save, in every project the concept applies in, also when its entry
// is older than the save.
func TestPush_AFieldSomebodyChangedInBowrainIsRefused(t *testing.T) {
	t.Run("a concept of one project", func(t *testing.T) { bothChangeAConcept(t, reachOwn) })
	t.Run("a concept of two projects", func(t *testing.T) { bothChangeAConcept(t, reachShared) })
}

func bothChangeAConcept(t *testing.T, reach effectReach) {
	t.Helper()
	env, f, _ := changeSetEnv(t)
	env.bearer[pOwner] = env.owner
	pulled := termtypes.Concept{ID: "mx-both", Domain: "ui", Definition: "First.", Terms: []termtypes.Term{{Text: "save", Locale: "en", Status: model.TermApproved}}}
	env.seedConcept(t, f, reach, pulled)

	edit := func(change func(*termtypes.Concept)) workspace.Op {
		t.Helper()
		mine := pulled
		change(&mine)
		over, err := projector.TermsChange{PutConcepts: []termtypes.Concept{mine}}.Over(map[string]termtypes.Concept{"mx-both": pulled})
		require.NoError(t, err)
		return newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"}, over))
	}
	domain := edit(func(c *termtypes.Concept) { c.Domain = "files" })

	theirs := pulled
	theirs.Definition = "Theirs."
	changes, err := venue.ConceptChanges(pulled, theirs)
	require.NoError(t, err)
	status, body := env.send(t, pAdmin, f, http.MethodPatch, "/api/v1/test/concepts/mx-both", venue.FieldSave{Changes: changes})
	require.Equal(t, http.StatusOK, status, string(body))

	refused := func(status int, body []byte) {
		t.Helper()
		assert.Equal(t, http.StatusConflict, status, string(body))
		var answer ErrorResponse
		require.NoError(t, json.Unmarshal(body, &answer))
		assert.Equal(t, venue.CodeBothChanged, answer.Code)
		assert.Contains(t, answer.Error, `You and another member both changed the term "save".`)
		row, _, _ := env.conceptRow(t, "mx-both")
		assert.Equal(t, []string{"ui", "Theirs."}, []string{row.Domain, row.Definition}, "nothing was written")
	}
	segment := func(op workspace.Op) apiclient.ContextObjectWire {
		t.Helper()
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		return apiclient.ContextObjectWire{Name: workspace.SegmentName(pushedWriter(pOwner), op.ID), Data: data}
	}
	both := segment(edit(func(c *termtypes.Concept) { c.Domain, c.Definition = "files", "Mine." }))
	refused(env.send(t, pOwner, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/objects",
		apiclient.ContextObjectBatch{Objects: []apiclient.ContextObjectWire{both}}))
	refused(env.send(t, pOwner, f, http.MethodPost, "/api/v1/projects/"+f.A+"/sync/main/push/commit",
		map[string]any{"context_objects": []apiclient.ContextObjectWire{both}}))

	logs := map[string]workspace.ProjectKey{f.A: f.KeyA, f.B: f.KeyB}
	if reach == reachOwn {
		delete(logs, f.B)
	}
	for projectID, key := range logs {
		entries := logEntries(t, env, projectID, key, projector.KindTerms)
		saved := entries[len(entries)-1].ID
		assert.Contains(t, string(entries[len(entries)-1].Payload),
			`"concept_changes":{"mx-both":{"fields":[{"field":"definition","was":"First.","now":"Theirs."}]}}`, "the save names its field and no other")
		names, err := contextRemote(t, env.hs.URL, "test", projectID, env.bearer[pViewer]).(interface {
			Authors(ctx context.Context, entries []string) (map[string]string, error)
		}).Authors(t.Context(), []string{saved, "0wsv3m38zd000000000000zz"})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{saved: matrixAdmin}, names, "a display name, and nothing for an entry the log lacks")
	}

	accepted, raw := env.pushOps(t, pOwner, f, f.A, pushedWriter(pOwner), domain)
	require.True(t, accepted, raw)
	row, _, _ := env.conceptRow(t, "mx-both")
	assert.Equal(t, []string{"files", "Theirs."}, []string{row.Domain, row.Definition})
}

// The names of the people who wrote a project's entries are for the people who
// can open that project.
func TestContextAuthors_AnswersOnlyForAProjectTheCallerCanRead(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	env.bearer[pOwner] = env.owner
	concept := termtypes.Concept{ID: "mx-authors", Terms: []termtypes.Term{{Text: "save", Locale: "en", Status: model.TermApproved}}}
	env.seedConcept(t, f, reachOwn, concept)
	entry := logEntries(t, env, f.A, f.KeyA, projector.KindTerms)[0].ID
	ask := func(p principalKind, projectID string, entries ...string) (int, string) {
		t.Helper()
		status, body := env.send(t, p, f, http.MethodGet, "/api/v1/test/"+projectID+"/context/authors?entries="+url.QueryEscape(strings.Join(entries, ",")), nil)
		return status, string(body)
	}
	status, body := ask(pViewer, f.A, entry)
	assert.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, entry)
	assert.NotContains(t, body, "@", "never an email address")

	status, body = ask(pViewer, f.B, entry)
	assert.Equal(t, http.StatusOK, status, body)
	assert.JSONEq(t, `{"authors":{}}`, body, "another project's entry has no author here")
	status, _ = ask(pUnattributed, f.A, entry)
	assert.Equal(t, http.StatusUnauthorized, status)
	setProjectWorkspace(t, env.cs, f.B, "elsewhere")
	status, _ = ask(pViewer, f.B, entry)
	assert.Equal(t, http.StatusNotFound, status, "a project of another workspace")
	status, _ = ask(pViewer, f.A, make([]string, apiclient.ContextAuthorsMax+1)...)
	assert.Equal(t, http.StatusBadRequest, status)
}

// A voice profile that two people change is asked about as a term is.
func TestPush_AVoiceSomebodyChangedInBowrainIsRefused(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	env.bearer[pOwner] = env.owner
	pulled := &profile.VoiceProfile{ID: "mx-voice", Name: "MX voice", Description: "First.", MinScore: 60}
	env.pushAsOwner(t, f, f.A, newOp(t)(projector.VoiceWrite(f.KeyA, time.Now(), projector.Origin{By: "import"}, []*profile.VoiceProfile{pulled}, nil)))

	edit := func(change func(*profile.VoiceProfile)) workspace.Op {
		t.Helper()
		mine := *pulled
		change(&mine)
		op, ok, err := projector.VoiceWriteOver(f.KeyA, time.Now(), projector.Origin{By: "import"},
			map[string]*profile.VoiceProfile{"mx-voice": pulled}, []*profile.VoiceProfile{&mine}, nil)
		require.True(t, ok)
		return newOp(t)(op, err)
	}
	score := edit(func(v *profile.VoiceProfile) { v.MinScore = 80 })

	theirs := *pulled
	theirs.Description = "Theirs."
	changes, err := venue.VoiceChanges(*pulled, theirs)
	require.NoError(t, err)
	status, body := env.send(t, pAdmin, f, http.MethodPatch, "/api/v1/test/voice-profiles/mx-voice", venue.FieldSave{Changes: changes})
	require.Equal(t, http.StatusOK, status, string(body))

	accepted, raw := env.pushOps(t, pOwner, f, f.A, pushedWriter(pOwner), edit(func(v *profile.VoiceProfile) { v.Description = "Mine." }))
	assert.False(t, accepted)
	assert.Contains(t, raw, "409 ")
	assert.Contains(t, raw, `You and another member both changed the voice \"MX voice\".`)

	accepted, raw = env.pushOps(t, pOwner, f, f.A, pushedWriter(pOwner), score)
	require.True(t, accepted, raw)
	got, err := voicescope.InWorkspace(env.s.VoiceStore, "test-ws").GetProfile(t.Context(), "mx-voice")
	require.NoError(t, err)
	assert.Equal(t, "Theirs.", got.Description)
	assert.Equal(t, 80, got.MinScore)
}

// A push whose entry says it changed something its record does not hold is
// refused on both routes, for a manager and for a translator whose write would
// stand as a suggestion. The next member's push goes through.
func TestPush_AnEntryThatSaysMoreThanItsRecordIsRefused(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	env.bearer[pOwner] = env.owner
	held := termtypes.Concept{ID: "mx-more", Terms: []termtypes.Term{{Text: "save", Locale: "en", Status: model.TermApproved}}}
	env.seedConcept(t, f, reachShared, held)
	now := held
	now.Domain = "files"
	change, err := projector.TermsChange{PutConcepts: []termtypes.Concept{now}}.Over(map[string]termtypes.Concept{held.ID: held})
	require.NoError(t, err)
	for name, says := range map[string]string{
		"a field no term has":           `{"field":"colour","now":"red"}`,
		"a value of another kind":       `{"field":"domain","now":7}`,
		"a mark its term does not have": `{"field":"terms","now":{"text":"save","locale":"en","status":"approved","competitor_term":true}}`,
	} {
		for _, p := range []principalKind{pOwner, pTranslator} {
			t.Run(name+" from the "+string(p), func(t *testing.T) {
				op := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"}, change))
				was := string(op.Payload)
				op.Payload = json.RawMessage(strings.Replace(was, `{"field":"domain","was":"","now":"files"}`, says, 1))
				require.NotEqual(t, was, string(op.Payload))
				accepted, raw := env.pushOps(t, p, f, f.A, pushedWriter(p), op)
				assert.False(t, accepted)
				assert.Contains(t, raw, workspace.ShortOpID(op.ID), "it names the entry")
				assert.NotContains(t, raw, "save", "and no term")
				assert.GreaterOrEqual(t, env.commitOps(t, p, f, f.A, pushedWriter(p), op), 400)
			})
		}
	}
	for projectID, key := range map[string]workspace.ProjectKey{f.A: f.KeyA, f.B: f.KeyB} {
		op := newOp(t)(projector.TermsWrite(key, time.Now(), projector.Origin{By: "apply"}, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "mx-next-" + projectID}}}))
		accepted, raw := env.pushOps(t, pAdmin, f, projectID, pushedWriter(pAdmin), op)
		require.True(t, accepted, raw)
	}
}

// A voice write that lists no profile where one belongs is refused on both
// routes. Where the log holds one already, the voices are read, pushed to and
// listed as if it were not there.
func TestPush_AVoiceWriteNobodyCanReadStopsNobody(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	env.bearer[pOwner] = env.owner
	empty := func() workspace.Op {
		return newOp(t)(workspace.Op{Project: f.KeyA, Kind: projector.KindVoice, At: time.Now(), Payload: []byte(`{"steps":[{"create_profiles":[null]}]}`)}, nil)
	}
	for _, p := range []principalKind{pOwner, pTranslator} {
		op := empty()
		accepted, raw := env.pushOps(t, p, f, f.A, pushedWriter(p), op)
		assert.False(t, accepted)
		assert.Contains(t, raw, workspace.ShortOpID(op.ID), "it names the entry")
		assert.GreaterOrEqual(t, env.commitOps(t, p, f, f.A, pushedWriter(p), op), 400)
	}

	env.logWrite(t, f, platstore.Member(matrixManager), empty())
	suggested := empty()
	data, err := workspace.EncodeSegment([]workspace.Op{suggested})
	require.NoError(t, err)
	verdict, err := admission.VerdictSegment(f.KeyA, suggested.ID, []string{suggested.ID}, nil, "")
	require.NoError(t, err)
	require.NoError(t, env.cs.PutContextObjects(t.Context(), f.A, platstore.Member(matrixManager), []platstore.ContextObject{{Name: workspace.SegmentName("mxlog", suggested.ID), Data: data}}))
	require.NoError(t, env.cs.PutContextObjects(t.Context(), f.A, platstore.ServerPusher(), []platstore.ContextObject{verdict}))

	env.pushAsOwner(t, f, f.A, newOp(t)(projector.VoiceWrite(f.KeyA, time.Now(), projector.Origin{By: "import"}, []*profile.VoiceProfile{{ID: "mx-next", Name: "MX next"}}, nil)))
	_, err = voicescope.InWorkspace(env.s.VoiceStore, "test-ws").GetProfile(t.Context(), "mx-next")
	require.NoError(t, err, "the voice another member pushes is there")
	status, body := env.send(t, pAdmin, f, http.MethodGet, "/api/v1/test/"+f.A+"/voice/suggestions", nil)
	assert.Equal(t, http.StatusOK, status, string(body))
	status, body = env.send(t, pAdmin, f, http.MethodGet, "/api/v1/test/review/queue", nil)
	assert.Equal(t, http.StatusOK, status, string(body))
}
