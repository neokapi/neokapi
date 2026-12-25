package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/screens/screentypes"
)

const (
	askedKey      = workspace.ProjectKey("prj_askedaaaaaaaaaaaaaaaaaaaaaaa")
	askedOtherKey = workspace.ProjectKey("prj_askedbbbbbbbbbbbbbbbbbbbbbbb")
	askedWriter   = "asked-writer"
)

// askedWorkspace is a workspace of two bound projects that hold the voice
// "Docs", and a writer who may not change it. The log of p-asked holds what a
// team that used kapi 1.4.0 pushed: notes that terms arrived, one word rule an
// agent suggested in two sessions, and an edit of the voice suggested twice.
type askedWorkspace struct {
	srv                *Server
	owner, writer      string
	words, edits, puts []string
	// clock is when the last pushed operation was recorded.
	clock time.Time
}

func newAskedWorkspace(t *testing.T) *askedWorkspace {
	t.Helper()
	srv, owner := newTestServer(t)
	cs := withPostgresTerms(t, srv)
	vs, err := bvoice.NewPostgresVoiceStore(cs.DB())
	require.NoError(t, err)
	srv.VoiceStore = vs
	boundProject(t, cs, "p-asked", askedKey)
	boundProject(t, cs, "p-other", askedOtherKey)
	w := &askedWorkspace{srv: srv, owner: owner, clock: time.Now().Add(-time.Hour), writer: addWorkspaceMember(t, srv, askedWriter, "writer@example.com", platauth.RoleMember)}

	rec := memoryReq(t, srv, http.MethodPost, "/api/v1/test/voice-profiles", owner, `{"name":"Docs","tone":{"formality":"neutral"}}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	arrived := contextop.Record{
		Actor: optypes.Actor{Kind: optypes.ActorTool, Name: "acme-hq"}, Kind: contextop.KindObserve,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "terminology from acme-hq: 67 concepts in the project's terms store"},
	}
	word := func(session string) contextop.Record {
		return contextop.Record{
			Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude", Session: session}, Kind: contextop.KindObserve,
			Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: "utilise", Replacement: "use"}},
		}
	}
	pushed := []workspace.Op{w.op(t, arrived), w.op(t, arrived)}
	for _, session := range []string{"s1", "s2"} {
		op := w.op(t, word(session))
		w.words = append(w.words, op.ID)
		pushed = append(pushed, op)
	}
	for range 2 {
		put, edit := w.voiceEdit(t, voiceOf("neutral"), voiceOf("formal"))
		w.puts, w.edits = append(w.puts, put.ID), append(w.edits, edit.ID)
		pushed = append(pushed, put, edit)
	}
	w.push(t, "p-asked", askedKey, pushed)
	return w
}

func voiceOf(formality string) *coreprofile.VoiceProfile {
	return &coreprofile.VoiceProfile{ID: "docs", Name: "Docs", Tone: coreprofile.ToneProfile{Formality: formality}}
}

// op is the operation that records r, each a second after the one before.
func (w *askedWorkspace) op(t *testing.T, r contextop.Record) workspace.Op {
	t.Helper()
	w.clock = w.clock.Add(time.Second)
	r.Project, r.At = askedKey, w.clock
	var log editLog
	_, err := contextop.NewLedger(&log, contextop.AdmissionDecides).Append(t.Context(), r)
	require.NoError(t, err)
	log.op.At, log.op.ID = w.clock, workspace.NewOpID(w.clock, "")
	return log.op
}

// voiceEdit is a write of the voice and the edit that records it, under the id
// an older server had for the voice.
func (w *askedWorkspace) voiceEdit(t *testing.T, before, after *coreprofile.VoiceProfile) (put, edit workspace.Op) {
	t.Helper()
	was, is := *before, *after
	was.ID, is.ID = "maMbvyCG", "maMbvyCG"
	change, err := contextop.NewVoiceEdit(&was, &is)
	require.NoError(t, err)
	w.clock = w.clock.Add(time.Second)
	put, err = projector.VoiceWrite(askedKey, w.clock, projector.Origin{}, []*coreprofile.VoiceProfile{after}, nil)
	require.NoError(t, err)
	put.ID = workspace.NewOpID(w.clock, "")
	return put, w.op(t, contextop.Record{
		Actor: optypes.Actor{Kind: optypes.ActorTool, Name: "Nightly sync"}, Kind: contextop.KindEdit, Voice: change,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "voice profile maMbvyCG edited"},
	})
}

// push stores operations in a project's log as a push of the writer's.
func (w *askedWorkspace) push(t *testing.T, project string, key workspace.ProjectKey, ops []workspace.Op) {
	t.Helper()
	ctx := t.Context()
	ops = slices.Clone(ops)
	for i := range ops {
		ops[i].Project = key
	}
	slices.SortFunc(ops, func(a, b workspace.Op) int { return strings.Compare(a.ID, b.ID) })
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	pr, err := w.srv.principals().OfPusher(ctx, "test-ws", project, platstore.Member(askedWriter))
	require.NoError(t, err)
	_, err = w.srv.admitContext(ctx, project, key, pr, admission.Batch{
		Ops: ops, Pushed: true,
		Objects: []platstore.ContextObject{{Name: workspace.SegmentName("kapiwr", ops[0].ID), Data: data}},
	})
	require.NoError(t, err)
	require.NoError(t, w.srv.materializeVoice(ctx, "test-ws"))
}

func (w *askedWorkspace) get(t *testing.T, path, token string, into any) {
	t.Helper()
	rec := memoryReq(t, w.srv, http.MethodGet, "/api/v1/test/"+path, token, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), into))
}

// questions are the questions about a project's log, as the owner reads them.
func (w *askedWorkspace) questions(t *testing.T, project string) screentypes.RulesDecideViewDTO {
	t.Helper()
	var out screentypes.RulesDecideViewDTO
	w.get(t, project+"/rules/main/decide", w.owner, &out)
	return out
}

func (w *askedWorkspace) about(t *testing.T, project, kind string) screentypes.RuleDecisionDTO {
	t.Helper()
	for _, d := range w.questions(t, project).Decisions {
		if (d.Kind == "voice") == (kind == "voice") {
			return d
		}
	}
	require.FailNow(t, "no question about the "+kind)
	return screentypes.RuleDecisionDTO{}
}

// answer answers a question as it is asked now.
func (w *askedWorkspace) answer(t *testing.T, token, id, answer string) (int, string) {
	t.Helper()
	revision := ""
	if voice := w.about(t, "p-asked", "voice").Voice; answer == ruleAnswerKeep && slices.Contains(w.edits, id) {
		revision = voice.Revision
	}
	return w.answerTo(t, token, id, answer, revision)
}

func (w *askedWorkspace) answerTo(t *testing.T, token, id, answer, revision string) (int, string) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"id": id, "answer": answer, "revision": revision})
	require.NoError(t, err)
	rec := memoryReq(t, w.srv, http.MethodPost, "/api/v1/test/p-asked/rules/main/decide", token, string(body))
	return rec.Code, rec.Body.String()
}

func (w *askedWorkspace) formality(t *testing.T) string {
	t.Helper()
	held, err := w.srv.voiceIn("test-ws").GetProfile(t.Context(), "docs")
	require.NoError(t, err)
	return held.Tone.Formality
}

// records are the folded log of a project, by id.
func (w *askedWorkspace) records(t *testing.T, project string) map[string]contextop.Record {
	t.Helper()
	ledger, err := w.srv.ContextLedger(t.Context(), project, LedgerMember{})
	require.NoError(t, err)
	records, err := ledger.Records(t.Context(), contextop.Filter{})
	require.NoError(t, err)
	out := map[string]contextop.Record{}
	for _, r := range records {
		out[r.ID] = r
	}
	return out
}

// Six suggestions on the log are two questions, in words a person can answer,
// and every number says two.
func TestSuggestions_ALogOfAnOlderRelease(t *testing.T) {
	w := newAskedWorkspace(t)
	view := w.questions(t, "p-asked")
	require.Len(t, view.Decisions, 2)
	assert.Equal(t, 2, view.Suggested)

	word, voice := w.about(t, "p-asked", "word"), w.about(t, "p-asked", "voice")
	assert.Equal(t, w.words[0], word.ID)
	assert.Equal(t, 2, word.Times)
	assert.NotEmpty(t, word.LastAt)
	assert.Equal(t, w.edits[0], voice.ID)
	assert.Equal(t, 2, voice.Times)
	assert.Equal(t, `Accept this change to the voice "Docs"?`, voice.Question)
	require.NotNil(t, voice.Voice)
	assert.Equal(t, []screentypes.VoiceChangeDTO{{Field: "tone.formality", From: "neutral", To: "formal"}}, voice.Voice.Changes)

	var counted contextQueue
	w.get(t, "context/queue", w.owner, &counted)
	waiting := map[string]int{}
	for _, p := range counted.Projects {
		waiting[p.ProjectID] = p.Waiting
	}
	assert.Equal(t, 2, waiting["p-asked"], "the number beside the project")

	var overview screentypes.OverviewSummaryDTO
	w.get(t, "p-asked/map/main", w.owner, &overview)
	assert.Equal(t, 2, overview.Suggested, "the Overview")

	var queue queueResponse
	w.get(t, "review/queue?kind=suggestion&project=p-asked", w.owner, &queue)
	require.Len(t, queue.Entries, 2, "the review queue")
	for _, e := range queue.Entries {
		assert.NotContains(t, e.Line, "maMbvyCG")
		assert.NotContains(t, e.Line, "67 concepts")
	}
	w.get(t, "review/queue?kind=suggestion&project=p-asked", w.writer, &queue)
	for _, e := range queue.Entries {
		assert.NotContains(t, e.Line, "voice", "a member who may not change the voice is not asked")
	}

	var deck contextDeckResponse
	w.get(t, "p-asked/context/deck", w.owner, &deck)
	var cards []string
	for _, c := range deck.Cards {
		if c.Item.Kind == contextop.ItemOp {
			cards = append(cards, c.Item.ID)
		}
	}
	assert.Equal(t, []string{w.words[0]}, cards, "the deck deals the word once and no edit of a voice")
}

// Accepting a suggested edit changes the voice, and settles the suggestion in
// every project whose log holds it.
func TestVoiceAnswer_AcceptChangesTheVoice(t *testing.T) {
	w := newAskedWorkspace(t)
	put, edit := w.voiceEdit(t, voiceOf("neutral"), voiceOf("formal"))
	w.push(t, "p-asked", askedKey, []workspace.Op{put, edit})
	w.push(t, "p-other", askedOtherKey, []workspace.Op{put, edit})
	require.Equal(t, "neutral", w.formality(t))
	require.Equal(t, 3, w.about(t, "p-asked", "voice").Times)

	code, body := w.answer(t, w.owner, w.edits[0], ruleAnswerKeep)
	require.Equal(t, http.StatusOK, code, body)

	assert.Equal(t, "formal", w.formality(t))
	require.Len(t, w.questions(t, "p-asked").Decisions, 1, "the word is left")
	assert.Empty(t, w.questions(t, "p-other").Decisions)
	for _, project := range []string{"p-asked", "p-other"} {
		var writes VoiceSuggestionsResponse
		w.get(t, project+"/voice/suggestions", w.owner, &writes)
		assert.Empty(t, writes.Suggestions, "no suggested write waits in %s", project)
	}
	assert.Zero(t, w.questions(t, "p-asked").Rules, "an edit of a voice is no rule")
}

// A project whose log does not hold the suggestion records the write it makes,
// so its checkouts are given the voice and its history says who changed it.
func TestVoiceAnswer_AProjectWithoutTheSuggestionRecordsTheEdit(t *testing.T) {
	w := newAskedWorkspace(t)
	before := w.records(t, "p-other")
	code, body := w.answer(t, w.owner, w.edits[0], ruleAnswerKeep)
	require.Equal(t, http.StatusOK, code, body)

	var added []contextop.Record
	for id, r := range w.records(t, "p-other") {
		if _, ok := before[id]; !ok {
			added = append(added, r)
		}
	}
	require.Len(t, added, 1)
	require.NotNil(t, added[0].Voice)
	assert.True(t, added[0].Established)
	assert.Equal(t, []contextop.VoiceChange{{Field: "tone.formality", From: "neutral", To: "formal"}}, added[0].Voice.Changes)

	log, key, err := w.srv.ProjectLog(t.Context(), "p-other")
	require.NoError(t, err)
	fold, err := projector.FoldVoice(t.Context(), log, key, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, "formal", fold.Profiles["docs"].Tone.Formality)
}

// Setting it aside leaves the voice as it is and asks nothing again.
func TestVoiceAnswer_Drop(t *testing.T) {
	w := newAskedWorkspace(t)
	code, body := w.answer(t, w.owner, w.edits[1], ruleAnswerDrop)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "neutral", w.formality(t))
	assert.Len(t, w.questions(t, "p-asked").Decisions, 1)
	records := w.records(t, "p-asked")
	for _, id := range w.edits {
		assert.Equal(t, optypes.StatusDropped, records[id].Status)
	}
}

// The answer of a member who may not change the voice stands as a suggestion,
// whole: the voice stays, and the question names who answered.
func TestVoiceAnswer_OfAMemberWhoMayNotChangeTheVoice(t *testing.T) {
	w := newAskedWorkspace(t)
	code, body := w.answer(t, w.writer, w.edits[0], ruleAnswerKeep)
	require.Less(t, code, 300, body)
	assert.Equal(t, "neutral", w.formality(t))
	q := w.about(t, "p-asked", "voice")
	assert.Equal(t, w.edits[0], q.ID)
	assert.Equal(t, 2, q.Times)

	// The answer of a member who may change it decides the question.
	code, body = w.answer(t, w.owner, w.edits[0], ruleAnswerKeep)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "formal", w.formality(t))
	assert.Len(t, w.questions(t, "p-asked").Decisions, 1)
}

// A person accepts the change they were shown. When the voice has moved, or
// one more record joined the question, they are asked again.
func TestVoiceAnswer_TakesTheRevisionShown(t *testing.T) {
	w := newAskedWorkspace(t)
	shown := w.about(t, "p-asked", "voice").Voice.Revision
	require.NotEmpty(t, shown)
	refused := func(revision string) {
		t.Helper()
		was := w.formality(t)
		code, body := w.answerTo(t, w.owner, w.edits[0], ruleAnswerKeep, revision)
		assert.Equal(t, http.StatusConflict, code)
		assert.Contains(t, body, "the question changed, read it again")
		assert.Equal(t, was, w.formality(t))
	}
	refused("")

	var now coreprofile.VoiceProfile
	w.get(t, "voice-profiles/docs", w.owner, &now)
	casual, err := voiceSave(now, `{"name":"Docs","tone":{"formality":"casual"}}`)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, do(t, w.srv, http.MethodPatch, "/api/v1/test/voice-profiles/docs", w.owner, casual))
	moved := w.about(t, "p-asked", "voice").Voice
	require.Equal(t, []screentypes.VoiceChangeDTO{{Field: "tone.formality", From: "casual", To: "formal"}}, moved.Changes)
	refused(shown)

	put, edit := w.voiceEdit(t, voiceOf("neutral"), voiceOf("formal"))
	w.push(t, "p-asked", askedKey, []workspace.Op{put, edit})
	refused(moved.Revision)

	code, body := w.answerTo(t, w.owner, w.edits[0], ruleAnswerKeep, w.about(t, "p-asked", "voice").Voice.Revision)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "formal", w.formality(t))
}

// A question lists every field that changes, and each value whole. The record
// of the edit keeps fewer and shorter ones.
func TestVoiceAnswer_ShowsAllOfTheChange(t *testing.T) {
	w := newAskedWorkspace(t)
	code, body := w.answer(t, w.owner, w.edits[0], ruleAnswerDrop)
	require.Equal(t, http.StatusOK, code, body)

	wide := voiceOf("neutral")
	wide.Description = strings.Repeat("Say what it does. ", 40) + "And never apologize."
	for i := range 45 {
		wide.Constraints = append(wide.Constraints, coreprofile.Constraint{
			ID: fmt.Sprintf("c%02d", i), Version: 1, Source: "team", Kind: "guidance", Statement: fmt.Sprintf("Statement %d.", i),
		})
	}
	put, edit := w.voiceEdit(t, voiceOf("neutral"), wide)
	w.push(t, "p-asked", askedKey, []workspace.Op{put, edit})
	require.NotZero(t, w.records(t, "p-asked")[edit.ID].Voice.Omitted)

	q := w.about(t, "p-asked", "voice").Voice
	assert.Zero(t, q.Omitted)
	to := map[string]string{}
	for _, c := range q.Changes {
		to[c.Field] = c.To
	}
	assert.Equal(t, wide.Description, to["description"])
	assert.Equal(t, "Statement 44.", to["constraints[c44].statement"])

	code, body = w.answerTo(t, w.owner, edit.ID, ruleAnswerKeep, q.Revision)
	require.Equal(t, http.StatusOK, code, body)
	held, err := w.srv.voiceIn("test-ws").GetProfile(t.Context(), "docs")
	require.NoError(t, err)
	assert.Equal(t, wide.Description, held.Description)
	assert.Len(t, held.Constraints, 45)
}

// The one who pushes an operation chooses its id. Another suggestion under the
// same id in another project is not the one that was accepted.
func TestVoiceAnswer_AnotherSuggestionUnderTheSameID(t *testing.T) {
	w := newAskedWorkspace(t)
	put, edit := w.voiceEdit(t, voiceOf("neutral"), voiceOf("casual"))
	put.ID, edit.ID = w.puts[0], w.edits[0]
	w.push(t, "p-other", askedOtherKey, []workspace.Op{put, edit})

	code, body := w.answer(t, w.owner, w.edits[0], ruleAnswerKeep)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "formal", w.formality(t))

	records := w.records(t, "p-other")
	assert.Equal(t, optypes.StatusSuggested, records[edit.ID].Status)
	var made []contextop.Record
	for _, r := range records {
		if r.VoiceWrite() && r.Established && strings.HasPrefix(r.Note, "accepted in") {
			made = append(made, r)
		}
	}
	require.Len(t, made, 1, "the project records the edit")
	assert.Equal(t, "formal", made[0].Voice.Changes[0].To)
	q := w.about(t, "p-other", "voice")
	assert.Equal(t, edit.ID, q.ID)
	assert.Equal(t, []screentypes.VoiceChangeDTO{{Field: "tone.formality", From: "formal", To: "casual"}}, q.Voice.Changes)
	var writes VoiceSuggestionsResponse
	w.get(t, "p-other/voice/suggestions", w.owner, &writes)
	require.Len(t, writes.Suggestions, 1)
	assert.Equal(t, put.ID, writes.Suggestions[0].ID)
}

// A member of one project reads the voices that project follows. Of any other
// voice they are shown what the suggestion says, the same whether or not the
// workspace has such a voice.
func TestVoiceQuestion_AsAMemberOfOneProject(t *testing.T) {
	w := newAskedWorkspace(t)
	ctx := t.Context()
	require.Equal(t, http.StatusCreated, do(t, w.srv, http.MethodPost, "/api/v1/test/voice-profiles", w.owner, `{"name":"Legal","tone":{"formality":"strict"}}`))
	w.clock = time.Now()
	for _, name := range []string{"Legal", "Ghost"} {
		before, after := voiceOf("neutral"), voiceOf("formal")
		before.ID, before.Name = coreprofile.Slug(name), name
		after.ID, after.Name = before.ID, name
		change, err := contextop.NewVoiceEdit(before, after)
		require.NoError(t, err)
		put, err := projector.VoiceWrite(askedKey, w.clock, projector.Origin{}, []*coreprofile.VoiceProfile{after}, nil)
		require.NoError(t, err)
		put.ID = workspace.NewOpID(w.clock, "")
		edit := w.op(t, contextop.Record{
			Actor: optypes.Actor{Kind: optypes.ActorTool, Name: "Nightly sync"}, Kind: contextop.KindEdit, Voice: change,
			Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "voice profile edited"},
		})
		w.push(t, "p-asked", askedKey, []workspace.Op{put, edit})
	}
	require.NoError(t, w.srv.AuthStore.SeedDefaultRoleTemplates(ctx, "test-ws"))
	require.NoError(t, w.srv.AuthStore.SetWorkspaceRoleOverride(ctx, "test-ws", platauth.RoleViewer, 0))
	member := addWorkspaceMember(t, w.srv, "one-project", "one@example.com", platauth.RoleViewer)
	require.NoError(t, w.srv.AuthStore.AddProjectMember(ctx, &platauth.ProjectMembership{
		ProjectID: "p-asked", UserID: "one-project", RoleID: roleIDNamed(t, w.srv, "test-ws", "project-admin"), WorkspaceID: "test-ws",
	}))
	require.Equal(t, http.StatusForbidden, do(t, w.srv, http.MethodGet, "/api/v1/test/voice-profiles", member, ""))

	// asked is the question about a voice as a caller reads it, its name taken
	// out.
	asked := func(token, name string) screentypes.RuleDecisionDTO {
		t.Helper()
		var view screentypes.RulesDecideViewDTO
		w.get(t, "p-asked/rules/main/decide", token, &view)
		for _, d := range view.Decisions {
			if d.Voice == nil || d.Voice.Name != name {
				continue
			}
			raw, err := json.Marshal(d)
			require.NoError(t, err)
			var out screentypes.RuleDecisionDTO
			require.NoError(t, json.Unmarshal([]byte(strings.ReplaceAll(string(raw), name, "X")), &out))
			out.ID, out.Short, out.Voice.Revision = "", "", ""
			return out
		}
		require.FailNow(t, "no question about "+name)
		return screentypes.RuleDecisionDTO{}
	}

	assert.Equal(t, []screentypes.VoiceChangeDTO{{Field: "tone.formality", From: "strict", To: "formal"}}, asked(w.owner, "Legal").Voice.Changes)
	assert.True(t, asked(w.owner, "Ghost").Voice.Missing)

	legal := asked(member, "Legal")
	assert.Equal(t, asked(member, "Ghost"), legal)
	assert.Equal(t, []screentypes.VoiceChangeDTO{{Field: "tone.formality", To: "formal"}}, legal.Voice.Changes)
	assert.NotEmpty(t, legal.Voice.Refused)
	assert.Empty(t, asked(member, "Docs").Voice.Changes[0].From, "the project does not follow it")

	// The review queue lists what a member may decide, and a change to a voice
	// is decided in the workspace.
	var queue queueResponse
	w.get(t, "review/queue?kind=suggestion&project=p-asked", member, &queue)
	require.Len(t, queue.Entries, 1)
	assert.Equal(t, w.words[0], queue.Entries[0].ID)

	require.Equal(t, http.StatusOK, do(t, w.srv, http.MethodPut, "/api/v1/test/p-asked", w.owner, `{"properties":{"voice_profile_id":"docs"}}`))
	docs := asked(member, "Docs")
	assert.Equal(t, []screentypes.VoiceChangeDTO{{Field: "tone.formality", From: "neutral", To: "formal"}}, docs.Voice.Changes)
	assert.Empty(t, docs.Voice.Refused)
}

// An edit that came without its full text is shown with why it cannot be
// accepted.
func TestVoiceAnswer_AnEditWithoutItsWrite(t *testing.T) {
	w := newAskedWorkspace(t)
	require.Equal(t, http.StatusNoContent, do(t, w.srv, http.MethodPost, "/api/v1/test/p-asked/voice/suggestions/"+w.puts[0]+"/drop", w.owner, ""))
	_, edit := w.voiceEdit(t, voiceOf("neutral"), voiceOf("casual"))
	w.push(t, "p-asked", askedKey, []workspace.Op{edit})

	q := w.about(t, "p-asked", "voice")
	require.NotNil(t, q.Voice)
	assert.NotEmpty(t, q.Voice.Refused)
	code, body := w.answer(t, w.owner, q.ID, ruleAnswerKeep)
	assert.Equal(t, http.StatusConflict, code)
	assert.Contains(t, body, "without the full text")
	assert.Equal(t, "neutral", w.formality(t))
	code, body = w.answer(t, w.owner, q.ID, ruleAnswerDrop)
	assert.Equal(t, http.StatusOK, code, body)
}

// A suggested voice that nobody can read is left out of the questions, and the
// others are still asked.
func TestVoiceSuggestions_OneThatCannotBeRead(t *testing.T) {
	w := newAskedWorkspace(t)
	cs, _ := postgresContentStore(w.srv.ContentStore)
	now := time.Now()
	op := workspace.Op{
		ID: workspace.NewOpID(now, ""), Project: askedKey, Kind: projector.KindVoice, At: now,
		Payload: fmt.Appendf(nil, `{"origin":{"by":"apply"},"blob":%q}`, workspace.BlobAddress([]byte("nobody holds this"))),
	}
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	require.NoError(t, err)
	held, err := admission.VerdictSegment(askedKey, op.ID, []string{op.ID}, nil, "")
	require.NoError(t, err)
	require.NoError(t, cs.PutContextObjects(t.Context(), "p-asked", platstore.Member(askedWriter), []platstore.ContextObject{{Name: workspace.SegmentName("kapiwr", op.ID), Data: data}}))
	require.NoError(t, cs.PutContextObjects(t.Context(), "p-asked", platstore.ServerPusher(), []platstore.ContextObject{held}))

	writes, err := w.srv.suggestedVoiceWrites(t.Context(), "p-asked", askedKey)
	require.NoError(t, err)
	assert.Len(t, writes, 2)
	require.NotNil(t, w.about(t, "p-asked", "voice").Voice)
}

// Deciding the write itself answers the question about it.
func TestVoiceSuggestions_KeepAnswersTheQuestion(t *testing.T) {
	w := newAskedWorkspace(t)
	var listed VoiceSuggestionsResponse
	w.get(t, "p-asked/voice/suggestions", w.owner, &listed)
	require.Len(t, listed.Suggestions, 2)
	require.NotNil(t, listed.Suggestions[1].Voice)
	keep := "/api/v1/test/p-asked/voice/suggestions/" + w.puts[1] + "/keep"
	assert.Equal(t, http.StatusConflict, do(t, w.srv, http.MethodPost, keep, w.owner, ""))
	assert.Equal(t, http.StatusConflict, do(t, w.srv, http.MethodPost, keep, w.owner, `{"revision":"another"}`))
	assert.Equal(t, "neutral", w.formality(t))
	require.Equal(t, http.StatusNoContent, do(t, w.srv, http.MethodPost, keep, w.owner, `{"revision":"`+listed.Suggestions[1].Voice.Revision+`"}`))
	assert.Equal(t, "formal", w.formality(t))
	assert.Len(t, w.questions(t, "p-asked").Decisions, 1)
}

// One answer settles a word rule however often it was suggested, from the
// question and from the deck.
func TestSuggestions_OneAnswerForWhatWasSaidTwice(t *testing.T) {
	for _, tt := range []struct {
		name, answer  string
		deck          bool
		first, second optypes.Status
	}{
		{name: "keep", answer: ruleAnswerKeep, first: optypes.StatusEstablished, second: optypes.StatusDropped},
		{name: "drop", answer: ruleAnswerDrop, first: optypes.StatusDropped, second: optypes.StatusDropped},
		{name: "keep in the deck", answer: deckActionKeep, deck: true, first: optypes.StatusEstablished, second: optypes.StatusDropped},
		{name: "reject in the deck", answer: deckActionReject, deck: true, first: optypes.StatusDropped, second: optypes.StatusDropped},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newAskedWorkspace(t)
			if tt.deck {
				body, err := json.Marshal(map[string]any{"item": contextop.ItemRef{Kind: contextop.ItemOp, ID: w.words[0]}, "revision": w.words[0], "action": tt.answer})
				require.NoError(t, err)
				rec := memoryReq(t, w.srv, http.MethodPost, "/api/v1/test/p-asked/context/deck/decide", w.owner, string(body))
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			} else {
				code, body := w.answer(t, w.owner, w.words[1], tt.answer)
				require.Equal(t, http.StatusOK, code, body)
			}
			records := w.records(t, "p-asked")
			assert.Equal(t, tt.first, records[w.words[0]].Status)
			assert.Equal(t, tt.second, records[w.words[1]].Status)
			view := w.questions(t, "p-asked")
			require.Len(t, view.Decisions, 1)
			assert.Equal(t, "voice", view.Decisions[0].Kind)
		})
	}
}

// A colleague's keep that waits for approval counts for the suggestion,
// whichever of its records it names, and the approval settles all of them.
func TestSuggestions_AKeepThatWaitsOnALaterRecord(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	person := payloadActor(pManager)
	d, first := recordRule(t, f.KeyA, person, "mx-twice")
	ledger := contextop.NewLedger(d.ws, nil)
	again, err := ledger.Append(t.Context(), contextop.Record{Project: f.KeyA, Actor: first.Actor, Kind: contextop.KindObserve, Subject: first.Subject})
	require.NoError(t, err)
	_, err = ledger.Append(t.Context(), contextop.Record{
		Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorPerson, Name: person}, Kind: contextop.KindKeep, Target: again.ID,
	})
	require.NoError(t, err)
	accepted, raw := env.pushOps(t, pManager, f, f.A, pushedWriter(pManager), desktopOps(t, d, f.KeyA)...)
	require.True(t, accepted, raw)

	q, asked := questionOn(t, env, f, pAdmin, first.ID)
	require.True(t, asked)
	assert.Equal(t, 2, q.Times)
	assert.Len(t, q.ProposedBy, 1, "the question names who kept it")

	card := deckCardWhere(t, deckAs(t, env, f, pAdmin), func(c contextDeckCard) bool { return c.Item.ID == first.ID })
	require.NotNil(t, card.Approval, "the card approves the keep that waits")
	status, body := keepAs(t, env, f, pAdmin, card)
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, again.ID))
	_, asked = questionOn(t, env, f, pAdmin, first.ID)
	assert.False(t, asked, "the rule is in force, so the first record asks nothing")
}
