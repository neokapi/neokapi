package admission_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// twoProjects is a workspace whose two projects each push from a checkout.
type twoProjects struct {
	t       *testing.T
	s       store
	a, b    admission.Project
	pushing platauth.Permission
}

func newTwoProjects(t *testing.T, s store) *twoProjects {
	out := &twoProjects{t: t, s: s, pushing: platauth.PermAll}
	for _, p := range []struct {
		into *admission.Project
		key  workspace.ProjectKey
	}{{&out.a, key}, {&out.b, otherKey}} {
		row := &platstore.Project{Name: string(p.key), DefaultSourceLanguage: "en", WorkspaceID: "ws-two"}
		require.NoError(t, s.CreateProject(t.Context(), row))
		_, err := s.BindContextKey(t.Context(), row.ID, string(p.key))
		require.NoError(t, err)
		*p.into = admission.Project{ID: row.ID, Key: p.key}
	}
	return out
}

func (w *twoProjects) shared() *admission.Shared {
	w.t.Helper()
	var out *admission.Shared
	require.NoError(w.t, w.s.InContextTx(w.t.Context(), func(ctx context.Context, tx platstore.ContextTx) (err error) {
		out, err = admission.ReadShared(ctx, tx, w.a.ID)
		return err
	}))
	return out
}

// push sends one operation from a checkout of a project.
func (w *twoProjects) push(p admission.Project, op workspace.Op) error {
	w.t.Helper()
	if op.ID == "" {
		op.ID = w.shared().NextID(op.At)
	}
	_, err := admit(w.t, w.s, person(p.ID, w.pushing), p, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
	return err
}

func written(t *testing.T) func(op workspace.Op, err error) workspace.Op {
	return func(op workspace.Op, err error) workspace.Op {
		t.Helper()
		require.NoError(t, err)
		return op
	}
}

// concept is a write that makes edit in the concept id as held has it.
func (w *twoProjects) concept(p admission.Project, held map[string]termtypes.Concept, id string, edit func(c *termtypes.Concept)) workspace.Op {
	c := held[id]
	c.ID = id
	edit(&c)
	change, err := (projector.TermsChange{PutConcepts: []termtypes.Concept{c}}).Over(held)
	require.NoError(w.t, err)
	return written(w.t)(projector.TermsWrite(p.Key, at, projector.Origin{By: "test"}, change))
}

func (w *twoProjects) voice(p admission.Project, held map[string]*coreprofile.VoiceProfile, id string, edit func(v *coreprofile.VoiceProfile)) workspace.Op {
	v := coreprofile.VoiceProfile{ID: id, Name: id}
	if held[id] != nil {
		v = *held[id]
	}
	edit(&v)
	op, _, err := projector.VoiceWriteOver(p.Key, at, projector.Origin{By: "test"}, held, []*coreprofile.VoiceProfile{&v}, nil)
	return written(w.t)(op, err)
}

func bothStores(t *testing.T, test func(t *testing.T, w *twoProjects)) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) { test(t, newTwoProjects(t, open(t))) })
	}
}

func define(text string) func(c *termtypes.Concept) {
	return func(c *termtypes.Concept) { c.Definition = text }
}

func refusedAsBothChanged(t *testing.T, err error) string {
	t.Helper()
	refused, ok := errors.AsType[*contextop.AdmitError](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, contextop.RefusedBothChanged, refused.Reason)
	both, ok := errors.AsType[*admission.BothChangedError](err)
	require.True(t, ok)
	assert.NotContains(t, err.Error(), "save", "the error a log can hold doesn't say which term")
	return both.Message()
}

// A push is judged once more where it lands: somebody can have saved since the
// checkout read the log.
func TestAdmit_AsksWhatBothChanged(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		err := w.push(w.a, w.concept(w.a, nil, "save", define("Keeps it.")))
		require.NoError(t, err, "a new term is nobody else's")
		read := w.shared().Concepts(w.a.ID)

		err = w.push(w.a, w.concept(w.a, read, "save", define("Theirs.")))
		require.NoError(t, err)
		err = w.push(w.a, w.concept(w.a, read, "save", define("Mine.")))
		message := refusedAsBothChanged(t, err)
		assert.Contains(t, message, `You and another member both changed the term "save". Run kapi pull`)
		assert.Equal(t, "Theirs.", w.shared().Concepts(w.a.ID)["save"].Definition, "a refused push changes nothing")

		err = w.push(w.a, w.concept(w.a, read, "save", func(c *termtypes.Concept) { c.Domain = "storage" }))
		require.NoError(t, err, "another field of the same term")
		both := w.shared().Concepts(w.a.ID)["save"]
		assert.Equal(t, []string{"Theirs.", "storage"}, []string{both.Definition, both.Domain})

		w.pushing = platauth.PermViewContent | platauth.PermTranslate
		err = w.push(w.a, w.concept(w.a, read, "save", define("An idea.")))
		require.NoError(t, err, "a suggestion changes nothing until somebody keeps it")
	})
}

// A kapi that sends whole records can't say which fields it changed, so it can
// only send what the log has, or a term nobody else knows.
func TestAdmit_RefusesAWholeRecordThatDiffers(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		whole := func(id, definition string) error {
			return w.push(w.a, written(t)(projector.TermsWrite(key, at, projector.Origin{By: "import"}, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: id, Definition: definition}}})))
		}
		err := whole("save", "Keeps it.")
		require.NoError(t, err)
		err = whole("save", "Keeps it.")
		require.NoError(t, err, "nothing changes")
		err = whole("save", "Saves it.")
		assert.Equal(t, `This kapi is too old to change the term "save". Update kapi, then push again.`, refusedAsBothChanged(t, err))
	})
}

// Every log that holds a term or a voice comes to the same record, whichever
// project's checkout changed it.
func TestAdmit_BringsAPushToTheOtherLogs(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		save := func(definition string) { // a save in Bowrain, in both logs
			var parts []admission.Part
			at = at.Add(time.Second)
			held := w.shared()
			for _, p := range []admission.Project{w.a, w.b} {
				op := w.concept(p, held.Concepts(p.ID), "save", define(definition))
				op.ID, op.At = workspace.NewOpID(at, ""), at
				parts = append(parts, admission.Part{Project: p, Batch: admission.Batch{Ops: []workspace.Op{op}, Answer: true}})
			}
			require.NoError(t, w.s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
				_, err := admission.AdmitAnswer(ctx, tx, person(w.a.ID, platauth.PermAll), parts)
				return err
			}))
		}
		save("Keeps it.")
		read := w.shared()
		err := w.push(w.a, w.concept(w.a, read.Concepts(w.a.ID), "save", define("Keeps your work.")))
		require.NoError(t, err)
		older := w.concept(w.b, read.Concepts(w.b.ID), "save", func(c *termtypes.Concept) { c.Domain = "storage" })
		older.ID = read.NextID(at)
		err = w.push(w.b, older)
		require.NoError(t, err, "a checkout of the other project, which hasn't pulled, changes another field")
		err = w.push(w.b, w.concept(w.b, read.Concepts(w.b.ID), "save", define("Something else.")))
		assert.Contains(t, refusedAsBothChanged(t, err), "both changed", "the other project's log says what it missed")

		now := w.shared()
		for _, p := range []admission.Project{w.a, w.b} {
			c := now.Concepts(p.ID)["save"]
			assert.Equal(t, []string{"Keeps your work.", "storage"}, []string{c.Definition, c.Domain}, p.Key)
			log := gated(t, w.s, p)
			assert.Len(t, log.Admitted, 3, "the save and one change of each checkout")
			assert.Empty(t, log.Suggestions)
			for _, e := range log.Admitted {
				assert.Equal(t, "ada", e.PushedBy.UserID, "what is brought is the pusher's work")
			}
		}

		err = w.push(w.a, w.concept(w.a, now.Concepts(w.a.ID), "only here", define("A term of one project.")))
		require.NoError(t, err)
		assert.NotContains(t, w.shared().Concepts(w.b.ID), "only here")

		// A voice is the whole workspace's.
		err = w.push(w.a, w.voice(w.a, nil, "house", func(v *coreprofile.VoiceProfile) { v.Description = "Calm." }))
		require.NoError(t, err)
		voices := w.shared()
		err = w.push(w.a, w.voice(w.a, voices.Voices(w.a.ID), "house", func(v *coreprofile.VoiceProfile) { v.Description = "Calm and short." }))
		require.NoError(t, err)
		err = w.push(w.b, w.voice(w.b, voices.Voices(w.b.ID), "house", func(v *coreprofile.VoiceProfile) { v.Tone.Guidelines = "Say you." }))
		require.NoError(t, err)
		voices = w.shared()
		for _, p := range []admission.Project{w.a, w.b} {
			v := voices.Voices(p.ID)["house"]
			require.NotNil(t, v)
			assert.Equal(t, []string{"Calm and short.", "Say you."}, []string{v.Description, v.Tone.Guidelines}, p.Key)
		}
		op, _, err := projector.VoiceWriteOver(w.a.Key, at, projector.Origin{By: "test"}, voices.Voices(w.a.ID), nil, []string{"house"})
		require.NoError(t, err)
		err = w.push(w.a, op)
		require.NoError(t, err)
		assert.Empty(t, w.shared().Voices(w.b.ID))
	})
}

// A push can hold a write and a reset. The reset takes back what one log holds,
// and what it changes there does not travel with the write.
func TestAdmit_BringsOnlyWhatAPushWrites(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		banned := func(c *termtypes.Concept) {
			c.Terms = []termtypes.Term{{Text: "save", Locale: "en", Status: model.TermForbidden}}
		}
		both := func(write func(p admission.Project) workspace.Op) (inA workspace.Op) {
			at = at.Add(time.Second)
			var parts []admission.Part
			for _, p := range []admission.Project{w.a, w.b} {
				op := write(p)
				op.ID, op.At = w.shared().NextID(at), at
				if p == w.a {
					inA = op
				}
				parts = append(parts, admission.Part{Project: p, Batch: admission.Batch{Ops: []workspace.Op{op}, Answer: true}})
			}
			require.NoError(t, w.s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
				_, err := admission.AdmitAnswer(ctx, tx, person(w.a.ID, platauth.PermAll), parts)
				return err
			}))
			return inA
		}
		both(func(p admission.Project) workspace.Op { return w.concept(p, nil, "save", banned) })
		lifted := both(func(p admission.Project) workspace.Op {
			return w.concept(p, w.shared().Concepts(p.ID), "save", func(c *termtypes.Concept) { c.Terms = nil })
		})

		reset := ledgerOp(t, "ada", contextop.KindReset, map[string]any{"before": lifted.ID})
		reset.ID = w.shared().NextID(at)
		write := w.concept(w.a, w.shared().Concepts(w.a.ID), "open", define("Shows it."))
		write.ID = workspace.NewOpID(at, reset.ID)
		_, err := admit(t, w.s, person(w.a.ID, platauth.PermAll), w.a, admission.Batch{Ops: []workspace.Op{reset, write}, Pushed: true})
		require.NoError(t, err)
		assert.Empty(t, w.shared().Concepts(w.b.ID)["save"].Terms, "the ban nobody reviewed again stays lifted in the other log")
	})
}

// A suggestion the server recorded in two logs is one, and the checkout that
// answers it answers it for both.
func TestAdmit_BringsAnAnswerToTheOtherLogs(t *testing.T) {
	bothStores(t, func(t *testing.T, w *twoProjects) {
		suggest := func(definition string) (inA workspace.Op) {
			at = at.Add(time.Second)
			var parts []admission.Part
			for _, p := range []admission.Project{w.a, w.b} {
				op, err := projector.TermsWrite(p.Key, at, projector.Origin{By: "test"}, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: definition, Definition: definition}}})
				require.NoError(t, err)
				op.ID = workspace.NewOpID(at, "")
				if p == w.b {
					op.ID = inA.ID
				} else {
					inA = op
				}
				parts = append(parts, admission.Part{Project: p, Batch: admission.Batch{Ops: []workspace.Op{op}, Answer: true}})
			}
			require.NoError(t, w.s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
				_, err := admission.AdmitAnswer(ctx, tx, person(w.a.ID, platauth.PermViewContent|platauth.PermTranslate), parts)
				return err
			}))
			return inA
		}
		keep, drop := suggest("kept"), suggest("dropped")
		require.Len(t, gated(t, w.s, w.b).Suggestions, 2)

		require.NoError(t, w.push(w.a, written(t)(projector.KeepSuggestion(t.Context(), gated(t, w.s, w.a).Reader, keep, at))))
		require.NoError(t, w.push(w.a, written(t)(projector.DropSuggestion(drop, at))))

		for _, p := range []admission.Project{w.a, w.b} {
			log := gated(t, w.s, p)
			assert.Empty(t, log.Suggestions, p.Key)
			assert.Equal(t, []string{"kept"}, []string{w.shared().Concepts(p.ID)["kept"].Definition})
			assert.NotContains(t, w.shared().Concepts(p.ID), "dropped")
			var last struct {
				Origin projector.Origin `json:"origin"`
			}
			require.NoError(t, json.Unmarshal(log.Admitted[len(log.Admitted)-1].Op.Payload, &last))
			assert.Equal(t, projector.Origin{By: projector.OriginDrop, Cause: drop.ID}, last.Origin, p.Key)
		}
	})
}

// A member who manages the terms and the voices of one project alone suggests a
// change to a term or a voice that another project has too. It waits as one
// suggestion in the log they push to, and the rest of the push takes effect.
// One answer settles it, and both logs then hold the same.
func TestAdmit_AChangeWaitsForWhoManagesTheOtherProjects(t *testing.T) {
	there := map[string]platauth.Permission{
		"a translator": platauth.PermViewContent | platauth.PermTranslate,
		"a viewer":     platauth.PermViewContent,
		"no member":    0,
	}
	type record struct {
		change func(w *twoProjects, p admission.Project, text string) workspace.Op
		held   func(w *twoProjects, p admission.Project) string
	}
	records := map[string]record{
		"term": {
			func(w *twoProjects, p admission.Project, text string) workspace.Op {
				return w.concept(p, w.shared().Concepts(p.ID), "save", define(text))
			},
			func(w *twoProjects, p admission.Project) string {
				return w.shared().Concepts(p.ID)["save"].Definition
			},
		},
		"voice": {
			func(w *twoProjects, p admission.Project, text string) workspace.Op {
				return w.voice(p, w.shared().Voices(p.ID), "house", func(v *coreprofile.VoiceProfile) { v.Description = text })
			},
			func(w *twoProjects, p admission.Project) string {
				if v := w.shared().Voices(p.ID)["house"]; v != nil {
					return v.Description
				}
				return ""
			},
		},
	}
	answers := map[string]func(t *testing.T, log projector.LogReader, waits workspace.Op) workspace.Op{
		"Changed.": func(t *testing.T, log projector.LogReader, waits workspace.Op) workspace.Op {
			return written(t)(projector.KeepSuggestion(t.Context(), log, waits, at))
		},
		"Written.": func(t *testing.T, _ projector.LogReader, waits workspace.Op) workspace.Op {
			return written(t)(projector.DropSuggestion(waits, at))
		},
	}
	for who, perms := range there {
		for of, r := range records {
			for then, answer := range answers {
				t.Run(who+", "+of+", "+then, func(t *testing.T) {
					bothStores(t, func(t *testing.T, w *twoProjects) {
						both := func() []string { return []string{r.held(w, w.a), r.held(w, w.b)} }
						for _, p := range []admission.Project{w.a, w.b} {
							if r.held(w, p) == "" {
								require.NoError(t, w.push(p, r.change(w, p, "Written.")))
							}
						}
						require.Equal(t, []string{"Written.", "Written."}, both())

						member := person(w.a.ID, platauth.PermAll)
						member.UserID, member.Workspace = "ben", perms
						member.Elsewhere = map[string]principal.Standing{w.b.ID: {Permissions: perms}}
						waits := r.change(w, w.a, "Changed.")
						waits.ID = w.shared().NextID(at)
						own := w.concept(w.a, w.shared().Concepts(w.a.ID), "own", define("Here alone."))
						own.ID = workspace.NewOpID(at, waits.ID)
						judged, err := admit(t, w.s, member, w.a, admission.Batch{Ops: []workspace.Op{waits, own}, Pushed: true})
						require.NoError(t, err, "what they hold in the other project refuses nothing")

						assert.Equal(t, []string{waits.ID}, judged.IDs(contextop.Suggested))
						assert.Equal(t, "Here alone.", w.shared().Concepts(w.a.ID)["own"].Definition)
						assert.Equal(t, []string{"Written.", "Written."}, both())
						assert.Equal(t, []string{waits.ID}, opIDs(gated(t, w.s, w.a).Suggestions))
						assert.Empty(t, gated(t, w.s, w.b).Suggestions)

						// Their own keep waits as well.
						own = answers["Changed."](t, gated(t, w.s, w.a).Reader, waits)
						own.ID = w.shared().NextID(at)
						_, err = admit(t, w.s, member, w.a, admission.Batch{Ops: []workspace.Op{own}, Pushed: true})
						require.NoError(t, err)
						assert.Equal(t, []string{"Written.", "Written."}, both())
						assert.Contains(t, opIDs(gated(t, w.s, w.a).Suggestions), waits.ID)

						require.NoError(t, w.push(w.a, answer(t, gated(t, w.s, w.a).Reader, waits)))
						assert.Equal(t, []string{then, then}, both())
						assert.NotContains(t, opIDs(gated(t, w.s, w.a).Suggestions), waits.ID)
						assert.Empty(t, gated(t, w.s, w.b).Suggestions)

						// A viewer of the project pushed to writes nothing at all.
						member.Project = platauth.PermViewContent
						refused := r.change(w, w.a, "Refused.")
						refused.ID = w.shared().NextID(at)
						_, err = admit(t, w.s, member, w.a, admission.Batch{Ops: []workspace.Op{refused}, Pushed: true})
						require.ErrorAs(t, err, new(*contextop.AdmitError))
						assert.Equal(t, []string{then, then}, both())
					})
				})
			}
		}
	}
}

// A member whose rights end at a region writes a term of the region in every
// log that holds it, and suggests the change where another project draws the
// region otherwise.
func TestAdmit_BringsAWriteInsideTheRegion(t *testing.T) {
	globexOnly := platauth.CoordinateReach{{"brand": "globex"}}
	for name, tc := range map[string]struct {
		inB  platauth.CoordinateReach
		want []string
	}{
		"the same region in both": {acmeOnly, []string{"Changed.", "Changed."}},
		"another in the second":   {globexOnly, []string{"", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			bothStores(t, func(t *testing.T, w *twoProjects) {
				for _, p := range []admission.Project{w.a, w.b} {
					require.NoError(t, w.push(p, w.concept(p, nil, "c-acme", func(c *termtypes.Concept) { *c = named("c-acme", "acme") })))
				}
				member := limitedTo(acmeOnly, w.a.ID, w.b.ID)
				member.Elsewhere[w.b.ID] = principal.Standing{Permissions: platauth.PermAll, Coordinates: tc.inB}
				op := w.concept(w.a, w.shared().Concepts(w.a.ID), "c-acme", define("Changed."))
				op.ID = w.shared().NextID(at)
				_, err := admit(t, w.s, member, w.a, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
				require.NoError(t, err)
				now := w.shared()
				assert.Equal(t, tc.want, []string{now.Concepts(w.a.ID)["c-acme"].Definition, now.Concepts(w.b.ID)["c-acme"].Definition})
				assert.Empty(t, gated(t, w.s, w.b).Suggestions)
			})
		})
	}
}
