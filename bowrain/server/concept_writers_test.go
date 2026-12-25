package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
)

// Each test here puts one kind of concept writer in the race its kind must
// win or lose (sqlterms writers_guard_test.go lists them): a person's edit
// lands between the writer's read of the concept and its write.

const personsEdit = "a person's edit"

// interleaveTerms makes the workspace's terms store land a person's edit on
// each concept right after a writer first reads it, and returns the store
// beneath, to read the outcome from.
func interleaveTerms(t *testing.T, srv *Server, slug string) sqlterms.Store {
	t.Helper()
	base, err := srv.wsStores.getTerms(t.Context(), slug)
	require.NoError(t, err)
	w := storesAt(t, srv, slug)
	w.mu.Lock()
	w.terms = termstest.Interleaved(base, termstest.SetDefinition(t, personsEdit))
	w.mu.Unlock()
	return base
}

func storedConcept(t *testing.T, tb terms.Terminology, id string) termtypes.Concept {
	t.Helper()
	c, ok, err := tb.GetConcept(t.Context(), id)
	require.NoError(t, err)
	require.True(t, ok, "concept %s is stored", id)
	return c
}

func memoryScopeBackend(t *testing.T) terms.Store { return termstest.Memory() }

// A person's save changes the fields it names in the concept as it stands, and
// a colleague's edit that lands between its read and its write stays. One that
// names a field the colleague changed too writes nothing, and the answer has
// all three: what the person started from, theirs, and the person's own.
func TestConceptWriters_APersonsSaveKeepsAnEditMadeMeanwhile(t *testing.T) {
	h := newKGHarness(t)
	ctx := t.Context()
	base := interleaveTerms(t, h.srv, kgTestWS)
	for _, id := range []string{"c-save", "c-both"} {
		require.NoError(t, base.AddConcept(ctx, termtypes.Concept{ID: id, Domain: "ui", Definition: "Keeps your work.",
			Terms: []termtypes.Term{{Text: "Save", Locale: "en", Status: model.TermApproved}}}))
	}
	save := func(id string, edit func(*termtypes.Concept)) *httptest.ResponseRecorder {
		t.Helper()
		c, rec := h.req(http.MethodPatch, "/", conceptSave(t, storedConcept(t, base, id), edit), platauth.PermManageTerms, "cid", id)
		require.NoError(t, h.srv.HandleUpdateConcept(c))
		return rec
	}

	rec := save("c-save", func(c *termtypes.Concept) {
		c.Domain = "office"
		c.Terms = append(c.Terms, termtypes.Term{Text: "Speichern", Locale: "de", Status: model.TermApproved})
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var saved ConceptInfoResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &saved))
	for _, got := range []termtypes.Concept{storedConcept(t, base, "c-save"), conceptOf(saved)} {
		assert.Equal(t, personsEdit, got.Definition, "the colleague's edit stays")
		assert.Equal(t, "office", got.Domain)
		assert.Len(t, got.Terms, 2)
	}
	assert.Equal(t, conceptRevision(t, base, "c-save"), saved.Revision)

	rec = save("c-both", func(c *termtypes.Concept) { c.Domain, c.Definition = "office", "Mine." })
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	var refused struct {
		venue.BothChanged
		Current ConceptInfoResponse `json:"current"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refused))
	assert.Equal(t, "both_changed", refused.Code)
	require.Len(t, refused.Fields, 1, "the domain is the person's alone")
	assert.Equal(t, "definition", refused.Fields[0].Change.Field)
	assert.Equal(t, `"Keeps your work."`, string(refused.Fields[0].Change.Was))
	assert.Equal(t, `"`+personsEdit+`"`, string(refused.Fields[0].Theirs))
	assert.Equal(t, `"Mine."`, string(refused.Fields[0].Change.Now))
	assert.Equal(t, personsEdit, refused.Current.Definition)
	assert.Equal(t, "ui", storedConcept(t, base, "c-both").Domain, "a refused save writes none of its fields")
}

// A save that makes the concept what it is already writes nothing, and one
// that names no field, or a field no concept has, is refused.
func TestConceptSaveWithNothingToWrite(t *testing.T) {
	h := newKGHarness(t)
	require.NoError(t, h.tb(t).AddConcept(t.Context(), termtypes.Concept{ID: "c-save", Domain: "ui",
		Terms: []termtypes.Term{{Text: "Save", Locale: "en", Status: model.TermApproved}}}))
	rev := conceptRevision(t, h.tb(t), "c-save")
	for _, tt := range []struct {
		name, body string
		want       int
	}{
		{"a field a colleague gave the same value", `{"changes":[{"field":"domain","was":"office","now":"ui"}]}`, http.StatusOK},
		{"a term already removed", `{"changes":[{"field":"terms","was":{"text":"Keep","locale":"en","status":"approved"}}]}`, http.StatusOK},
		{"no field", `{"changes":[]}`, http.StatusBadRequest},
		{"a whole concept", `{"domain":"office","terms":[]}`, http.StatusBadRequest},
		{"a field no concept has", `{"changes":[{"field":"tone.humor","now":"light"}]}`, http.StatusBadRequest},
	} {
		c, rec := h.req(http.MethodPatch, "/", tt.body, platauth.PermManageTerms, "cid", "c-save")
		require.NoError(t, h.srv.HandleUpdateConcept(c), tt.name)
		assert.Equal(t, tt.want, rec.Code, "%s: %s", tt.name, rec.Body.String())
	}
	assert.Equal(t, rev, conceptRevision(t, h.tb(t), "c-save"), "nothing was written")
}

// Where a term applies and that it is a rival's name are not changed by a save,
// however many changes the save takes: the merged concept is judged. The refusal
// names the change set, which is the way to change them.
func TestConceptSaveOfWhereATermApplies(t *testing.T) {
	from := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	scoped := venue.TermInfo{Text: "Sichern", Locale: "de", Status: "approved", Validity: &graph.Validity{ValidFrom: &from}}
	rival := venue.TermInfo{Text: "Backup+", Locale: "en", Status: "approved", CompetitorTerm: true}
	plain := venue.TermInfo{Text: "Save", Locale: "en", Status: "approved"}
	bare := func(term venue.TermInfo) venue.TermInfo { term.Validity, term.CompetitorTerm = nil, false; return term }
	as := func(term venue.TermInfo, text string) venue.TermInfo { term.Text = text; return term }
	noted := func(term venue.TermInfo) venue.TermInfo { term.Note = "in menus"; return term }
	change := func(was, now *venue.TermInfo) venue.FieldChange {
		side := func(term *venue.TermInfo) json.RawMessage {
			if term == nil {
				return nil
			}
			b, err := json.Marshal(term)
			require.NoError(t, err)
			return b
		}
		return venue.FieldChange{Field: string(venue.ConceptTerms), Was: side(was), Now: side(now)}
	}

	const governed, held = "governed", "both_changed"
	for _, tt := range []struct {
		name    string
		changes []venue.FieldChange
		refused string
	}{
		{"the validity cleared", []venue.FieldChange{change(&scoped, new(bare(scoped)))}, governed},
		{"the mark cleared", []venue.FieldChange{change(&rival, new(bare(rival)))}, governed},
		{"the validity taken out and in again", []venue.FieldChange{change(&scoped, nil), change(nil, new(bare(scoped)))}, governed},
		{"the mark taken out and in again", []venue.FieldChange{change(&rival, nil), change(nil, new(bare(rival)))}, governed},
		// The term is there still when the first change adds it.
		{"the validity in again and out", []venue.FieldChange{change(nil, new(bare(scoped))), change(&scoped, nil)}, held},
		{"the mark in again and out", []venue.FieldChange{change(nil, new(bare(rival))), change(&rival, nil)}, held},
		{"the validity through another wording", []venue.FieldChange{
			change(&scoped, new(as(bare(scoped), "Speichern"))), change(new(as(bare(scoped), "Speichern")), new(bare(scoped))),
		}, governed},
		{"a new wording of a term that has a validity", []venue.FieldChange{change(&scoped, new(as(scoped, "Speichern")))}, governed},
		{"a new wording of a rival's name", []venue.FieldChange{change(&rival, new(as(rival, "Save now")))}, governed},
		{"a new term with a mark", []venue.FieldChange{change(nil, new(as(rival, "Backup Pro")))}, governed},

		{"an ordinary new wording", []venue.FieldChange{change(&plain, new(as(plain, "Keep")))}, ""},
		{"a note on a term that has a validity", []venue.FieldChange{change(&scoped, new(noted(scoped)))}, ""},
		{"a note on a rival's name", []venue.FieldChange{change(&rival, new(noted(rival)))}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newKGHarness(t)
			before := termtypes.Concept{ID: "c-save", Terms: []termtypes.Term{plain.Term(), scoped.Term(), rival.Term()}}
			require.NoError(t, h.tb(t).AddConcept(t.Context(), before))
			rev := conceptRevision(t, h.tb(t), "c-save")
			body, err := json.Marshal(venue.FieldSave{Changes: tt.changes})
			require.NoError(t, err)
			c, rec := h.req(http.MethodPatch, "/", string(body), platauth.PermManageTerms, "cid", "c-save")
			require.NoError(t, h.srv.HandleUpdateConcept(c))

			if tt.refused == "" {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				assert.NotEqual(t, rev, conceptRevision(t, h.tb(t), "c-save"))
				for i, term := range venue.TermInfos(storedConcept(t, h.tb(t), "c-save").Terms) {
					was := []venue.TermInfo{plain, scoped, rival}[i]
					assert.Equal(t, was.CompetitorTerm, term.CompetitorTerm, term.Text)
					assert.Equal(t, was.Validity == nil, term.Validity == nil, term.Text)
				}
				return
			}
			require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
			var refused struct{ Code, Error, Hint string }
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refused))
			if tt.refused == governed {
				assert.Empty(t, refused.Code)
				assert.Equal(t, "governed change requires a change-set", refused.Error)
				assert.Contains(t, refused.Hint, "/changesets")
			} else {
				assert.Equal(t, held, refused.Code)
			}
			assert.Equal(t, rev, conceptRevision(t, h.tb(t), "c-save"), "nothing was written")
		})
	}
}

// Widening applies to the concept as it stands when written.
func TestConceptWriters_WideningKeepsAnEditMadeMeanwhile(t *testing.T) {
	f := newScopeFixture(t, memoryScopeBackend)
	cid := f.keepInProject(t, f.a, "Flowgraph")
	base := interleaveTerms(t, f.srv, "ws")

	require.Equal(t, http.StatusOK, decideRoute(t, f.e, http.MethodPost, "concepts/"+cid, "/widen", nil, nil))
	got := storedConcept(t, base, cid)
	assert.Equal(t, personsEdit, got.Definition, "the person's edit stays")
	assert.True(t, termscope.Workspace(got), "and the concept is widened")
}

// Keeping a candidate is a person's decision on the candidate the card
// showed. One edited between the keep's read and its write is refused with
// the card as it stands, and the edit stays with the candidate unkept.
func TestConceptWriters_KeepingRefusesAnEditMadeMeanwhile(t *testing.T) {
	f := newScopeFixture(t, memoryScopeBackend)
	cid := fileCandidate(t, f.tb, f.a, "Flowgraph", termcandidate.Reach{Blocks: 3}, nil)
	card := deckCardWhere(t, readContextDeck(t, f.e, f.a, ""), candidateCard(cid))
	base := interleaveTerms(t, f.srv, "ws")

	require.Equal(t, http.StatusConflict, decideRoute(t, f.e, http.MethodPost, f.a, "/context/deck/decide",
		contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: "keep"}, nil))
	got := storedConcept(t, base, cid)
	assert.Equal(t, personsEdit, got.Definition, "the person's edit stays")
	assert.True(t, termcandidate.IsCandidate(got, "en"), "and the candidate is not kept")
}

// Dropping a candidate is a person's decision about the candidate they saw.
// One that another reviewer edited between the drop's read and its delete is
// refused with the card as it stands, and the edit stays.
func TestConceptWriters_DroppingACandidateKeepsAnEditMadeMeanwhile(t *testing.T) {
	f := newScopeFixture(t, memoryScopeBackend)
	cid := fileCandidate(t, f.tb, f.a, "Flowgraph", termcandidate.Reach{Blocks: 3}, nil)
	card := deckCardWhere(t, readContextDeck(t, f.e, f.a, ""), candidateCard(cid))
	base := interleaveTerms(t, f.srv, "ws")

	status := decideRoute(t, f.e, http.MethodPost, f.a, "/context/deck/decide",
		contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: "reject"}, nil)
	assert.Equal(t, http.StatusConflict, status, "the drop is refused")
	got := storedConcept(t, base, cid)
	assert.Equal(t, personsEdit, got.Definition, "and the edit stays with its concept")
}

// postgresScopeBackend is the platform's PostgreSQL terms store.
func postgresScopeBackend(t *testing.T) terms.Store { return scopeBackends[1].open(t) }

// A reviewer dealt a candidate decides on the candidate as the card showed
// it. When another reviewer edited it since the deal, a drop or a keep sent
// with the dealt base revision is refused with the card as it stands, and
// the other reviewer's edit stays. A decision that names no base revision is
// refused and told to update the app.
func TestConceptWriters_ADeckDecisionActsAtTheDealtRevision(t *testing.T) {
	for _, action := range []string{"reject", "keep"} {
		t.Run(action, func(t *testing.T) {
			f := newScopeFixture(t, postgresScopeBackend)
			cid := fileCandidate(t, f.tb, f.a, "Flowgraph", termcandidate.Reach{Blocks: 3}, nil)
			card := deckCardWhere(t, readContextDeck(t, f.e, f.a, ""), candidateCard(cid))

			// Reviewer B edits the candidate after A was dealt it.
			edited := storedConcept(t, f.tb, cid)
			edited.Definition = personsEdit
			rewriteConcept(t, f.tb, edited)

			var refusal map[string]any
			status := decideRoute(t, f.e, http.MethodPost, f.a, "/context/deck/decide",
				contextDeckDecideRequest{Item: card.Item, Revision: card.Revision, BaseRevision: card.BaseRevision, Action: action}, &refusal)
			require.Equal(t, http.StatusConflict, status, "a decision on the dealt revision is refused")
			assert.Equal(t, deckCodeStale, refusal["code"])
			got := storedConcept(t, f.tb, cid)
			assert.Equal(t, personsEdit, got.Definition, "B's edit stays")
			assert.True(t, termcandidate.IsCandidate(got, "en"), "and the candidate is as B left it")

			fresh := deckCardWhere(t, readContextDeck(t, f.e, f.a, ""), candidateCard(cid))
			require.NotEqual(t, card.BaseRevision, fresh.BaseRevision, "the edit moved the card's base revision")

			// An app that sends no base revision is refused and told to
			// update, never applied to the candidate as it stands.
			status = decideRoute(t, f.e, http.MethodPost, f.a, "/context/deck/decide",
				contextDeckDecideRequest{Item: fresh.Item, Revision: fresh.Revision, Action: action}, &refusal)
			assert.Equal(t, http.StatusPreconditionRequired, status, "a decision with no base revision is refused")
			assert.Equal(t, deckCodeUpdateApp, refusal["code"])
			assert.True(t, termcandidate.IsCandidate(storedConcept(t, f.tb, cid), "en"), "and nothing was decided")

			assert.Equal(t, http.StatusOK, decideRoute(t, f.e, http.MethodPost, f.a, "/context/deck/decide",
				contextDeckDecideRequest{Item: fresh.Item, Revision: fresh.Revision, BaseRevision: fresh.BaseRevision, Action: action}, nil))
		})
	}
}

// Promoting and demoting a rule fold into the concepts as they stand.
func TestConceptWriters_PromotingARuleKeepsAnEditMadeMeanwhile(t *testing.T) {
	srv := linkTestServer(t)
	ctx := context.Background()
	const wsSlug, wsID = "acme", "ws-acme"
	tb, err := srv.wsStores.getTerms(ctx, wsSlug)
	require.NoError(t, err)
	_, err = tb.CreateConcept(ctx, termtypes.Concept{ID: "c-use", Terms: []termtypes.Term{
		{Text: "use", Locale: "en", Status: model.TermPreferred},
	}}, "")
	require.NoError(t, err)
	base := interleaveTerms(t, srv, wsSlug)

	changed, cid, _, err := srv.promoteRuleToTerms(ctx, wsSlug, wsID, coreprofile.SuggestedRule{Term: "utilize", Replacement: "use"})
	require.NoError(t, err)
	require.True(t, changed)
	assert.Equal(t, "c-use", cid)
	got := storedConcept(t, base, "c-use")
	assert.Equal(t, personsEdit, got.Definition, "the person's edit stays")
	assert.Len(t, got.Terms, 2, "and the promoted term joins the concept")

	rewriteConcept(t, base, termtypes.Concept{ID: "c-use", Definition: "edited again", Terms: got.Terms})
	demoted, err := srv.demoteRuleFromTerms(ctx, wsSlug, wsID, "utilize")
	require.NoError(t, err)
	assert.True(t, demoted)
	got = storedConcept(t, base, "c-use")
	assert.Equal(t, "edited again", got.Definition)
	assert.Len(t, got.Terms, 1)
}

// A voice file's word rules fold into the concepts as they stand.
func TestConceptWriters_LandingWordRulesKeepsAnEditMadeMeanwhile(t *testing.T) {
	srv := linkTestServer(t)
	ctx := context.Background()
	const wsSlug, wsID = "acme", "ws-acme"
	tb, err := srv.wsStores.getTerms(ctx, wsSlug)
	require.NoError(t, err)
	_, err = tb.CreateConcept(ctx, termtypes.Concept{ID: "c-use", Terms: []termtypes.Term{
		{Text: "use", Locale: "en", Status: model.TermPreferred},
	}}, "")
	require.NoError(t, err)
	base := interleaveTerms(t, srv, wsSlug)

	n, err := srv.landWordRules(ctx, wsSlug, wsID, []coreprofile.TermRule{{Term: "utilize", Replacement: "use"}})
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	got := storedConcept(t, base, "c-use")
	assert.Equal(t, personsEdit, got.Definition, "the person's edit stays")
	assert.Len(t, got.Terms, 2, "and the word rule joins the concept")
}

// A scan refreshing its own candidate refreshes it as it stands, and leaves
// one a person has kept since.
func TestConceptWriters_RefreshingACandidateKeepsAnEditMadeMeanwhile(t *testing.T) {
	st := termstest.Memory()
	ctx := t.Context()
	res, err := termcandidate.File(ctx, st, "p1", "en", []termcandidate.Candidate{{Term: "Growing", Reach: termcandidate.Reach{Blocks: 3}}},
		nil, termcandidate.ScanIdentity, sessionNow(), termcandidate.Scan{})
	require.NoError(t, err)
	require.Len(t, res.Filed, 1)
	raced := termstest.Interleaved(st, termstest.SetDefinition(t, personsEdit))

	res, err = termcandidate.File(ctx, raced, "p1", "en", []termcandidate.Candidate{{Term: "Growing", Reach: termcandidate.Reach{Blocks: 30}}},
		nil, termcandidate.ScanIdentity, sessionNow(), termcandidate.Scan{Wrote: scanWroteIt})
	require.NoError(t, err)
	assert.Len(t, res.Refreshed, 1)
	got := storedConcept(t, st, res.Refreshed[0])
	assert.Equal(t, personsEdit, got.Definition, "the person's edit stays")
}

// scanWroteIt answers that the scan alone wrote every concept, for a test of
// the refresh path whose store keeps no log (termcandidate.Scan.Wrote).
func scanWroteIt(context.Context, string) (bool, error) { return true, nil }
