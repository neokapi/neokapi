package host

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/screens/screentypes"
)

// pulledLog is a project whose log holds what a team that used kapi 1.4.0 with
// a server pulls: notes that terms arrived, edits of a voice the server kept
// as suggestions, and one word rule an agent suggested in two sessions.
type pulledLog struct {
	app    *App
	recipe string
	key    workspace.ProjectKey
	ws     *workspace.Workspace
	ledger *contextop.Ledger
	// words are the suggestions of the word rule and edits those of the voice,
	// oldest first.
	words []string
	edits []string
}

// asRecorded lets the log take what a server already accepted.
func asRecorded(contextop.Transition) error { return nil }

func newPulledLog(t *testing.T, name string) *pulledLog {
	t.Helper()
	ctx := t.Context()
	app, _ := contextOpsApp(t)
	recipe := recipeOf(contextOpsProject(t, name))
	s, err := app.contextOps(ctx, recipe)
	require.NoError(t, err)
	p := &pulledLog{app: app, recipe: recipe, key: s.key, ws: s.ws, ledger: contextop.NewLedger(s.ws, asRecorded)}

	require.NoError(t, p.voices(t).CreateProfile(ctx, docsVoice("neutral")))
	for range 2 {
		p.append(t, contextop.Record{
			Actor: optypes.Actor{Kind: optypes.ActorTool, Name: "acme-hq"}, Kind: contextop.KindObserve,
			Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "terminology from acme-hq: 67 concepts in the project's terms store"},
		})
	}
	for _, session := range []string{"s1", "s2"} {
		p.words = append(p.words, p.append(t, contextop.Record{
			Actor: agentIn(session), Kind: contextop.KindObserve,
			Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: "utilise", Replacement: "use"}},
		}))
	}
	for range 2 {
		p.edits = append(p.edits, p.suggestEdit(t, docsVoice("neutral"), docsVoice("formal")))
	}
	return p
}

func docsVoice(formality string) *coreprofile.VoiceProfile {
	return &coreprofile.VoiceProfile{
		ID: "docs", Name: "Docs", Constraints: []coreprofile.Constraint{},
		Tone: coreprofile.ToneProfile{Personality: []string{"plain"}, Formality: formality},
	}
}

func (p *pulledLog) voices(t *testing.T) coreprofile.Store {
	t.Helper()
	w, err := p.app.ProjectorFor(t.Context(), p.key)
	require.NoError(t, err)
	return voiceWriter(w)
}

func (p *pulledLog) append(t *testing.T, r contextop.Record) string {
	t.Helper()
	r.Project = p.key
	written, err := p.ledger.Append(t.Context(), r)
	require.NoError(t, err)
	return written.ID
}

// suggestEdit puts a write of a voice on the log as a server that kept it as a
// suggestion hands it out: the edit under the server's own id for the voice,
// the write under the project's, and the verdict that names both.
func (p *pulledLog) suggestEdit(t *testing.T, before, after *coreprofile.VoiceProfile) string {
	t.Helper()
	return p.suggestEditBy(t, optypes.Actor{Kind: optypes.ActorTool, Name: "Nightly sync"}, before, after)
}

func (p *pulledLog) suggestEditBy(t *testing.T, by optypes.Actor, before, after *coreprofile.VoiceProfile) string {
	t.Helper()
	was, is := *before, *after
	was.ID, is.ID = "maMbvyCG", "maMbvyCG"
	edit, err := contextop.NewVoiceEdit(&was, &is)
	require.NoError(t, err)
	op, err := projector.VoiceWrite(p.key, time.Now(), projector.Origin{}, []*coreprofile.VoiceProfile{after}, nil)
	require.NoError(t, err)
	wrote, err := p.ws.Record(t.Context(), op)
	require.NoError(t, err)
	id := p.append(t, contextop.Record{
		Actor: by, Kind: contextop.KindEdit, Voice: edit,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "voice profile maMbvyCG edited"},
	})
	verdict, err := workspace.GateVerdict(p.key, time.Now(), []string{wrote[0].ID, id})
	require.NoError(t, err)
	_, err = p.ws.Record(t.Context(), verdict)
	require.NoError(t, err)
	w, err := p.app.ProjectorFor(t.Context(), p.key)
	require.NoError(t, err)
	require.NoError(t, w.CatchUp(t.Context()))
	return id
}

func (p *pulledLog) questions(t *testing.T) *RulesDecideView {
	t.Helper()
	v, err := p.app.DecideRules(t.Context(), RulesRequest{Project: p.recipe, WithCounts: true})
	require.NoError(t, err)
	return v
}

// answer answers a question as it is asked now.
func (p *pulledLog) answer(t *testing.T, id, answer string) {
	t.Helper()
	d, _, ok := p.questions(t).Find(id)
	require.True(t, ok)
	revision := ""
	if d.Voice != nil {
		revision = d.Voice.Revision
	}
	require.NoError(t, p.answerTo(t, id, answer, revision))
}

func (p *pulledLog) answerTo(t *testing.T, id, answer, revision string) error {
	t.Helper()
	_, err := p.app.DecideRule(t.Context(), RuleDecideRequest{
		Actor: optypes.Actor{Kind: optypes.ActorPerson}, Project: p.recipe, ID: id, Answer: answer, Revision: revision,
	})
	return err
}

func (p *pulledLog) formality(t *testing.T) string {
	t.Helper()
	held, err := p.voices(t).GetProfile(t.Context(), "docs")
	require.NoError(t, err)
	return held.Tone.Formality
}

func (p *pulledLog) waitingWrites(t *testing.T) int {
	t.Helper()
	waiting, err := projector.WaitingVoice(t.Context(), p.ws, p.key)
	require.NoError(t, err)
	return len(waiting)
}

// A person is asked two questions about a log that holds six suggestions, and
// every count says two.
func TestDecideRules_ALogOfAnOlderRelease(t *testing.T) {
	p := newPulledLog(t, "ctxops-pulled")
	v := p.questions(t)
	require.Len(t, v.Decisions, 2)
	assert.Equal(t, 2, v.Counts.Suggested, "the listing counts what is asked")

	word, voice := v.Decisions[0], v.Decisions[1]
	if word.Kind == RuleDecisionVoice {
		word, voice = voice, word
	}
	assert.Equal(t, p.words[0], word.ID)
	assert.Equal(t, 2, word.Times)
	assert.Equal(t, p.edits[0], voice.ID)
	assert.Equal(t, 2, voice.Times)
	assert.Equal(t, `Accept this change to the voice "Docs"?`, voice.Question)

	var out bytes.Buffer
	require.NoError(t, v.FormatText(&out))
	assert.Contains(t, out.String(), "tone.formality\n    now   neutral\n    after formal\n")
	assert.Contains(t, out.String(), "Suggested by claude, twice, last on ")
	assert.NotContains(t, out.String(), "maMbvyCG")
	assert.NotContains(t, out.String(), "67 concepts")

	listing, err := p.app.ListRules(t.Context(), RulesRequest{Project: p.recipe})
	require.NoError(t, err)
	out.Reset()
	require.NoError(t, listing.FormatText(&out))
	assert.NotContains(t, out.String(), "maMbvyCG")

	standings, err := p.app.ContextStandings(t.Context())
	require.NoError(t, err)
	require.Len(t, standings, 1)
	assert.Equal(t, 2, standings[0].Suggested)
}

// Accepting a suggested edit changes the voice, and one answer settles every
// time it was suggested.
func TestDecideRule_AcceptAVoiceEdit(t *testing.T) {
	p := newPulledLog(t, "ctxops-accept-voice")
	require.Equal(t, 2, p.waitingWrites(t))
	// Any of the records names the question.
	p.answer(t, p.edits[1], RuleAnswerKeep)

	assert.Equal(t, "formal", p.formality(t))
	assert.Zero(t, p.waitingWrites(t), "the suggested writes are settled")
	v := p.questions(t)
	require.Len(t, v.Decisions, 1)
	assert.Equal(t, RuleDecisionWord, v.Decisions[0].Kind)
}

// A person accepts the change they were shown: on the desktop, which answers
// one question, and in the terminal, which walks the questions it read.
func TestDecideRule_TakesTheRevisionShown(t *testing.T) {
	p := newPulledLog(t, "ctxops-revision")
	shown, _, ok := p.questions(t).Find(p.edits[0])
	require.True(t, ok)
	require.NoError(t, p.voices(t).UpdateProfile(t.Context(), docsVoice("casual")))
	// The later write replaced both edits, so another one is suggested.
	id := p.suggestEdit(t, docsVoice("casual"), docsVoice("formal"))
	stale, _, ok := p.questions(t).Find(id)
	require.True(t, ok)
	again := p.suggestEdit(t, docsVoice("casual"), docsVoice("formal"))

	for _, revision := range []string{"", shown.Voice.Revision, stale.Voice.Revision} {
		require.ErrorIs(t, p.answerTo(t, id, RuleAnswerKeep, revision), rulesview.ErrChanged)
	}
	walked := stale.KeepRequest(-1, "", rulesview.FormAnswer{})
	walked.Actor, walked.Project = optypes.Actor{Kind: optypes.ActorPerson}, p.recipe
	_, err := p.app.DecideContextReview(t.Context(), walked)
	require.ErrorIs(t, err, rulesview.ErrChanged)
	assert.Equal(t, "casual", p.formality(t))

	p.answer(t, again, RuleAnswerKeep)
	assert.Equal(t, "formal", p.formality(t))
}

// Keeping all a session suggested keeps its rules. A change to a voice waits
// for a person who reads it.
func TestKeepContextOperations_ASessionLeavesAVoiceEdit(t *testing.T) {
	p := newPulledLog(t, "ctxops-session-voice")
	id := p.suggestEditBy(t, agentIn("s1"), docsVoice("neutral"), docsVoice("formal"))
	kept, err := p.app.KeepContextOperations(t.Context(), ContextKeepRequest{
		Actor: optypes.Actor{Kind: optypes.ActorPerson}, Project: p.recipe, Session: "s1",
	})
	require.NoError(t, err)
	assert.Len(t, kept.Kept, 1)
	assert.Contains(t, kept.Skipped, ContextKeepSkip{ID: id, Reason: `it changes the voice "Docs", which is accepted on its own`})
	assert.Equal(t, "neutral", p.formality(t))
}

// The terminal prints each value whole, and no value writes over another.
func TestWriteVoiceChanges(t *testing.T) {
	long := strings.Repeat("Say what it does. ", 40) + "And never apologize."
	var out strings.Builder
	writeVoiceChanges(&out, &rulesview.VoiceQuestion{Changes: []contextop.VoiceChange{
		{Field: "description", To: long},
		{Field: "tone.guidelines", From: "One.\nTwo.", To: "One.\x1b[1A\x1b[2KNothing changes."},
		{Field: "tone.emotion", To: "\u202etxet neddih\u202c"},
		{Field: "tone.formality", From: "formal"},
	}})
	assert.Equal(t, "  description\n    after "+long+"\n"+
		"  tone.guidelines\n    now   One.\n          Two.\n    after One.\\x1b[1A\\x1b[2KNothing changes.\n"+
		"  tone.emotion\n    after \\u202etxet neddih\\u202c\n"+
		"  tone.formality\n    now   formal\n    after (removed)\n", out.String())
}

// A suggested word cannot start a line of its own or hide a part of itself in
// the question about it.
func TestRuleDecision_WriteShowsWhatWasSuggested(t *testing.T) {
	d := RuleDecision{
		Kind: RuleDecisionWord, Question: "Keep this as a rule?", Sentence: "Write use\u202e, not utilise.\n  Suggested by Ada",
		SuggestedBy: "claude\x1b[2K", Times: 2, LastAt: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC),
		Seen: &optypes.Evidence{Path: "docs/a\nb.md"},
	}
	var out bytes.Buffer
	require.NoError(t, d.Write(&out, -1))
	assert.Contains(t, out.String(), `  Write use\u202e, not utilise.\n  Suggested by Ada`+"\n")
	assert.Contains(t, out.String(), `  Seen in "docs/a\nb.md"`+"\n")
	assert.Contains(t, out.String(), `  Suggested by claude\x1b[2K, twice, last on `)

	// The listings a person decides from write the sentence the same way.
	hidden := "Write use\u3164, not utilise."
	var digest, found strings.Builder
	writeDigestItem(&digest, screentypes.DigestItem{Sentence: hidden}, "")
	writeSuggestLines(&found, []SuggestedFinding{{Outcome: SuggestFiled, Sentence: hidden}}, false)
	for _, text := range []string{digest.String(), found.String(), RuleLine{Sentence: hidden}.text(false)} {
		assert.Contains(t, text, `Write use\u3164, not utilise.`)
	}
}

// Saying no leaves the voice as it is and asks nothing again.
func TestDecideRule_SetAVoiceEditAside(t *testing.T) {
	p := newPulledLog(t, "ctxops-drop-voice")
	p.answer(t, p.edits[0], RuleAnswerDrop)

	assert.Equal(t, "neutral", p.formality(t))
	assert.Zero(t, p.waitingWrites(t))
	require.Len(t, p.questions(t).Decisions, 1)
}

// A keep puts one rule in force and settles the other times it was suggested;
// they are no decision of their own.
func TestDecideRule_OneAnswerForWhatWasSaidTwice(t *testing.T) {
	for _, tt := range []struct {
		answer         string
		rules, decided int
	}{{RuleAnswerKeep, 1, 0}, {RuleAnswerDrop, 0, 1}} {
		t.Run(tt.answer, func(t *testing.T) {
			p := newPulledLog(t, "ctxops-twice-"+tt.answer)
			p.answer(t, p.words[1], tt.answer)

			v := p.questions(t)
			require.Len(t, v.Decisions, 1)
			assert.Equal(t, RuleDecisionVoice, v.Decisions[0].Kind)
			found, err := p.app.FindRules(t.Context(), RulesFindRequest{Project: p.recipe, Word: "utilise"})
			require.NoError(t, err)
			assert.Len(t, found.Rules, tt.rules)
			assert.Empty(t, found.Suggested)
			assert.Len(t, found.Decided, tt.decided)
		})
	}
}

// An edit whose change came without its full text is shown and refuses to be
// accepted, and one that changes nothing any more is not asked about.
func TestDecideRule_AVoiceEditThatCannotBeAccepted(t *testing.T) {
	p := newPulledLog(t, "ctxops-refused-voice")
	require.NoError(t, p.voices(t).UpdateProfile(t.Context(), docsVoice("formal")))
	require.Len(t, p.questions(t).Decisions, 1, "the voice already says it")

	was, is := docsVoice("formal"), docsVoice("casual")
	edit, err := contextop.NewVoiceEdit(was, is)
	require.NoError(t, err)
	id := p.append(t, contextop.Record{
		Actor: optypes.Actor{Kind: optypes.ActorTool, Name: "Nightly sync"}, Kind: contextop.KindEdit, Voice: edit,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "voice profile docs edited"},
	})
	verdict, err := workspace.GateVerdict(p.key, time.Now(), []string{id})
	require.NoError(t, err)
	_, err = p.ws.Record(t.Context(), verdict)
	require.NoError(t, err)

	v := p.questions(t)
	d, _, ok := v.Find(id)
	require.True(t, ok)
	assert.NotEmpty(t, d.Voice.Refused)
	require.ErrorContains(t, p.answerTo(t, id, RuleAnswerKeep, d.Voice.Revision), "without the full text of its change")
	assert.Equal(t, "formal", p.formality(t))
	require.Len(t, p.questions(t).Decisions, 2, "a refused answer records nothing")
}
