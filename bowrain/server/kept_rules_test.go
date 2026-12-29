package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/screens/screentypes"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// suggestedByAgent pushes, as the owner, term rules an agent suggested in one
// checkout, and returns their ids. The agent writes the first, as `kapi apply`
// does, notes the second, as `kapi context note` does, and so on.
func (env *matrixEnv) suggestedByAgent(t *testing.T, f *matrixFixture, rules ...coreprofile.TermRule) []string {
	t.Helper()
	d := newDesktop(t, f.KeyA)
	var ids []string
	for i, rule := range rules {
		r, err := contextop.NewLedger(d.ws, contextop.AdmissionDecides).Append(t.Context(), contextop.Record{
			Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"}, Kind: []contextop.Kind{contextop.KindEdit, contextop.KindObserve}[i%2],
			Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &rule},
		})
		require.NoError(t, err)
		ids = append(ids, r.ID)
	}
	env.pushAsOwner(t, f, f.A, desktopOps(t, d, f.KeyA)...)
	return ids
}

// judges is the replacement the server's own check and drafts hold a word of
// the project to, and whether they hold it to one.
func (env *matrixEnv) judges(t *testing.T, projectID, word string) (string, bool) {
	t.Helper()
	rules, err := env.s.workspaceWordRules(t.Context(), "test", projectID, "en")
	require.NoError(t, err)
	for _, r := range rules {
		if r.Term == word || slices.Contains(r.Forms, word) {
			return r.Replacement, true
		}
	}
	return "", false
}

// asksAbout reports whether p's deck has a card for the concept that word is a
// term of.
func (env *matrixEnv) asksAbout(t *testing.T, f *matrixFixture, p principalKind, word string) bool {
	t.Helper()
	id := env.conceptIDWithTerm(t, word)
	require.NotEmpty(t, id, word)
	return slices.ContainsFunc(deckAs(t, env, f, p).Cards, func(c contextDeckCard) bool {
		return c.Item.Kind == contextop.ItemConcept && c.Item.ID == id
	})
}

// asksAboutRule reports whether p's deck has a card for the rule id.
func (env *matrixEnv) asksAboutRule(t *testing.T, f *matrixFixture, p principalKind, id string) bool {
	t.Helper()
	return slices.ContainsFunc(deckAs(t, env, f, p).Cards, func(c contextDeckCard) bool { return c.Item.ID == id })
}

func (env *matrixEnv) ruleCard(t *testing.T, f *matrixFixture, p principalKind, id string) contextDeckCard {
	t.Helper()
	return deckCardWhere(t, deckAs(t, env, f, p), func(c contextDeckCard) bool { return c.Item.ID == id })
}

// A rule that a member keeps in Bowrain is one the server's checks and drafts
// follow from then on, whichever page they kept it on. Nobody is asked about
// the term a second time.
func TestKeptRule_IsInForceOnTheServer(t *testing.T) {
	keeps := map[string]func(t *testing.T, env *matrixEnv, f *matrixFixture, id string){
		"in Review": func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
			status, raw := keepAs(t, env, f, pAdmin, env.ruleCard(t, f, pAdmin, id))
			require.Equal(t, http.StatusOK, status, raw)
			var res contextDeckDecideResponse
			require.NoError(t, json.Unmarshal([]byte(raw), &res))
			require.Equal(t, deckOutcomeKept, res.Outcome)
		},
		"on Context": func(t *testing.T, env *matrixEnv, f *matrixFixture, id string) {
			env.ask(t, pAdmin, f, http.MethodPost, "/"+f.A+"/rules/main/decide", ruleDecideRequest{ID: id, Answer: "keep"}, nil)
		},
	}
	for name, keep := range keeps {
		t.Run(name, func(t *testing.T) {
			env, f := writerEnv(t)
			ids := env.suggestedByAgent(t, f,
				coreprofile.TermRule{Term: "widgetron"},
				coreprofile.TermRule{Term: "utilise", Forms: []string{"utilised"}, Replacement: "use"})
			_, held := env.judges(t, f.A, "widgetron")
			require.False(t, held, "a suggestion judges nothing")

			for _, id := range ids {
				keep(t, env, f, id)
				require.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, id))
			}
			_, held = env.judges(t, f.A, "widgetron")
			assert.True(t, held)
			for _, word := range []string{"utilise", "utilised"} {
				use, held := env.judges(t, f.A, word)
				assert.True(t, held, word)
				assert.Equal(t, "use", use, word)
			}
			_, held = env.judges(t, f.B, "widgetron")
			assert.False(t, held, "the rule is of one project")
			assert.False(t, env.asksAbout(t, f, pManager, "widgetron"), "nobody is asked about the term the keep wrote")
			assert.False(t, env.asksAbout(t, f, pManager, "utilise"))
		})
	}
}

// A form that the author listed leaves the rule only when the answer leaves it out.
// The server's checks and drafts write the matching form of the word for it.
func TestKeptRule_WithoutADeclinedForm(t *testing.T) {
	for name, tc := range map[string]struct {
		answer wordFormsAnswer
		use    string
	}{
		"not mentioned": {wordFormsAnswer{}, "used"},
		"declined":      {wordFormsAnswer{WordForms: []screentypes.FormOfferDTO{}, Exact: true}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			env, f := writerEnv(t)
			id := env.suggestedByAgent(t, f,
				coreprofile.TermRule{Term: "widgetron"},
				coreprofile.TermRule{Term: "utilise", Forms: []string{"utilised"}, Replacement: "use"})[1]
			env.ask(t, pAdmin, f, http.MethodPost, "/"+f.A+"/rules/main/decide", ruleDecideRequest{ID: id, Answer: "keep", wordFormsAnswer: tc.answer}, nil)
			rules, err := env.s.workspaceWordRules(t.Context(), "test", f.A, "en")
			require.NoError(t, err)
			use := map[string]string{}
			for _, r := range rules {
				for _, word := range r.Wordings() {
					use[word] = r.ReplacementFor(word)
				}
			}
			assert.Equal(t, "use", use["utilise"])
			assert.Equal(t, tc.use, use["utilised"])
			_, held := use["utilised"]
			assert.Equal(t, tc.use != "", held)
		})
	}
}

// A rule that a member retires in Review leaves the server's checks.
func TestKeptRule_RetiredInReview(t *testing.T) {
	env, f := writerEnv(t)
	ids := env.suggestedByAgent(t, f, coreprofile.TermRule{Term: "widgetron"}, coreprofile.TermRule{Term: "utilise", Replacement: "use"})
	for _, id := range ids {
		env.ask(t, pAdmin, f, http.MethodPost, "/"+f.A+"/rules/main/decide", ruleDecideRequest{ID: id, Answer: "keep"}, nil)
	}
	card := env.ruleCard(t, f, pManager, ids[0])
	require.Equal(t, string(optypes.StatusEstablished), card.Status)
	var res contextDeckDecideResponse
	env.ask(t, pManager, f, http.MethodPost, "/"+f.A+"/context/deck/decide", contextDeckDecideRequest{
		Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: deckActionReject,
	}, &res)
	require.Equal(t, deckOutcomeDropped, res.Outcome)
	assert.Equal(t, optypes.StatusDropped, env.ruleStatus(t, f.A, ids[0]))
	_, held := env.judges(t, f.A, "widgetron")
	assert.False(t, held)
	assert.Empty(t, env.conceptIDWithTerm(t, "widgetron"), "the term that only the rule held is gone")
	_, held = env.judges(t, f.A, "utilise")
	assert.True(t, held, "the other rule stands")
}

// A member who keeps a rule in their own words puts those words in force.
func TestKeptRule_InTheReviewersWords(t *testing.T) {
	env, f := writerEnv(t)
	id := env.suggestedByAgent(t, f, coreprofile.TermRule{Term: "utilise", Replacement: "use"})[0]
	card := env.ruleCard(t, f, pAdmin, id)
	env.ask(t, pAdmin, f, http.MethodPost, "/"+f.A+"/context/deck/decide", contextDeckDecideRequest{
		Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: deckActionKeep, Text: "apply",
	}, nil)
	use, held := env.judges(t, f.A, "utilise")
	assert.True(t, held)
	assert.Equal(t, "apply", use)
	assert.Empty(t, env.conceptIDWithTerm(t, "use"), "the wording that was suggested is in no term")
}

// A member who may only suggest puts no rule in force, and is told that it
// waits for another member.
func TestKeptRule_BySomebodyWhoSuggests(t *testing.T) {
	env, f := writerEnv(t)
	id := env.suggestedByAgent(t, f, coreprofile.TermRule{Term: "widgetron"})[0]
	status, raw := env.send(t, pTranslator, f, http.MethodPost, "/api/v1/test/"+f.A+"/rules/main/decide", ruleDecideRequest{ID: id, Answer: "keep"})
	require.Less(t, status, 300, string(raw))
	assert.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, id))
	_, held := env.judges(t, f.A, "widgetron")
	assert.False(t, held)
	assert.Empty(t, env.conceptIDWithTerm(t, "widgetron"), "no term is written for it")
	assert.True(t, env.asksAboutRule(t, f, pAdmin, id), "another member is asked")
}

// The approval of a keep that a checkout sent without its term writes the term.
func TestKeptRule_ApprovedAfterAPush(t *testing.T) {
	env, f := writerEnv(t)
	rules, _ := proposeKeeps(t, env, f, "utilise")
	_, held := env.judges(t, f.A, "utilise")
	require.False(t, held)
	card := env.ruleCard(t, f, pAdmin, rules[0])
	require.NotNil(t, card.Approval)
	status, raw := keepAs(t, env, f, pAdmin, card)
	require.Equal(t, http.StatusOK, status, raw)
	use, held := env.judges(t, f.A, "utilise")
	assert.True(t, held)
	assert.Equal(t, "use", use)
	assert.False(t, env.asksAbout(t, f, pManager, "utilise"))
}

// A rule from before the check on dates, whose dates the terms cannot hold, is
// shown with the reason that nobody can keep it. The rest of the deck is there.
func TestContextDeck_ARuleWithDatesNobodyCanKeep(t *testing.T) {
	env, f := writerEnv(t)
	end := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	d := newDesktop(t, f.KeyA)
	rule := func(word string, scope contextop.Scope) contextop.Record {
		return contextop.Record{Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"}, Kind: contextop.KindObserve, Scope: scope,
			Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: word}}}
	}
	bad := recordedAs(t, env, f, d, platstore.Pusher{UserID: matrixManager}, rule("widgetron", contextop.Scope{ValidTo: &end}))
	good := recordedAs(t, env, f, d, platstore.Pusher{UserID: matrixManager}, rule("gizmo", contextop.Scope{}))

	card := env.ruleCard(t, f, pAdmin, bad.ID)
	assert.Equal(t, keepRefusedDates, card.KeepRefused)
	assert.Equal(t, []string{deckActionReject, deckActionLater}, card.Actions)
	status, raw := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/"+f.A+"/rules/main/decide", ruleDecideRequest{ID: bad.ID, Answer: "keep"})
	assert.GreaterOrEqual(t, status, 400, string(raw))
	assert.Less(t, status, 500, string(raw))
	assert.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, bad.ID))

	status, raws := keepAs(t, env, f, pAdmin, env.ruleCard(t, f, pAdmin, good.ID))
	require.Equal(t, http.StatusOK, status, raws)
	_, held := env.judges(t, f.A, "gizmo")
	assert.True(t, held)
	env.ask(t, pAdmin, f, http.MethodPost, "/"+f.A+"/rules/main/decide", ruleDecideRequest{ID: bad.ID, Answer: "drop"}, nil)
	assert.False(t, env.asksAboutRule(t, f, pAdmin, bad.ID), "it can be rejected")
}

// A push names the rule whose dates it cannot take.
func TestContextObjects_RefusesDatesTheTermsCannotHold(t *testing.T) {
	env, f := writerEnv(t)
	end := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	d := newDesktop(t, f.KeyA)
	r, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: f.KeyA, Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"}, Kind: contextop.KindObserve,
		Scope:   contextop.Scope{ValidTo: &end},
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: "widgetron"}},
	})
	require.NoError(t, err)
	accepted, raw := env.pushOps(t, pManager, f, f.A, pushedWriter(pManager), desktopOps(t, d, f.KeyA)...)
	assert.False(t, accepted)
	assert.Contains(t, raw, "a date must fall in the years 1 to 9998")
	assert.Contains(t, raw, r.ID)
}

// A write of the terms that carries out a decided rule asks nobody a second
// time. Naming a rule as its cause shows nothing by itself: the write is the
// server's own, or its sender made the answer, and it writes what the rule says
// now.
func TestContextDeck_ATermIsSettledByItsRule(t *testing.T) {
	const manager, admin = matrixManager, matrixAdmin
	until := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	forbidden := func(*termtypes.Concept) {}
	for _, tc := range []struct {
		name   string
		answer contextop.Kind
		// by sent the write, which a manager's answer is named in, under the
		// origin it names.
		by, origin string
		edit       func(c *termtypes.Concept)
		asks       bool
	}{
		{"by the member who kept it", contextop.KindKeep, manager, "keep", forbidden, false},
		{"by another member", contextop.KindKeep, admin, "keep", forbidden, true},
		{"by another member in the server's name", contextop.KindKeep, admin, admission.Writer, forbidden, true},
		{"with another word", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) {
			c.Terms = append(c.Terms, termtypes.Term{Text: "gadget", Locale: "en", Status: model.TermPreferred})
		}, true},
		{"with another standing", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) { c.Terms[0].Status = model.TermPreferred }, true},
		{"in another language", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) { c.Terms[0].Locale = "nb" }, true},
		{"as a rival's name", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) { c.Terms[0].CompetitorTerm = true }, true},
		{"with other forms", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) { c.Terms[0].Forms = []string{"rafts"} }, true},
		{"with a wider scope", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) { c.Unscope() }, true},
		{"at another point", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) {
			c.ScopeToPoint("", map[string]string{"brand": "globex"})
		}, true},
		{"for one profile", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) {
			c.ScopeToPoint("house", map[string]string{"brand": "acme"})
		}, true},
		{"for part of a text", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) {
			c.SetTextScope(coreprofile.ScopeProse)
		}, true},
		{"without the advisory mark", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) { c.Advisory = false }, true},
		{"as a name nobody translates", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) { c.DoNotTranslate = true }, true},
		{"with other dates", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) {
			later := c.Terms[0].Validity.ValidTo.AddDate(1, 0, 0)
			c.Terms[0].Validity = &graph.Validity{ValidTo: &later}
		}, true},
		{"without its dates", contextop.KindKeep, manager, "keep", func(c *termtypes.Concept) { c.Terms[0].Validity = nil }, true},
		{"after the rule was dropped", contextop.KindDrop, manager, "keep", forbidden, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, f := writerEnv(t)
			d := newDesktop(t, f.KeyA)
			rule := recordedAs(t, env, f, d, platstore.Pusher{UserID: matrixOwner}, contextop.Record{
				Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"}, Kind: contextop.KindObserve,
				Scope:   contextop.Scope{Coordinates: map[string]string{"brand": "acme"}, ValidTo: &until},
				Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: "raft", Advisory: true}},
			})
			_, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
				Project: f.KeyA, Actor: personNamed(env.s.ledgerName(t.Context(), manager)), Kind: tc.answer, Target: rule.ID, Scope: rule.Scope,
			})
			require.NoError(t, err)
			ops := desktopOps(t, d, f.KeyA)
			env.logWrite(t, f, platstore.Member(manager), ops[len(ops)-1])

			change := projector.WithRule(nil, rule, "en", false)
			require.Len(t, change.PutConcepts, 1)
			tc.edit(&change.PutConcepts[0])
			op, err := projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: tc.origin, Cause: rule.ID}, change)
			require.NoError(t, err)
			op.ID = workspace.NewOpID(time.Now(), ops[len(ops)-1].ID)
			env.logWrite(t, f, platstore.Member(tc.by), op)
			env.s.materializeWorkspaceLogs(t.Context(), "test-ws")

			assert.Equal(t, tc.asks, env.asksAbout(t, f, pOwner, "raft"))
		})
	}
}
