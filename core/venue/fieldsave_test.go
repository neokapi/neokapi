package venue_test

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms/termtypes"
)

func change(t *testing.T, field, key string, was, now any) venue.FieldChange {
	t.Helper()
	side := func(v any) json.RawMessage {
		if v == nil {
			return nil
		}
		b, err := json.Marshal(v)
		require.NoError(t, err)
		return b
	}
	return venue.FieldChange{Field: field, Key: key, Was: side(was), Now: side(now)}
}

func heldConcept() termtypes.Concept {
	return termtypes.Concept{
		ID: "c", Domain: "editor", Definition: "Keeps the work.",
		Terms: []termtypes.Term{
			{Text: "Save", Locale: "en", Status: model.TermApproved},
			{Text: "Sichern", Locale: "de", Status: model.TermApproved, Forms: []string{"sichert"}},
		},
	}
}

func TestMergeConcept(t *testing.T) {
	de := venue.TermInfo{Text: "Sichern", Locale: "de", Status: "approved", Forms: []string{"sichert"}}
	en := venue.TermInfo{Text: "Save", Locale: "en", Status: "approved"}
	old := de
	old.Status = "proposed"
	noted := de
	noted.Note = "in menus"
	renamed := de
	renamed.Text = "Speichern"
	deprecated := en
	deprecated.Status = "deprecated"
	fr := venue.TermInfo{Text: "Enregistrer", Locale: "fr", Status: "approved"}

	tests := []struct {
		name    string
		changes []venue.FieldChange
		want    func(*termtypes.Concept)
		changed bool
		// theirs is the JSON of what the record holds, for a conflict.
		theirs *string
	}{
		{
			name:    "a definition nobody else changed",
			changes: []venue.FieldChange{change(t, "definition", "", "Keeps the work.", "Keeps what you did.")},
			want:    func(c *termtypes.Concept) { c.Definition = "Keeps what you did." }, changed: true,
		},
		{
			name:    "a definition somebody else changed",
			changes: []venue.FieldChange{change(t, "definition", "", "Keeps it.", "Keeps what you did.")},
			theirs:  new(`"Keeps the work."`),
		},
		{
			name:    "a field sent without what it was",
			changes: []venue.FieldChange{change(t, "domain", "", nil, "ui")},
			theirs:  new(`"editor"`),
		},
		{
			name:    "a field two people changed the same way",
			changes: []venue.FieldChange{change(t, "domain", "", "ui", "editor")},
		},
		{
			name:    "a term's note",
			changes: []venue.FieldChange{change(t, "terms", "", de, noted)},
			want:    func(c *termtypes.Concept) { c.Terms[1].Note = "in menus" }, changed: true,
		},
		{
			name:    "a term somebody else gave another status",
			changes: []venue.FieldChange{change(t, "terms", "", old, noted)},
			theirs:  new(`{"text":"Sichern","locale":"de","status":"approved","forms":["sichert"]}`),
		},
		{
			name:    "a new wording keeps the term's place",
			changes: []venue.FieldChange{change(t, "terms", "", en, venue.TermInfo{Text: "Keep", Locale: "en", Status: "approved"})},
			want:    func(c *termtypes.Concept) { c.Terms[0].Text = "Keep" }, changed: true,
		},
		{
			name:    "a new term with no status holds",
			changes: []venue.FieldChange{change(t, "terms", "", nil, venue.TermInfo{Text: "Enregistrer", Locale: "fr"})},
			want: func(c *termtypes.Concept) {
				c.Terms = append(c.Terms, termtypes.Term{Text: "Enregistrer", Locale: "fr", Status: model.TermApproved})
			}, changed: true,
		},
		{
			name:    "a term somebody else already added",
			changes: []venue.FieldChange{change(t, "terms", "", nil, en)},
		},
		{
			name:    "a term somebody else added with another status",
			changes: []venue.FieldChange{change(t, "terms", "", nil, deprecated)},
			theirs:  new(`{"text":"Save","locale":"en","status":"approved"}`),
		},
		{
			name:    "a new wording that is a term already",
			changes: []venue.FieldChange{change(t, "terms", "", de, deprecated)},
			theirs:  new(`{"text":"Save","locale":"en","status":"approved"}`),
		},
		{
			name:    "a new wording somebody else added too",
			changes: []venue.FieldChange{change(t, "terms", "", de, en)},
			want:    func(c *termtypes.Concept) { c.Terms = c.Terms[:1] }, changed: true,
		},
		{
			name:    "a removed term",
			changes: []venue.FieldChange{change(t, "terms", "", de, nil)},
			want:    func(c *termtypes.Concept) { c.Terms = c.Terms[:1] }, changed: true,
		},
		{
			name:    "a removed term somebody else changed",
			changes: []venue.FieldChange{change(t, "terms", "", old, nil)},
			theirs:  new(`{"text":"Sichern","locale":"de","status":"approved","forms":["sichert"]}`),
		},
		{
			name:    "a removed term that is gone",
			changes: []venue.FieldChange{change(t, "terms", "", fr, nil)},
		},
		{
			name:    "a changed term that is gone",
			changes: []venue.FieldChange{change(t, "terms", "", fr, venue.TermInfo{Text: "Enregistrer", Locale: "fr", Status: "deprecated"})},
			theirs:  new(""),
		},
		{
			name: "one field of two in conflict",
			changes: []venue.FieldChange{
				change(t, "domain", "", "editor", "ui"), change(t, "definition", "", "Keeps it.", "x"),
			},
			theirs: new(`"Keeps the work."`),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			held := heldConcept()
			got, merge, err := venue.MergeConcept(held, tt.changes)
			require.NoError(t, err)
			assert.Equal(t, heldConcept(), held, "the record that was read stays as it is")
			if tt.theirs != nil {
				require.Len(t, merge.Conflicts, 1)
				last := tt.changes[len(tt.changes)-1]
				assert.Equal(t, last, merge.Conflicts[0].Change)
				assert.Equal(t, *tt.theirs, string(merge.Conflicts[0].Theirs))
				return
			}
			assert.Empty(t, merge.Conflicts)
			assert.Equal(t, tt.changed, merge.Changed)
			want := heldConcept()
			if tt.want != nil {
				tt.want(&want)
			}
			assert.Equal(t, want, got)
		})
	}
}

// The words a person is told come from the wire, where a date carries the time
// zone of whoever wrote it. Two spellings of one instant are one validity.
func TestMergeConcept_ComparesDatesAsInstants(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	oslo := from.In(time.FixedZone("CET", 3600))
	held := heldConcept()
	held.Terms[0].Validity = &graph.Validity{ValidFrom: &from}
	was := venue.TermInfo{Text: "Save", Locale: "en", Status: "approved", Validity: &graph.Validity{ValidFrom: &oslo}}
	now := was
	now.Note = "in menus"
	got, merge, err := venue.MergeConcept(held, []venue.FieldChange{change(t, "terms", "", was, now)})
	require.NoError(t, err)
	assert.Empty(t, merge.Conflicts)
	assert.Equal(t, "in menus", got.Terms[0].Note)
}

func TestMergeConcept_RefusesWhatNoEditMayWrite(t *testing.T) {
	en := venue.TermInfo{Text: "Save", Locale: "en", Status: "approved"}
	for name, c := range map[string][]venue.FieldChange{
		"no change":           nil,
		"an unknown field":    {change(t, "advisory", "", false, true)},
		"another kind":        {change(t, "definition", "", "a", 3)},
		"neither was nor now": {change(t, "terms", "", nil, nil)},
		"a blank term":        {change(t, "terms", "", nil, venue.TermInfo{Text: " ", Locale: "en"})},
		"no language":         {change(t, "terms", "", nil, venue.TermInfo{Text: "Save"})},
		"a term made blank":   {change(t, "terms", "", en, venue.TermInfo{Locale: "en"})},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := venue.MergeConcept(heldConcept(), c)
			require.ErrorIs(t, err, venue.ErrFieldChange)
		})
	}
}

func heldVoice() profile.VoiceProfile {
	return profile.VoiceProfile{
		ID: "acme", Name: "Acme", MinScore: 70,
		Tone:  profile.ToneProfile{Formality: "casual", Guidelines: "One idea in each sentence."},
		Style: profile.StyleRules{ActiveVoice: true, ProhibitedPatterns: []profile.Pattern{{Regex: "magic", Description: "a claim"}}},
		Examples: []profile.VoiceExample{
			{Before: "Utilize it", After: "Use it"}, {Before: "Utilize it", After: "Take it"},
		},
		Personas: map[string]profile.PersonaOverride{"ada": {Tone: &profile.ToneProfile{Humor: "light"}}},
	}
}

func TestMergeVoice(t *testing.T) {
	first, second := profile.VoiceExample{Before: "Utilize it", After: "Use it"}, profile.VoiceExample{Before: "Utilize it", After: "Take it"}
	kept := profile.VoiceExample{Before: "Utilize it", After: "Take it", Explanation: "shorter"}
	ada := map[string]any{"tone": map[string]any{"personality": []string{}, "formality": "", "emotion": "", "humor": "light"}}
	dry := map[string]any{"tone": map[string]any{"personality": []string{}, "formality": "", "emotion": "", "humor": "none"}}

	tests := []struct {
		name    string
		changes []venue.FieldChange
		want    func(*profile.VoiceProfile)
		theirs  *string
	}{
		{
			name:    "one setting of the tone leaves the others",
			changes: []venue.FieldChange{change(t, "tone.humor", "", "", "light")},
			want:    func(p *profile.VoiceProfile) { p.Tone.Humor = "light" },
		},
		{
			name:    "a guideline somebody else changed",
			changes: []venue.FieldChange{change(t, "tone.guidelines", "", "Short.", "Shorter.")},
			theirs:  new(`"One idea in each sentence."`),
		},
		{
			name:    "a second pattern",
			changes: []venue.FieldChange{change(t, "style.prohibited_patterns", "", nil, profile.Pattern{Regex: "easily"})},
			want: func(p *profile.VoiceProfile) {
				p.Style.ProhibitedPatterns = append(p.Style.ProhibitedPatterns, profile.Pattern{Regex: "easily"})
			},
		},
		{
			name:    "one of two examples that begin alike",
			changes: []venue.FieldChange{change(t, "examples", "", second, kept)},
			want:    func(p *profile.VoiceProfile) { p.Examples[1] = kept },
		},
		{
			name:    "a removed example",
			changes: []venue.FieldChange{change(t, "examples", "", first, nil)},
			want:    func(p *profile.VoiceProfile) { p.Examples = p.Examples[1:] },
		},
		{
			name:    "a persona read over the wire, with an empty list for none",
			changes: []venue.FieldChange{change(t, "personas", "ada", ada, dry)},
			want: func(p *profile.VoiceProfile) {
				p.Personas["ada"] = profile.PersonaOverride{Tone: &profile.ToneProfile{Personality: []string{}, Humor: "none"}}
			},
		},
		{
			name:    "a persona somebody else changed",
			changes: []venue.FieldChange{change(t, "personas", "ada", dry, nil)},
			theirs:  new(`{"tone":{"personality":null,"formality":"","emotion":"","humor":"light"}}`),
		},
		{
			name:    "a persona sent without what it was",
			changes: []venue.FieldChange{change(t, "personas", "ada", nil, dry)},
			theirs:  new(`{"tone":{"personality":null,"formality":"","emotion":"","humor":"light"}}`),
		},
		{
			name:    "a persona that is gone",
			changes: []venue.FieldChange{change(t, "personas", "bo", ada, dry)},
			theirs:  new(""),
		},
		{
			name:    "a removed persona that is gone",
			changes: []venue.FieldChange{change(t, "personas", "bo", ada, nil)},
		},
		{
			name:    "a language",
			changes: []venue.FieldChange{change(t, "locales", "de", nil, profile.LocaleOverride{Formality: "formal"})},
			want: func(p *profile.VoiceProfile) {
				p.Locales = map[model.LocaleID]profile.LocaleOverride{"de": {Formality: "formal"}}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			held := heldVoice()
			got, merge, err := venue.MergeVoice(held, tt.changes)
			require.NoError(t, err)
			assert.Equal(t, heldVoice(), held, "the record that was read stays as it is")
			if tt.theirs != nil {
				require.Len(t, merge.Conflicts, 1)
				assert.Equal(t, *tt.theirs, string(merge.Conflicts[0].Theirs))
				return
			}
			assert.Empty(t, merge.Conflicts)
			assert.Equal(t, tt.want != nil, merge.Changed)
			want := heldVoice()
			if tt.want != nil {
				tt.want(&want)
			}
			assert.Equal(t, want, got)
		})
	}
}

// Every setting of a pattern is one a save of the voice changes, whether it
// fails a check and how often it may match among them. Two changes that take a
// pattern out and add it plain come to the same as one that clears both.
func TestMergeVoice_APatternThatFailsAndHasACeiling(t *testing.T) {
	strict := profile.Pattern{Regex: "simply", Fails: true, Rate: &profile.PatternRate{Max: 1, Per: 1000}}
	plain := profile.Pattern{Regex: "simply"}
	for name, changes := range map[string][]venue.FieldChange{
		"one change":    {change(t, "style.required_patterns", "", strict, plain)},
		"out and in":    {change(t, "style.required_patterns", "", strict, nil), change(t, "style.required_patterns", "", nil, plain)},
		"in and out":    {change(t, "style.required_patterns", "", nil, plain), change(t, "style.required_patterns", "", strict, nil)},
		"to the others": {change(t, "style.required_patterns", "", strict, nil), change(t, "style.prohibited_patterns", "", nil, plain)},
	} {
		t.Run(name, func(t *testing.T) {
			held := heldVoice()
			held.Style.RequiredPatterns = []profile.Pattern{strict}
			got, merge, err := venue.MergeVoice(held, changes)
			require.NoError(t, err)
			assert.Empty(t, merge.Conflicts)
			assert.True(t, merge.Changed)
			all := slices.Concat(got.Style.ProhibitedPatterns, got.Style.RequiredPatterns)
			assert.Contains(t, all, plain)
			assert.NotContains(t, all, strict)
		})
	}
}

// Every change ConceptChanges names is one MergeConcept makes.
func TestConceptChanges(t *testing.T) {
	was, now := heldConcept(), heldConcept()
	now.Definition = ""
	now.Terms = []termtypes.Term{
		{Text: "save", Locale: "en", Status: model.TermApproved, Note: "a verb"},
		{Text: "Speichern", Locale: "de", Status: model.TermApproved},
	}
	changes, err := venue.ConceptChanges(was, now)
	require.NoError(t, err)
	var fields []string
	for _, c := range changes {
		fields = append(fields, c.Field)
	}
	assert.Equal(t, []string{"definition", "terms", "terms", "terms"}, fields)
	got, merge, err := venue.MergeConcept(was, changes)
	require.NoError(t, err)
	assert.Empty(t, merge.Conflicts)
	assert.Equal(t, now, got)

	same, err := venue.ConceptChanges(was, heldConcept())
	require.NoError(t, err)
	assert.Empty(t, same)
}

// Every change VoiceChanges names is one MergeVoice makes, for each field a
// voice profile's author writes.
func TestVoiceChanges(t *testing.T) {
	was, now := heldVoice(), profile.VoiceProfile{
		ID: "acme", Name: "Acme docs", Description: "For the manuals.", MinScore: 80,
		Tone: profile.ToneProfile{
			Personality: []string{"clear"}, Formality: "formal", Emotion: "calm", Humor: "light", Guidelines: "Short.",
		},
		Style: profile.StyleRules{
			SentenceLength: "short", PersonPOV: "second", Contractions: "never",
			ProhibitedPatterns: []profile.Pattern{{Regex: "magic", Description: "a claim", Fails: true}},
			RequiredPatterns:   []profile.Pattern{{Regex: `\.$`}},
			Comments:           &profile.CommentRules{DocWords: new(60)},
		},
		Examples: []profile.VoiceExample{{Before: "Utilize it", After: "Use it"}, {Before: "Utilize it", After: "Apply it"}},
		Locales:  map[model.LocaleID]profile.LocaleOverride{"nb": {}},
		Channels: map[string]profile.ChannelOverride{"push": {Tone: &profile.ToneProfile{Formality: "casual"}}},
		Personas: map[string]profile.PersonaOverride{"grace": {Tone: &profile.ToneProfile{Humor: "dry"}}},
	}
	// A field added to one of these belongs in VoiceChanges and MergeVoice.
	for _, part := range []any{now.Tone, now.Style} {
		v := reflect.ValueOf(part)
		for i := range v.NumField() {
			if name := v.Type().Field(i).Name; name != "ActiveVoice" {
				assert.False(t, v.Field(i).IsZero(), "%T.%s is not in this test", part, name)
			}
		}
	}
	changes, err := venue.VoiceChanges(was, now)
	require.NoError(t, err)
	got, merge, err := venue.MergeVoice(was, changes)
	require.NoError(t, err)
	assert.Empty(t, merge.Conflicts)
	assert.Equal(t, now, got)

	same, err := venue.VoiceChanges(was, heldVoice())
	require.NoError(t, err)
	assert.Empty(t, same)
}

// changesCase is one entry of testdata/changes.json, which the web's own diff
// (bowrain/packages/ui/src/api/fieldChanges.ts) is held to as well.
type changesCase struct {
	Name     string
	Was, Now json.RawMessage
	Changes  []venue.FieldChange
}

func TestChangesFile(t *testing.T) {
	data, err := os.ReadFile("testdata/changes.json")
	require.NoError(t, err)
	var cases struct{ Concept, Voice []changesCase }
	require.NoError(t, json.Unmarshal(data, &cases))
	require.NotEmpty(t, cases.Concept)
	require.NotEmpty(t, cases.Voice)

	concept := func(t *testing.T, b json.RawMessage) termtypes.Concept {
		var c struct {
			termtypes.Concept
			Terms []venue.TermInfo `json:"terms"`
		}
		require.NoError(t, json.Unmarshal(b, &c))
		for _, term := range c.Terms {
			c.Concept.Terms = append(c.Concept.Terms, term.Term())
		}
		return c.Concept
	}
	voice := func(t *testing.T, b json.RawMessage) profile.VoiceProfile {
		var p profile.VoiceProfile
		require.NoError(t, json.Unmarshal(b, &p))
		return p
	}
	equal := func(t *testing.T, want, got []venue.FieldChange) {
		t.Helper()
		require.Len(t, got, len(want))
		for i := range want {
			assert.Equal(t, []string{want[i].Field, want[i].Key, want[i].Before}, []string{got[i].Field, got[i].Key, got[i].Before})
			for _, side := range []struct{ want, got json.RawMessage }{{want[i].Was, got[i].Was}, {want[i].Now, got[i].Now}} {
				if len(side.want) == 0 {
					assert.Subset(t, []string{"", "null"}, []string{string(side.got)}, want[i].Field)
				} else {
					assert.Equal(t, filled(t, side.want), filled(t, side.got), want[i].Field)
				}
			}
		}
	}
	for _, tt := range cases.Concept {
		t.Run("concept/"+tt.Name, func(t *testing.T) {
			got, err := venue.ConceptChanges(concept(t, tt.Was), concept(t, tt.Now))
			require.NoError(t, err)
			equal(t, tt.Changes, got)
		})
	}
	for _, tt := range cases.Voice {
		t.Run("voice/"+tt.Name, func(t *testing.T) {
			got, err := venue.VoiceChanges(voice(t, tt.Was), voice(t, tt.Now))
			require.NoError(t, err)
			equal(t, tt.Changes, got)
		})
	}
}

// filled is a value of a change without the parts that say nothing.
func filled(t *testing.T, b json.RawMessage) any {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal(b, &v))
	var strip func(any) any
	strip = func(v any) any {
		m, ok := v.(map[string]any)
		if !ok {
			return v
		}
		for k, inner := range m {
			if inner = strip(inner); inner == nil || inner == "" || inner == false {
				delete(m, k)
			}
		}
		return m
	}
	return strip(v)
}
