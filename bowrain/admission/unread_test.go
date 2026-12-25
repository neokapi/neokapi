package admission_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// says is op with what it says it changed in the record id replaced.
func says(t *testing.T, op workspace.Op, id, field string, was, now any) workspace.Op {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(op.Payload, &body))
	member := map[string]string{projector.KindTerms: "concept_changes", projector.KindVoice: "voice_changes"}[op.Kind]
	step := body["steps"].([]any)[0].(map[string]any)
	step[member] = map[string]any{id: map[string]any{"fields": []any{map[string]any{"field": field, "was": was, "now": now}}}}
	var err error
	op.Payload, err = json.Marshal(body)
	require.NoError(t, err)
	return op
}

// unreadContent is content that is not what a write of terms or voices holds,
// or that the push does not carry.
func unreadContent() map[string]string {
	return map[string]string{
		"no profile where one is created":  `{"steps":[{"create_profiles":[null]}]}`,
		"no profile where one is updated":  `{"steps":[{"update_profiles":[null]}]}`,
		"no profile where one was removed": `{"steps":[{"delete_profiles":["house"],"removed_profiles":[null]}]}`,
		"no list of steps":                 `{"steps":7}`,
		"no origin":                        `{"origin":7}`,
		"content it does not carry":        fmt.Sprintf(`{"origin":{"by":"test"},"blob":%q}`, workspace.BlobAddress([]byte("lost"))),
	}
}

const translates = platauth.PermViewContent | platauth.PermTranslate

// A push that says it changed something it does not write is refused before it
// is stored, whether it would take effect or stand as a suggestion, and the
// next push goes through.
func TestAdmit_RefusesAChangeThatIsNotInItsRecord(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		seed := w.concept(w.a, nil, "save", func(c *termtypes.Concept) {
			c.Definition, c.Terms = "Keeps it.", []termtypes.Term{{Text: "save", Locale: "en", Status: model.TermApproved}}
		})
		require.NoError(t, w.push(w.a, seed))
		require.NoError(t, w.push(w.a, w.voice(w.a, nil, "house", func(v *coreprofile.VoiceProfile) { v.Description = "Calm." })))
		held := w.shared()
		term := func(id, field string, was, now any) func() workspace.Op {
			return func() workspace.Op {
				return says(t, w.concept(w.a, held.Concepts(w.a.ID), "save", func(c *termtypes.Concept) { c.Domain = "files" }), id, field, was, now)
			}
		}
		voice := func(id, field string, was, now any) func() workspace.Op {
			return func() workspace.Op {
				return says(t, w.voice(w.a, held.Voices(w.a.ID), "house", func(v *coreprofile.VoiceProfile) { v.MinScore = 70 }), id, field, was, now)
			}
		}
		year := func(y int) map[string]any {
			return map[string]any{"text": "save", "locale": "en", "status": "approved", "validity": map[string]any{"valid_from": time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)}}
		}
		cases := map[string]func() workspace.Op{
			"a field no term has":           term("save", "colour", nil, "red"),
			"a value of another kind":       term("save", "domain", "", 7),
			"an old value of another kind":  term("save", "domain", 7, "files"),
			"a term it does not put":        term("open", "domain", "", "files"),
			"a value its term lacks":        term("save", "definition", "Keeps it.", "Something else."),
			"a date its term lacks":         term("save", "terms", nil, year(9999)),
			"a language nobody checked":     term("save", "terms", nil, map[string]any{"text": "sauver", "locale": "no such language"}),
			"a competitor's mark it lacks":  term("save", "terms", nil, map[string]any{"text": "save", "locale": "en", "status": "approved", "competitor_term": true}),
			"a field no voice has":          voice("house", "volume", nil, 7),
			"a score that is no number":     voice("house", "min_score", 0, "high"),
			"a voice it does not put":       voice("other", "min_score", 0, 70),
			"a description its voice lacks": voice("house", "description", "Calm.", "Loud."),
			"a new term with a change it lacks": func() workspace.Op {
				return says(t, w.concept(w.a, nil, "never seen", define("New.")), "never seen", "definition", nil, "Other.")
			},
			"a new term with a field no term has": func() workspace.Op {
				return says(t, w.concept(w.a, nil, "never seen", define("New.")), "never seen", "colour", nil, "red")
			},
		}
		about := map[string]bool{}
		for name := range cases {
			about[name] = true
		}
		for name, payload := range unreadContent() {
			for _, kind := range []string{projector.KindTerms, projector.KindVoice} {
				cases[name+" in "+kind] = func() workspace.Op {
					return workspace.Op{Project: key, Kind: kind, At: at, Payload: json.RawMessage(payload)}
				}
			}
		}
		for name, bad := range cases {
			for as, rights := range map[string]platauth.Permission{"in force": platauth.PermAll, "as a suggestion": translates} {
				t.Run(name+" "+as, func(t *testing.T) {
					before := len(gated(t, w.s, w.a).Admitted) + len(gated(t, w.s, w.a).Suggestions)
					op := bad()
					op.ID = w.shared().NextID(op.At)
					w.pushing = rights
					err := w.push(w.a, op)
					refused, ok := errors.AsType[*contextop.AdmitError](err)
					require.True(t, ok, "%v", err)
					assert.Equal(t, []any{contextop.RefusedUnreadable, op.ID}, []any{refused.Reason, refused.Op}, "it names the entry")
					assert.Equal(t, about[name], errors.Is(err, venue.ErrFieldChange), "%v", err)
					assert.Equal(t, before, len(gated(t, w.s, w.a).Admitted)+len(gated(t, w.s, w.a).Suggestions), "nothing is stored")
				})
			}
		}
		for _, p := range []admission.Project{w.a, w.b} {
			w.pushing = platauth.PermAll
			require.NoError(t, w.push(p, w.concept(p, w.shared().Concepts(p.ID), "from "+string(p.Key), define("Another member's."))))
		}
	})
}

// A log can hold such an entry from before the check, as a suggestion or in
// force. It stands with its whole record, and every read and push goes on.
func TestAdmit_ReadsPastAChangeNobodyCanRead(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		store := func(op workspace.Op, pusher platstore.Pusher, judged bool) {
			t.Helper()
			data, err := workspace.EncodeSegment([]workspace.Op{op})
			require.NoError(t, err)
			require.NoError(t, w.s.PutContextObjects(t.Context(), w.a.ID, pusher,
				[]platstore.ContextObject{{Name: workspace.SegmentName("w1", op.ID), Data: data}}))
			mark, err := admission.JudgementObject([]string{op.ID})
			if !judged {
				mark, err = admission.VerdictSegment(w.a.Key, op.ID, []string{op.ID}, nil, "")
			}
			require.NoError(t, err)
			require.NoError(t, w.s.PutContextObjects(t.Context(), w.a.ID, platstore.ServerPusher(), []platstore.ContextObject{mark}))
		}
		require.NoError(t, w.push(w.a, w.concept(w.a, nil, "save", define("Keeps it."))))
		require.NoError(t, w.push(w.a, w.voice(w.a, nil, "house", func(v *coreprofile.VoiceProfile) { v.Description = "Calm." })))
		unread := func(op workspace.Op, id string) workspace.Op {
			op = says(t, op, id, "colour", nil, "red")
			op.ID = w.shared().NextID(op.At)
			return op
		}
		held := w.shared()
		waits := unread(w.concept(w.a, held.Concepts(w.a.ID), "idea", define("An idea.")), "idea")
		store(waits, platstore.Member("ben"), false)
		store(unread(w.concept(w.a, held.Concepts(w.a.ID), "save", define("Stored.")), "save"), platstore.Member("ben"), true)
		store(unread(w.voice(w.a, held.Voices(w.a.ID), "house", func(v *coreprofile.VoiceProfile) { v.Description = "Stored." }), "house"), platstore.Member("ben"), true)

		for _, payload := range unreadContent() {
			for _, judged := range []bool{true, false} {
				if judged && strings.Contains(payload, "removed_profiles") {
					continue // It removes the voice, whatever it says the voice was.
				}
				op := workspace.Op{ID: w.shared().NextID(at), Project: key, Kind: projector.KindVoice, At: at, Payload: json.RawMessage(payload)}
				store(op, platstore.Member("ben"), judged)
			}
		}

		now := w.shared()
		assert.Equal(t, "Stored.", now.Concepts(w.a.ID)["save"].Definition, "the record stands whole")
		assert.Equal(t, "Stored.", now.Voices(w.a.ID)["house"].Description)
		assert.Contains(t, opIDs(gated(t, w.s, w.a).Suggestions), waits.ID)

		require.NoError(t, w.push(w.b, w.concept(w.b, now.Concepts(w.b.ID), "open", define("Another member's."))))
		require.NoError(t, w.push(w.a, w.concept(w.a, now.Concepts(w.a.ID), "save", func(c *termtypes.Concept) { c.Domain = "files" })))
		require.NoError(t, w.push(w.b, w.voice(w.b, now.Voices(w.b.ID), "house", func(v *coreprofile.VoiceProfile) { v.MinScore = 70 })))
		house := w.shared().Voices(w.a.ID)["house"]
		assert.Equal(t, []any{"Stored.", 70}, []any{house.Description, house.MinScore})
		saved := w.shared().Concepts(w.a.ID)["save"]
		assert.Equal(t, []string{"Stored.", "files"}, []string{saved.Definition, saved.Domain})

		// The suggested term counts as one of its project: a member who may
		// change terms in the other project alone can't change it there.
		only := person(w.b.ID, platauth.PermAll)
		only.Workspace = translates
		op := w.concept(w.b, nil, "idea", define("Mine now."))
		op.ID = w.shared().NextID(op.At)
		judged, err := admit(t, w.s, only, w.b, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
		require.NoError(t, err)
		assert.Equal(t, []string{op.ID}, judged.IDs(contextop.Suggested))

		require.NoError(t, w.push(w.a, written(t)(projector.KeepSuggestion(t.Context(), gated(t, w.s, w.a).Reader, waits, at))), "and it can be kept")
		assert.Equal(t, "An idea.", w.shared().Concepts(w.a.ID)["idea"].Definition)
	})
}

// The review policy looks at the term a push leaves in the log, so what the
// record says beside the change counts as well as the change does.
func TestReview_JudgesTheTermAPushLeaves(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		terms := func(edit func(term *termtypes.Term)) func(c *termtypes.Concept) {
			return func(c *termtypes.Concept) {
				c.Terms = append([]termtypes.Term(nil), c.Terms...)
				edit(&c.Terms[0])
			}
		}
		require.NoError(t, w.push(w.a, w.concept(w.a, nil, "rival", func(c *termtypes.Concept) {
			c.Terms = []termtypes.Term{{Text: "Backup+", Locale: "en", Status: model.TermApproved}}
		})))
		read := w.shared().Concepts(w.a.ID)
		require.NoError(t, w.push(w.a, w.concept(w.a, read, "rival", define("Another product."))))
		op := w.concept(w.a, read, "rival", terms(func(term *termtypes.Term) { term.CompetitorTerm = true }))
		op.ID = w.shared().NextID(op.At)
		judged := pushAs(t, w.s, w.a, op)
		assert.Equal(t, []string{op.ID}, judged.IDs(contextop.Suggested))
		shown := changes(t, w.s, w.a, op.ID)
		require.Len(t, shown, 1)
		require.NoError(t, release(t, w.s, w.a, []string{op.ID}, shown))
		c := w.shared().Concepts(w.a.ID)["rival"]
		assert.Equal(t, "Another product.", c.Definition, "what somebody else changed meanwhile stays")
		assert.True(t, c.Terms[0].CompetitorTerm)
	})
}
