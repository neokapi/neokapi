package rulesview

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/profile"
)

var sync = optypes.Actor{Kind: optypes.ActorTool, Name: "Nightly sync"}

func noteOf(text string) optypes.Subject {
	return optypes.Subject{Kind: optypes.SubjectNote, Text: text}
}

func voiceNamed(name, formality string) *profile.VoiceProfile {
	return &profile.VoiceProfile{
		ID: profile.Slug(name), Name: name, Constraints: []profile.Constraint{},
		Tone:  profile.ToneProfile{Personality: []string{"plain"}, Formality: formality},
		Style: profile.StyleRules{SentenceLength: "short"},
	}
}

// voiceEdit is a write of a voice as the log records it: what turned before
// into after. The text names the profile by its id, as every release writes
// it.
func voiceEdit(t *testing.T, id string, before, after *profile.VoiceProfile, hours int) contextop.Record {
	t.Helper()
	edit, err := contextop.NewVoiceEdit(before, after)
	require.NoError(t, err)
	r := suggested(id, noteOf("voice profile "+edit.Profile+" edited"), sync, hours)
	r.Kind, r.Voice, r.Evidence, r.Demoted = contextop.KindEdit, edit, nil, true
	return r
}

// inForce is a record a person made.
func inForce(r contextop.Record) contextop.Record {
	r.Status, r.Established, r.Demoted, r.Actor = optypes.StatusEstablished, true, false, you
	return r
}

// writes is the voice write that waits beside a suggested edit.
func writes(id string, hours int, put ...*profile.VoiceProfile) VoiceWrite {
	return VoiceWrite{ID: id, At: at(hours), Put: put}
}

func questionsIn(records []contextop.Record, voices Voices) []Decision {
	return Questions(BuildDigest(records, key, time.Time{}, now, nil, WaitingIn(records, key, voices)), records)
}

// One log as a team that used kapi 1.4.0 has it: notes that terms arrived,
// edits of a voice a tool proposed, and a suggestion an agent made again in
// each session. A person is asked about what they can decide, once.
func TestQuestions_ALogOfAnOlderRelease(t *testing.T) {
	arrived := func(id string, hours int) contextop.Record {
		r := suggested(id, noteOf("terminology from acme-hq: 67 concepts in the project's terms store"), sync, hours)
		r.Import = &contextop.ImportSource{Source: contextop.ImportTerms, Count: 67}
		return r
	}
	docsNow := voiceNamed("Docs", "neutral")
	formal := voiceNamed("Docs", "formal")
	again := suggested("w3", term("studio", "business"), claude, -1)
	again.Actor.Session = "s3"
	records := []contextop.Record{
		again,
		voiceEdit(t, "v2", docsNow, formal, -2),
		arrived("a2", -3),
		suggested("w2", term("studio", "business"), claude, -20),
		voiceEdit(t, "v1", docsNow, docsNow, -24),
		arrived("a1", -30),
		suggested("w1", term("studio", "business"), claude, -48),
	}
	got := questionsIn(records, Voices{Held: []*profile.VoiceProfile{docsNow}, Writes: []VoiceWrite{writes("vw2", -2, formal)}})
	require.Len(t, got, 2)

	word, voice := got[0], got[1]
	assert.Equal(t, DecisionWord, word.Kind)
	assert.Equal(t, "w1", word.ID, "a suggestion keeps the id it was first made under")
	assert.Equal(t, 3, word.Times)
	assert.Equal(t, at(-1), word.LastAt)

	assert.Equal(t, DecisionVoice, voice.Kind)
	assert.Equal(t, `Accept this change to the voice "Docs"?`, voice.Question)
	assert.Equal(t, `Edit the voice "Docs": tone`, voice.Sentence)
	assert.Equal(t, voice.Sentence, voice.Label())
	assert.Equal(t, []contextop.VoiceChange{{Field: "tone.formality", From: "neutral", To: "formal"}}, voice.Voice.Changes)
	assert.Zero(t, voice.Times)

	digest := BuildDigest(records, key, time.Time{}, now, nil, WaitingIn(records, key, Voices{Held: []*profile.VoiceProfile{docsNow}}))
	assert.Equal(t, len(got), digest.Numbers.Suggested)
	assert.Equal(t, len(got), digest.Numbers.New)
}

func TestWaitingIn_TheSameThingSaidTwice(t *testing.T) {
	guides := docs
	guides.Coordinates = map[string]string{"channel": "guides"}
	elsewhere := suggested("b", term("studio", "business"), claude, -2)
	elsewhere.Scope = guides
	reworded := suggested("b", term("studio", "business"), claude, -2)
	reworded.Subject.Text = "The team says studio."
	quoted := suggested("b", term("studio", "business"), claude, -2)
	bare := suggested("a", term("studio", "business"), claude, -4)
	bare.Evidence = nil

	tests := []struct {
		name    string
		records []contextop.Record
		want    int
	}{
		{"the same rule in another session", []contextop.Record{suggested("b", term("studio", "business"), claude, -2), suggested("a", term("studio", "business"), claude, -4)}, 1},
		{"the same rule with its wordings in another order", []contextop.Record{suggested("b", term("Kapi", "KAPI", "kAPI"), claude, -2), suggested("a", term("Kapi", "kAPI", "KAPI"), claude, -4)}, 1},
		{"the same rule with another remark", []contextop.Record{reworded, suggested("a", term("studio", "business"), claude, -4)}, 1},
		{"the same note", []contextop.Record{suggested("b", noteOf("Say you."), claude, -2), suggested("a", noteOf("Say you. "), claude, -4)}, 1},
		{"another author", []contextop.Record{suggested("b", term("studio", "business"), you, -2), suggested("a", term("studio", "business"), claude, -4)}, 2},
		{"another place", []contextop.Record{elsewhere, suggested("a", term("studio", "business"), claude, -4)}, 2},
		{"another rule", []contextop.Record{suggested("b", term("studio", "company"), claude, -2), suggested("a", term("studio", "business"), claude, -4)}, 2},
		{"a rule in force", []contextop.Record{suggested("b", term("studio", "business"), claude, -2), inForce(suggested("a", term("studio", "business"), you, -4))}, 0},
		{"a rule in force elsewhere", []contextop.Record{elsewhere, inForce(suggested("a", term("studio", "business"), claude, -4))}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			waiting := WaitingIn(tt.records, key, Voices{})
			assert.Equal(t, tt.want, waiting.Count())
			assert.Len(t, questionsIn(tt.records, Voices{}), tt.want)
		})
	}

	t.Run("any of the records names the question", func(t *testing.T) {
		waiting := WaitingIn([]contextop.Record{quoted, bare}, key, Voices{})
		assert.Equal(t, "a", waiting.ID("b"))
		assert.Equal(t, "a", waiting.ID("a"))
		assert.Equal(t, "other", waiting.ID("other"))
		assert.Equal(t, []string{"b"}, waiting.Others("b"))
		assert.True(t, waiting.Hides("b"))
		assert.False(t, waiting.Hides("a"))
	})
	t.Run("a later record's quote stands where the first gave none", func(t *testing.T) {
		got := questionsIn([]contextop.Record{quoted, bare}, Voices{})
		require.Len(t, got, 1)
		require.NotNil(t, got[0].Seen)
		assert.Equal(t, "docs/b.md", got[0].Seen.Path)
	})
}

// A side of a disagreement said twice is one side.
func TestQuestions_ASideSaidTwice(t *testing.T) {
	side := func(id string, s optypes.Subject, hours int, against ...string) contextop.Record {
		r := suggested(id, s, claude, hours)
		r.Status, r.ContestedBy = optypes.StatusContested, against
		return r
	}
	records := []contextop.Record{
		side("a2", term("sign in", "log in"), -1, "b1", "b2"),
		side("b2", term("sign on", "log in"), -2, "a1", "a2"),
		side("a1", term("sign in", "log in"), -3, "b1", "b2"),
		side("b1", term("sign on", "log in"), -4, "a1", "a2"),
	}
	got := questionsIn(records, Voices{})
	require.Len(t, got, 1)
	require.Len(t, got[0].Options, 2)
	assert.Equal(t, "a1", got[0].Options[0].ID)
	assert.Equal(t, "b1", got[0].Options[1].ID)
}

func TestQuestions_AVoiceEdit(t *testing.T) {
	neutral, formal, casual := voiceNamed("Docs", "neutral"), voiceNamed("Docs", "formal"), voiceNamed("Docs", "casual")
	oldID := func(p *profile.VoiceProfile) *profile.VoiceProfile {
		out := *p
		out.ID = "maMbvyCG"
		return &out
	}
	longer := voiceNamed("Docs", "formal")
	longer.Style.SentenceLength = "medium"
	renamed := voiceNamed("Product docs", "neutral")
	renamed.ID = "docs"
	unnamed := oldID(voiceNamed("", "neutral"))
	unnamedFormal := oldID(voiceNamed("", "formal"))
	change := func(field, from, to string) contextop.VoiceChange {
		return contextop.VoiceChange{Field: field, From: from, To: to}
	}
	tone := change("tone.formality", "neutral", "formal")
	legacy := suggested("v", noteOf("voice profile maMbvyCG edited whole"), sync, -1)
	legacy.Kind = contextop.KindEdit

	type held = []*profile.VoiceProfile
	tests := []struct {
		name     string
		records  []contextop.Record
		voices   Voices
		question string // empty when nothing is asked
		sentence string
		changes  []contextop.VoiceChange
		refused  bool
		after    *profile.VoiceProfile
	}{
		{name: "an open edit",
			records: []contextop.Record{voiceEdit(t, "v", neutral, formal, -1)}, voices: Voices{Held: held{neutral}, Writes: []VoiceWrite{writes("w", -1, formal)}},
			question: `Accept this change to the voice "Docs"?`, sentence: `Edit the voice "Docs": tone`, changes: []contextop.VoiceChange{tone}, after: formal},
		{name: "an edit recorded under an older store's id",
			records: []contextop.Record{voiceEdit(t, "v", oldID(neutral), oldID(formal), -1)}, voices: Voices{Held: held{neutral}, Writes: []VoiceWrite{writes("w", -1, formal)}},
			question: `Accept this change to the voice "Docs"?`, sentence: `Edit the voice "Docs": tone`, changes: []contextop.VoiceChange{tone}, after: formal},
		{name: "an edit that changed nothing",
			records: []contextop.Record{voiceEdit(t, "v", oldID(neutral), oldID(neutral), -1)}, voices: Voices{Held: held{neutral}}},
		{name: "a write recorded without its changes",
			records: []contextop.Record{legacy}, voices: Voices{Held: held{neutral}}},
		{name: "the voice says it already",
			records: []contextop.Record{voiceEdit(t, "v", neutral, formal, -1)}, voices: Voices{Held: held{formal}, Writes: []VoiceWrite{writes("w", -1, formal)}}},
		{name: "a later write replaced it",
			records: []contextop.Record{inForce(voiceEdit(t, "p", neutral, casual, -1)), voiceEdit(t, "v", neutral, formal, -2)},
			voices:  Voices{Held: held{casual}, Writes: []VoiceWrite{writes("w", -2, formal)}}},
		{name: "a later write replaced part of it",
			records:  []contextop.Record{inForce(voiceEdit(t, "p", neutral, casual, -1)), voiceEdit(t, "v", neutral, longer, -2)},
			voices:   Voices{Held: held{casual}, Writes: []VoiceWrite{writes("w", -2, longer)}},
			question: `Accept this change to the voice "Docs"?`, sentence: `Edit the voice "Docs": style`,
			changes: []contextop.VoiceChange{change("style.sentence_length", "short", "medium")},
			after: func() *profile.VoiceProfile {
				p := voiceNamed("Docs", "casual")
				p.Style.SentenceLength = "medium"
				return p
			}()},
		{name: "an edit made from an older copy reads against the voice as it is",
			records:  []contextop.Record{voiceEdit(t, "v", neutral, formal, -1), inForce(voiceEdit(t, "p", neutral, casual, -2))},
			voices:   Voices{Held: held{casual}, Writes: []VoiceWrite{writes("w", -1, formal)}},
			question: `Accept this change to the voice "Docs"?`, sentence: `Edit the voice "Docs": tone`,
			changes: []contextop.VoiceChange{change("tone.formality", "casual", "formal")}, after: formal},
		{name: "a rename",
			records: []contextop.Record{voiceEdit(t, "v", neutral, renamed, -1)}, voices: Voices{Held: held{neutral}, Writes: []VoiceWrite{writes("w", -1, voiceNamed("Product docs", "neutral"))}},
			question: `Accept this change to the voice "Docs"?`, sentence: `Edit the voice "Docs": name`,
			changes: []contextop.VoiceChange{change("name", "Docs", "Product docs")}, after: renamed},
		{name: "a new voice",
			records: []contextop.Record{voiceEdit(t, "v", nil, formal, -1)}, voices: Voices{Writes: []VoiceWrite{writes("w", -1, formal)}},
			question: `Add the voice "Docs"?`, sentence: `Add the voice "Docs"`, after: formal},
		{name: "a voice taken away",
			records: []contextop.Record{voiceEdit(t, "v", neutral, nil, -1)}, voices: Voices{Held: held{neutral}, Writes: []VoiceWrite{{ID: "w", At: at(-1), Remove: []string{"docs"}}}},
			question: `Remove the voice "Docs"?`, sentence: `Remove the voice "Docs"`, changes: []contextop.VoiceChange{}},
		{name: "a voice taken away that is gone",
			records: []contextop.Record{voiceEdit(t, "v", neutral, nil, -1)}, voices: Voices{}},
		{name: "a voice the project does not hold",
			records: []contextop.Record{voiceEdit(t, "v", neutral, formal, -1)}, voices: Voices{Writes: []VoiceWrite{writes("w", -1, formal)}},
			question: `Accept this change to the voice "Docs"?`, sentence: `Edit the voice "Docs", which this project does not hold`, after: formal},
		{name: "a voice nothing names",
			records: []contextop.Record{voiceEdit(t, "v", unnamed, unnamedFormal, -1)}, voices: Voices{Held: held{neutral}},
			question: "Accept this change to a voice this project does not hold?", sentence: "Edit a voice this project does not hold: tone",
			changes: []contextop.VoiceChange{tone}, refused: true},
		{name: "an edit whose write did not arrive",
			records: []contextop.Record{voiceEdit(t, "v", neutral, longer, -1)}, voices: Voices{Held: held{formal}},
			question: `Accept this change to the voice "Docs"?`, sentence: `Edit the voice "Docs": style`,
			changes: []contextop.VoiceChange{change("style.sentence_length", "short", "medium")}, refused: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.True(t, tt.question == "" || AsksVoice(tt.records, key))
			got := questionsIn(tt.records, tt.voices)
			if tt.question == "" {
				assert.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			d := got[0]
			Counter{Applies: func(contextop.Scope) (string, bool) { return "the whole project", false }}.Fill(&d)
			assert.Equal(t, DecisionVoice, d.Kind)
			assert.Equal(t, tt.question, d.Question)
			assert.Equal(t, tt.sentence, d.Sentence)
			assert.NotContains(t, d.Question+d.Sentence+d.Consequence, "maMbvyCG")
			assert.Empty(t, d.Applies)
			if tt.changes != nil {
				assert.Equal(t, tt.changes, d.Voice.Changes)
			}
			assert.Equal(t, tt.refused, d.Voice.Refused != "")
			if tt.refused {
				assert.Nil(t, d.Voice.After)
				return
			}
			if tt.after == nil {
				assert.Nil(t, d.Voice.After)
				return
			}
			edit, err := contextop.NewVoiceEdit(tt.after, d.Voice.After)
			require.NoError(t, err)
			assert.Empty(t, edit.Changes)
		})
	}
}

// Two tools that suggest one edit are two suggestions, and each answer
// settles the write recorded with its own.
func TestWaitingIn_EachEditHasItsOwnWrites(t *testing.T) {
	neutral, formal := voiceNamed("Docs", "neutral"), voiceNamed("Docs", "formal")
	other := voiceEdit(t, "v3", neutral, formal, -1)
	other.Actor.Name = "Style bot"
	records := []contextop.Record{other, voiceEdit(t, "v2", neutral, formal, -4), voiceEdit(t, "v1", neutral, formal, -8)}
	waiting := WaitingIn(records, key, Voices{
		Held:   []*profile.VoiceProfile{neutral},
		Writes: []VoiceWrite{writes("w1", -8, formal), writes("w2", -4, formal), writes("w3", -1, formal)},
	})
	assert.Equal(t, 2, waiting.Count())
	assert.Equal(t, []string{"w2", "w1"}, waiting.Of("v1").Voice.Writes)
	assert.Equal(t, []string{"w3"}, waiting.Of("v3").Voice.Writes)
	assert.Equal(t, 2, waiting.Of("v2").Times())
}

// Two edits that leave the same voice change different things when they were
// made from different ones, so neither is read as the other.
func TestWaitingIn_EditsMadeFromDifferentVoices(t *testing.T) {
	neutral, casual, formal := voiceNamed("Docs", "neutral"), voiceNamed("Docs", "casual"), voiceNamed("Docs", "formal")
	casual.Style.SentenceLength = "medium"
	later := voiceNamed("Docs", "neutral")
	later.Version = 7
	records := []contextop.Record{
		voiceEdit(t, "v3", later, formal, -1),
		voiceEdit(t, "v2", casual, formal, -4),
		voiceEdit(t, "v1", neutral, formal, -8),
	}
	waiting := WaitingIn(records, key, Voices{
		Held:   []*profile.VoiceProfile{casual},
		Writes: []VoiceWrite{writes("w1", -8, formal), writes("w2", -4, formal), writes("w3", -1, formal)},
	})
	assert.Equal(t, []string{"v3"}, waiting.Others("v1"), "a store counts versions, and the voice is the same")
	assert.Empty(t, waiting.Others("v2"))
	assert.Len(t, waiting.Of("v1").Voice.Changes, 1)
	assert.Len(t, waiting.Of("v2").Voice.Changes, 2)
}

// The revision is of everything the question says: the voice now, the voice
// after, and what the answer settles.
func TestVoiceQuestion_Revision(t *testing.T) {
	neutral, casual, formal := voiceNamed("Docs", "neutral"), voiceNamed("Docs", "casual"), voiceNamed("Docs", "formal")
	longer := voiceNamed("Docs", "formal")
	longer.Style.SentenceLength = "medium"
	first := voiceEdit(t, "v1", neutral, formal, -8)
	revision := func(held *profile.VoiceProfile, wrote *profile.VoiceProfile, records ...contextop.Record) string {
		waiting := WaitingIn(records, key, Voices{Held: []*profile.VoiceProfile{held}, Writes: []VoiceWrite{writes("w1", -8, wrote)}})
		require.NotNil(t, waiting.Of("v1"))
		q := waiting.Of("v1").Voice
		require.NoError(t, q.Shown(q.Revision))
		assert.ErrorIs(t, q.Shown(""), ErrChanged)
		return q.Revision
	}
	shown := revision(neutral, formal, first)
	again := voiceNamed("Docs", "neutral")
	again.Version = 7
	assert.Equal(t, shown, revision(again, formal, first), "the same question")

	others := map[string]string{
		"the voice moved":            revision(casual, formal, first),
		"another change":             revision(neutral, longer, voiceEdit(t, "v1", neutral, longer, -8)),
		"it was suggested once more": revision(neutral, formal, voiceEdit(t, "v2", neutral, formal, -1), first),
	}
	for name, got := range others {
		assert.NotEqual(t, shown, got, name)
	}
}

// A person who may not read a voice is shown what the suggestion says. What
// they are shown is the same whether or not there is such a voice, and
// whatever it says.
func TestVoiceQuestion_OfAVoiceThePersonMayNotRead(t *testing.T) {
	neutral, casual, formal := voiceNamed("Docs", "neutral"), voiceNamed("Docs", "casual"), voiceNamed("Docs", "formal")
	write := []VoiceWrite{writes("w", -2, formal), {ID: "r", At: at(-2), Remove: []string{"docs"}}}
	tests := []struct {
		name     string
		record   contextop.Record
		writes   []VoiceWrite
		question string
		changes  []contextop.VoiceChange
		settles  []string
	}{
		{"an edit", voiceEdit(t, "v", neutral, formal, -2), write, `Accept this change to the voice "Docs"?`, []contextop.VoiceChange{{Field: "tone.formality", To: "formal"}}, []string{"w"}},
		{"an edit without its write", voiceEdit(t, "v", neutral, formal, -2), nil, `Accept this change to the voice "Docs"?`, []contextop.VoiceChange{{Field: "tone.formality", To: "formal"}}, nil},
		{"a voice taken away", voiceEdit(t, "v", neutral, nil, -2), write, `Remove the voice "Docs"?`, []contextop.VoiceChange{}, []string{"r"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			records := []contextop.Record{inForce(voiceEdit(t, "p", neutral, casual, -1)), tt.record}
			got := questionsIn(records, Voices{Partial: true, Writes: tt.writes})
			require.Len(t, got, 1)
			q := got[0].Voice
			assert.Equal(t, tt.question, got[0].Question)
			assert.Equal(t, tt.changes, q.Changes)
			assert.Equal(t, tt.settles, q.Writes)
			assert.False(t, q.Missing)
			require.Error(t, q.Shown(q.Revision))
			assert.NotContains(t, got[0].Sentence, "does not hold")
			assert.Equal(t, got[0].Question, questionsIn(records[1:], Voices{Partial: true, Writes: tt.writes})[0].Question)
		})
	}

	t.Run("a voice they may read", func(t *testing.T) {
		got := questionsIn([]contextop.Record{voiceEdit(t, "v", neutral, formal, -2)}, Voices{Partial: true, Held: []*profile.VoiceProfile{casual}, Writes: write})
		require.Len(t, got, 1)
		assert.Equal(t, []contextop.VoiceChange{{Field: "tone.formality", From: "casual", To: "formal"}}, got[0].Voice.Changes)
		assert.Empty(t, got[0].Voice.Refused)
	})
}
