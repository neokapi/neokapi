package projector_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// says is op with what its step says it changed in record id replaced.
func says(t *testing.T, op workspace.Op, id string, fields ...any) workspace.Op {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(op.Payload, &body))
	member := map[string]string{projector.KindTerms: "concept_changes", projector.KindVoice: "voice_changes"}[op.Kind]
	step := body["steps"].([]any)[0].(map[string]any)
	step[member] = map[string]any{id: map[string]any{"fields": fields}}
	var err error
	op.Payload, err = json.Marshal(body)
	require.NoError(t, err)
	return op
}

func fieldIs(field string, was, now any) map[string]any {
	return map[string]any{"field": field, "was": was, "now": now}
}

// badChanges are entries nobody can replay, or that write something else than
// they say.
func badChanges() map[string]struct {
	kind, id string
	fields   []any
	// unread says that no reader can make the change either.
	unread bool
} {
	return map[string]struct {
		kind, id string
		fields   []any
		unread   bool
	}{
		"a field no term has":     {projector.KindTerms, berthID, []any{fieldIs("colour", nil, "red")}, true},
		"a value of another kind": {projector.KindTerms, berthID, []any{fieldIs("domain", "sea", 7)}, true},
		"an old value of another kind": {projector.KindTerms, berthID,
			[]any{fieldIs("domain", []string{"sea"}, "port")}, true},
		"a property without its key":    {projector.KindTerms, berthID, []any{fieldIs("properties", nil, "x")}, true},
		"a term it doesn't put":         {projector.KindTerms, "c-other", []any{fieldIs("domain", "sea", "port")}, true},
		"a value its term lacks":        {projector.KindTerms, berthID, []any{fieldIs("domain", "sea", "elsewhere")}, false},
		"a language its term lacks":     {projector.KindTerms, berthID, []any{fieldIs("terms", nil, map[string]any{"text": "quai", "locale": "fr"})}, false},
		"a field no voice has":          {projector.KindVoice, houseID, []any{fieldIs("volume", nil, 7)}, true},
		"a score that is no number":     {projector.KindVoice, houseID, []any{fieldIs("min_score", 0, "high")}, true},
		"a voice it doesn't put":        {projector.KindVoice, "other", []any{fieldIs("description", "Calm.", "Brisk.")}, true},
		"a description its voice lacks": {projector.KindVoice, houseID, []any{fieldIs("description", "Calm.", "Loud.")}, false},
	}
}

// changedBerth and changedHouse are writes over what shared left.
func changedBerth(t *testing.T, held termtypes.Concept) workspace.Op {
	t.Helper()
	now := held
	now.Domain = "port"
	change, err := projector.TermsChange{PutConcepts: []termtypes.Concept{now}}.Over(map[string]termtypes.Concept{held.ID: held})
	require.NoError(t, err)
	op, err := projector.TermsWrite(key, time.Now(), projector.Origin{By: "import"}, change)
	require.NoError(t, err)
	op.ID = workspace.NewOpID(time.Now(), "")
	return op
}

func changedHouse(t *testing.T, held coreprofile.VoiceProfile) workspace.Op {
	t.Helper()
	now := held
	now.Description = "Brisk."
	op, _, err := projector.VoiceWriteOver(key, time.Now(), projector.Origin{By: "import"}, map[string]*coreprofile.VoiceProfile{held.ID: &held}, []*coreprofile.VoiceProfile{&now}, nil)
	require.NoError(t, err)
	op.ID = workspace.NewOpID(time.Now(), "")
	return op
}

func TestCheckWrite(t *testing.T) {
	m, _ := shared(t)
	good := map[string]workspace.Op{
		projector.KindTerms: changedBerth(t, *m.concept(t)),
		projector.KindVoice: changedHouse(t, *m.voice(t)),
	}
	for kind, op := range good {
		require.NoError(t, projector.CheckWrite(t.Context(), m.ws, op), kind)
	}
	for name, tc := range badChanges() {
		t.Run(name, func(t *testing.T) {
			op := good[tc.kind]
			err := projector.CheckWrite(t.Context(), m.ws, says(t, op, tc.id, tc.fields...))
			require.ErrorIs(t, err, venue.ErrFieldChange)
			assert.Contains(t, err.Error(), workspace.ShortOpID(op.ID), "it names the entry")
		})
	}
	for name, payload := range badContent() {
		for kind, op := range good {
			t.Run(name+" in "+kind, func(t *testing.T) {
				op.Payload = json.RawMessage(payload)
				err := projector.CheckWrite(t.Context(), m.ws, op)
				require.True(t, projector.Unreadable(err), "%v", err)
				assert.Contains(t, err.Error(), workspace.ShortOpID(op.ID))
			})
		}
	}
	t.Run("what another kind writes", func(t *testing.T) {
		terms, voice := good[projector.KindTerms], good[projector.KindVoice]
		terms.Payload, voice.Payload = voice.Payload, terms.Payload
		for _, op := range []workspace.Op{terms, voice} {
			require.True(t, projector.Unreadable(projector.CheckWrite(t.Context(), m.ws, op)), op.Kind)
		}
	})
}

// badContent is content that is not what an operation of terms or voices
// writes, or that the log does not hold.
func badContent() map[string]string {
	return map[string]string{
		"no profile where one is created":  `{"steps":[{"create_profiles":[null]}]}`,
		"no profile where one is updated":  `{"steps":[{"update_profiles":[null]}]}`,
		"no profile where one was removed": `{"steps":[{"delete_profiles":["house"],"removed_profiles":[null]}]}`,
		"no list of steps":                 `{"steps":7}`,
		"no origin":                        `{"origin":7}`,
		"no object":                        `[]`,
		"content the log does not hold":    fmt.Sprintf(`{"origin":{"by":"import"},"blob":%q}`, workspace.BlobAddress([]byte("lost"))),
	}
}

// An entry whose content nobody can read is left out, and named.
func TestFold_LeavesOutContentNobodyCanRead(t *testing.T) {
	for name, payload := range badContent() {
		t.Run(name, func(t *testing.T) {
			m, _ := shared(t)
			want := []any{m.concept(t).Domain, m.voice(t).Description}
			var unread []string
			for _, kind := range []string{projector.KindTerms, projector.KindVoice} {
				op := workspace.Op{ID: workspace.NewOpID(time.Now(), ""), At: time.Now(), Project: key, Kind: kind, Payload: json.RawMessage(payload)}
				_, err := m.ws.Record(t.Context(), op)
				require.NoError(t, err)
				unread = append(unread, op.ID)
			}
			m.edit(t, func(c *termtypes.Concept) { c.Definition = "A place for a ship." })
			fold, err := projector.FoldTerms(t.Context(), m.ws, key, time.Time{}, nil)
			require.NoError(t, err)
			voices, err := projector.FoldVoice(t.Context(), m.ws, key, time.Time{})
			require.NoError(t, err)
			assert.Equal(t, unread, append(fold.Unread, voices.Unread...))
			assert.Equal(t, "A place for a ship.", fold.Concepts[0].Definition, "the entries after it count")
			if name != "no profile where one was removed" {
				assert.Equal(t, want, []any{fold.Concepts[0].Domain, voices.Profiles[houseID].Description})
			}
			_, err = m.OpenChoices(t.Context())
			require.NoError(t, err)
			_, err = projector.WaitingVoice(t.Context(), m.ws, key)
			require.NoError(t, err)
		})
	}
}

// An entry whose changes nobody can read is there all the same: a remote that
// checks nothing took it, or its kapi knows more fields. It puts its record
// whole, and every read goes on.
func TestFold_AnEntryNobodyCanRead(t *testing.T) {
	for name, tc := range badChanges() {
		if !tc.unread {
			continue
		}
		t.Run(name, func(t *testing.T) {
			m, colleague := shared(t)
			colleague.edit(t, func(c *termtypes.Concept) { c.Definition = "A place for a ship." })
			colleague.editVoice(t, func(p *coreprofile.VoiceProfile) { p.Tone.Formality = "formal" })
			colleague.push(t)
			m.pull(t)
			before := *m.concept(t)
			voice := *m.voice(t)

			op := changedBerth(t, before)
			if tc.kind == projector.KindVoice {
				op = changedHouse(t, voice)
			}
			op = says(t, op, tc.id, tc.fields...)
			_, err := m.ws.Record(t.Context(), op)
			require.NoError(t, err)
			require.NoError(t, m.CatchUp(t.Context()))

			fold, err := projector.FoldTerms(t.Context(), m.ws, key, time.Time{}, nil)
			require.NoError(t, err)
			voices, err := projector.FoldVoice(t.Context(), m.ws, key, time.Time{})
			require.NoError(t, err)
			var domain, description string
			if tc.kind == projector.KindTerms {
				assert.Equal(t, []string{op.ID}, fold.Unread)
				domain, description = "port", "Calm."
			} else {
				assert.Equal(t, []string{op.ID}, voices.Unread)
				domain, description = "sea", "Brisk."
			}
			assert.Equal(t, []string{domain, "A place for a ship."}, []string{fold.Concepts[0].Domain, fold.Concepts[0].Definition})
			assert.Equal(t, []string{description, "formal"}, []string{voices.Profiles[houseID].Description, voices.Profiles[houseID].Tone.Formality})
			assert.Equal(t, domain, m.concept(t).Domain, "the store holds the same")
			assert.Equal(t, description, m.voice(t).Description)

			suggested, err := projector.FoldTerms(t.Context(), m.ws, key, time.Time{}, func(o workspace.Op) bool { return o.ID != op.ID })
			require.NoError(t, err)
			if tc.kind == projector.KindTerms {
				assert.Equal(t, []string{op.ID}, suggested.Unread)
				assert.Len(t, suggested.Suggestions, 1, "a suggestion is one still")
			}
			_, err = m.OpenChoices(t.Context())
			require.NoError(t, err)
		})
	}
}

// A write can put one record twice, as an import of a file that lists it twice
// does. It says what both puts changed.
func TestCheckWrite_ARecordPutTwice(t *testing.T) {
	put := func(domain, definition string, terms ...string) termtypes.Concept {
		c := concept(berthID, "berth", model.TermApproved)
		c.Domain, c.Definition = domain, definition
		for _, text := range terms {
			c.Terms = append(c.Terms, termtypes.Term{Text: text, Locale: "de", Status: model.TermApproved})
		}
		return c
	}
	held := put("sea", "", "Platz")
	for name, over := range map[string]map[string]termtypes.Concept{"new": {}, "held": {berthID: held}} {
		t.Run(name, func(t *testing.T) {
			change, err := projector.TermsChange{PutConcepts: []termtypes.Concept{
				put("port", "A place.", "Liegeplatz"), put("", "A place for a ship.", "Anleger"),
			}}.Over(over)
			require.NoError(t, err)
			_, ws, _ := open(t)
			last := ""
			for i, c := range []projector.TermsChange{{PutConcepts: []termtypes.Concept{held}}, change} {
				if name == "new" && i == 0 {
					continue
				}
				op, err := projector.TermsWrite(key, time.Now(), projector.Origin{By: "import"}, c)
				require.NoError(t, err)
				op.ID = workspace.NewOpID(time.Now(), last)
				last = op.ID
				require.NoError(t, projector.CheckWrite(t.Context(), ws, op))
				_, err = ws.Record(t.Context(), op)
				require.NoError(t, err)
			}
			fold, err := projector.FoldTerms(t.Context(), ws, key, time.Time{}, nil)
			require.NoError(t, err)
			c := fold.Concepts[0]
			assert.Equal(t, []string{"", "A place for a ship."}, []string{c.Domain, c.Definition})
			assert.Equal(t, []string{"berth approved", "Anleger approved"}, termsOf(c))
		})
	}
}

// Whatever a person edits, the entry a checkout records is one a venue takes.
func TestCheckWrite_PassesWhatACheckoutRecords(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	m, _ := shared(t)
	pick := func(from ...string) string { return from[r.IntN(len(from))] }
	pattern := func() coreprofile.Pattern {
		return coreprofile.Pattern{Regex: pick("a", "b"), Description: pick("", "one", "two")}
	}
	someTerm := func() termtypes.Term {
		return termtypes.Term{
			Text: pick("quai", "Quai", "Kai", "poste"), Locale: model.LocaleID(pick("de", "fr")),
			Status: model.TermStatus(pick("approved", "preferred", "forbidden")), Note: pick("", "a note"),
			CompetitorTerm: r.IntN(4) == 0,
		}
	}
	for range 200 {
		m.edit(t, func(c *termtypes.Concept) {
			for range 1 + r.IntN(3) {
				switch r.IntN(6) {
				case 0:
					c.Domain, c.Advisory = pick("", "sea", "port"), r.IntN(2) == 0
				case 1:
					c.Definition, c.DoNotTranslate = pick("", "one", "two"), r.IntN(2) == 0
				case 2:
					c.Properties = map[string]string{pick("a", "b"): pick("", "1", "2")}
				case 3:
					next := someTerm()
					if !slices.ContainsFunc(c.Terms, func(held termtypes.Term) bool {
						return termtypes.TermIdentity(held) == termtypes.TermIdentity(next)
					}) {
						c.Terms = append(c.Terms, next)
					}
				case 4:
					if len(c.Terms) > 1 {
						c.Terms = slices.Delete(slices.Clone(c.Terms), 1, 2)
					}
				case 5:
					c.Terms = slices.Clone(c.Terms)
					c.Terms[0].Status, c.Terms[0].Forms = model.TermStatus(pick("approved", "preferred")), []string{pick("berths", "berthed")}
				}
			}
		})
		m.editVoice(t, func(p *coreprofile.VoiceProfile) {
			for range 1 + r.IntN(3) {
				switch r.IntN(5) {
				case 0:
					p.Description, p.MinScore = pick("", "Calm.", "Brisk."), r.IntN(3)
				case 1:
					p.Tone.Personality = []string{pick("warm", "dry")}
				case 2:
					// Two patterns can have one expression.
					p.Style.ProhibitedPatterns = append(slices.Clone(p.Style.ProhibitedPatterns), pattern())
				case 3:
					if n := len(p.Style.ProhibitedPatterns); n > 0 {
						p.Style.ProhibitedPatterns = slices.Clone(p.Style.ProhibitedPatterns)
						if at := r.IntN(n); r.IntN(2) == 0 {
							p.Style.ProhibitedPatterns[at] = pattern()
						} else {
							p.Style.ProhibitedPatterns = slices.Delete(p.Style.ProhibitedPatterns, at, at+1)
						}
					}
				case 4:
					p.Locales = maps.Clone(p.Locales)
					if p.Locales == nil {
						p.Locales = map[model.LocaleID]coreprofile.LocaleOverride{}
					}
					if lang := model.LocaleID(pick("de", "fr")); r.IntN(2) == 0 {
						p.Locales[lang] = coreprofile.LocaleOverride{Formality: pick("", "formal", "casual")}
					} else {
						delete(p.Locales, lang)
					}
				}
			}
		})
	}
	ops := allOps(t, m.ws)
	require.Greater(t, len(ops), 200)
	for _, op := range ops {
		require.NoError(t, projector.CheckWrite(t.Context(), m.ws, op), "%s", op.Payload)
	}
}
