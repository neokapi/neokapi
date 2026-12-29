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

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storekey"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/review"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
)

// These cases pin what the endpoint hands a surface, layer by layer, and what
// it hands a unit that has none of it, because an empty state a surface invents
// is how "no matches" becomes a blank panel. The shape is the review model
// every client reads (core/review); the last case holds this assembler to the
// host's over one unit.

// getReviewContext calls the handler as the router would.
func getReviewContext(t *testing.T, s *Server, wsID, projID, blockID, locale string) (*httptest.ResponseRecorder, reviewContextResponse) {
	t.Helper()
	e := s.GetEcho()
	r := httptest.NewRequest(http.MethodGet, "/?target_locale="+locale, nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "rc"}, {Name: "id", Value: projID}, {Name: "ref", Value: "main"}, {Name: "bid", Value: blockID}})
	c.Set("workspace_id", wsID)
	setCallerPermissions(c, platauth.PermAll)
	require.NoError(t, s.HandleGetReviewContext(c))
	// A refusal decodes into a zero-valued response, which reads exactly like a
	// unit with nothing resolved, so the status is asserted here rather than
	// left to surface as a nil three assertions later.
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return rec, decodeJSON[reviewContextResponse](t, rec)
}

// TestReviewContext_GathersEveryLayer walks one governed unit and asserts each
// of the five layers arrives: where it sits and what governs it, what surrounds
// it, what the ledger already said about it, what the scoring pass found in it,
// and how its target was produced.
func TestReviewContext_GathersEveryLayer(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	ctx := context.Background()

	// Three pending drafts, each stamped with how it was produced: provenance
	// rides on the target, which the blocks payload never carried.
	seeded := []*model.Block{
		pendingFrBlock("a", "Open the app", "Ouvrir l'application"),
		pendingFrBlock("b", "Use the app", "Employer l'application"),
		pendingFrBlock("c", "Close the app", "Fermer l'application"),
	}
	for _, b := range seeded {
		setTargetOrigin(t, b, "fr", model.Origin{
			Kind: "ai", Engine: "claude", Tool: "translate", Timestamp: "2026-09-01T10:00:00Z",
		})
	}
	projID, _ := seedGovernedProject(t, s, wsID, seeded)

	// Nothing has placed this item, so every row sits at position 0 and the
	// document order falls back to the id tiebreak. The unit with a neighbour
	// on each side is the middle of that order.
	stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{
		ProjectID: projID, Stream: "main", ItemName: "greetings.txt",
	})
	require.NoError(t, err)
	require.Len(t, stored, 3)
	middleID := stored[1].Block.ID

	tb, terr := s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, terr)
	seedTermUnificationConcepts(t, tb)
	// A word rule on the source language: the workspace forbids "leverage".
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: "c-leverage", Terms: []termtypes.Term{
		{Text: "use", Locale: "en", Status: model.TermPreferred},
		{Text: "leverage", Locale: "en", Status: model.TermForbidden},
	}}))

	// The profile bound at this point, with a raised bar.
	profile := &coreprofile.VoiceProfile{
		ID: "bowrain-voice", Scope: wsID, Name: "Bowrain Voice", MinScore: 90,
		Tone: coreprofile.ToneProfile{Formality: "neutral", Guidelines: "Say what the product does"},
		Style: coreprofile.StyleRules{ProhibitedPatterns: []coreprofile.Pattern{
			{Regex: "l'application", Description: "Name the app", Fails: true},
		}},
	}
	require.NoError(t, s.VoiceStore.CreateProfile(ctx, profile))
	proj, err := s.ContentStore.GetProject(ctx, projID)
	require.NoError(t, err)
	proj.Properties = map[string]string{"translate_after": "none", "voice_profile_id": profile.ID}
	require.NoError(t, s.ContentStore.UpdateProject(ctx, proj))

	// A previous decision, and a note beside it.
	sb := stored[1]
	ds, ok := s.ContentStore.(platstore.DecisionStore)
	require.True(t, ok)
	_, derr := ds.UpsertUnitDecisions(ctx, projID, "main", []venue.UnitDecision{{
		ItemName: sb.ItemName, Unit: sb.SourceID, Variant: "fr", Status: "draft",
		ReviewState: "rejected", DecidedBy: "owner@rc.test", DecidedAt: "2026-09-01T11:00:00Z",
		Note: "Reads as machine output", Reasons: []string{"tone"}, Updated: "2026-09-01T11:00:00Z",
	}})
	require.NoError(t, derr)
	note, _ := json.Marshal(map[string]string{"text": "Check with legal"})
	sc := s.newStreamChange(ctx, nil, proj, "main", wsID, "rc", changeSender{userID: "owner", name: "owner@rc.test"})
	res, err := sc.apply(ctx, change.Set{Ops: []change.Op{{Kind: change.KindAnnotate, At: at("greetings.txt", middleID, ""),
		Body: &change.Annotate{Type: noteAnnotation, Value: note}}}}, change.Actor{Kind: change.ActorPerson, Name: "owner"})
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	_, got := getReviewContext(t, s, wsID, projID, middleID, "fr")

	// The unit's own address.
	assert.Equal(t, middleID, got.BlockID)
	assert.Equal(t, "greetings.txt", got.ItemName)
	assert.Equal(t, "fr", got.Locale)

	// Point.
	assert.Equal(t, "greetings.txt", got.Point.Path, "the item is the file the unit sits in")
	assert.Equal(t, "fr", got.Point.Language)
	assert.False(t, got.Point.IsSource)
	require.NotNil(t, got.Point.Voice, "the profile bound at this point")
	assert.Equal(t, "Bowrain Voice", got.Point.Voice.Name)
	assert.Equal(t, "store:bowrain-voice", got.Point.Voice.Source, "loaded from the voice store, named the way the host names it")
	assert.Contains(t, got.Point.Voice.Guide, "Say what the product does")
	require.Len(t, got.Point.TermRules, 1)
	assert.Equal(t, "leverage", got.Point.TermRules[0].Term)
	assert.Equal(t, 1, got.Point.TermsTotal)
	assert.NotEmpty(t, got.Terms, "the terms the source matches")

	// Neighbourhood: the units either side, as run sequences.
	assert.Equal(t, middleID, got.Neighbourhood.Key)
	assert.Equal(t, review.DefaultWindow, got.Neighbourhood.Window, "the window the translate prompt reads")
	require.Len(t, got.Neighbourhood.Before, 1)
	require.Len(t, got.Neighbourhood.After, 1)
	previous, next := got.Neighbourhood.Before[0], got.Neighbourhood.After[0]
	assert.Equal(t, stored[0].Block.ID, previous.Key, "the nearest predecessor")
	assert.Equal(t, stored[2].Block.ID, next.Key, "the nearest successor")
	assert.NotEmpty(t, previous.Source, "the neighbour travels as runs, not as text")
	// A reviewer reads a neighbour for the wording that was settled on around
	// this unit, so both sides travel. The expectations come from the stored
	// order for the same reason the ids above do.
	assert.Equal(t, stored[0].Block.SourceText(), model.RunsText(previous.Source))
	assert.Equal(t, stored[0].Block.TargetText("fr"), model.RunsText(previous.Target))
	assert.NotEmpty(t, previous.Target, "the neighbour is translated, so it reads as one")
	assert.Equal(t, stored[2].Block.TargetText("fr"), model.RunsText(next.Target))
	assert.Equal(t, "draft", next.Status)

	// History: nothing in the memory yet, so nothing is invented.
	assert.Nil(t, got.History.Match)
	assert.Nil(t, got.History.Prior)
	require.Len(t, got.Notes, 1)
	assert.Equal(t, "Check with legal", got.Notes[0].Text)

	// Judgement: the present words against the voice, with the findings behind
	// the score.
	require.Len(t, got.Judgement.Findings, 1)
	assert.Equal(t, "l'application", got.Judgement.Findings[0].OriginalText)
	assertVoiceShown(t, 75, 90, got.VoiceScore, got.VoiceBar, "the unit under review")

	// Provenance: the decision in force, and how the target was produced.
	assert.Equal(t, "rejected", got.Provenance.ReviewState)
	assert.Equal(t, "draft", got.Provenance.Status)
	assert.Equal(t, "Owner", got.Provenance.By, "named by their account, not by the address on record")
	assert.Equal(t, "2026-09-01T11:00:00Z", got.Provenance.At)
	assert.Equal(t, "Reads as machine output", got.Provenance.Note)
	assert.Equal(t, []string{"tone"}, got.Provenance.Reasons, "the review sheet reads the reasons beside the note")
	assert.False(t, got.Provenance.Stale)
	require.NotNil(t, got.Provenance.Origin)
	assert.Equal(t, "ai", got.Provenance.Origin.Kind)
	assert.Equal(t, "claude", got.Provenance.Origin.Engine)
}

// TestReviewContext_EmptyLayersStayEmpty pins the honest answer for a unit with
// no governance, no history and no score: 200 with empty lists and absent
// pointers. A surface that renders this must draw an empty state, and a payload
// that invented a zero-valued profile or a blank decision would defeat it.
func TestReviewContext_EmptyLayersStayEmpty(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)

	only := pendingFrBlock("only", "Hello", "Bonjour")
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{only})

	rec, got := getReviewContext(t, s, wsID, projID, ids["Hello"], "fr")

	assert.Nil(t, got.Point.Voice, "no profile is bound")
	assert.Empty(t, got.Point.TermRules)
	assert.Empty(t, got.Terms)
	assert.NotNil(t, got.Terms, "an empty list, never null")
	assert.Empty(t, got.Neighbourhood.Before, "the only unit of an item has no neighbours")
	assert.Empty(t, got.Neighbourhood.After)
	assert.Equal(t, review.DefaultWindow, got.Neighbourhood.Window, "a short list means the document ended")
	assert.Nil(t, got.History.Match)
	assert.Nil(t, got.History.Prior)
	assert.Empty(t, got.Provenance.ReviewState)
	assert.Empty(t, got.Provenance.By)
	assert.Empty(t, got.Notes)
	assert.NotNil(t, got.Notes)
	assert.Empty(t, got.Judgement.Findings)
	assert.Nil(t, got.VoiceScore)
	assert.Nil(t, got.VoiceBar)

	// The wire spells the five layers the way every client reads them.
	var layers map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &layers))
	for _, layer := range []string{"point", "neighbourhood", "history", "judgement", "provenance"} {
		assert.Contains(t, layers, layer)
	}
}

// TestReviewContext_UntranslatedNeighbourTravelsBare: a neighbour nobody has
// translated yet carries its source and no target at all, as the host's
// neighbour does, so the surface draws a blank target cell rather than deciding
// for itself what an empty list means.
func TestReviewContext_UntranslatedNeighbourTravelsBare(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)

	untranslated := &model.Block{ID: "u", Translatable: true}
	untranslated.SetSourceText("Sign in")
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{
		untranslated,
		pendingFrBlock("d", "Sign out", "Se deconnecter"),
	})

	rec, got := getReviewContext(t, s, wsID, projID, ids["Sign out"], "fr")

	// The store mints the ids the neighbourhood cursor orders by, so which side
	// the untranslated unit lands on is the store's business, not the test's.
	var bare *review.Neighbour
	for _, side := range [][]review.Neighbour{got.Neighbourhood.Before, got.Neighbourhood.After} {
		for i := range side {
			if side[i].Key == ids["Sign in"] {
				bare = &side[i]
			}
		}
	}
	require.NotNil(t, bare, "the source-only unit is the neighbour")
	assert.Equal(t, "Sign in", model.RunsText(bare.Source))
	assert.Empty(t, bare.Target, "nothing has been written on the target side")
	assert.Empty(t, bare.Status, "a unit with no target sits on no rung")

	var wire struct {
		Neighbourhood struct {
			Before []map[string]json.RawMessage `json:"before"`
			After  []map[string]json.RawMessage `json:"after"`
		} `json:"neighbourhood"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &wire))
	for _, n := range append(wire.Neighbourhood.Before, wire.Neighbourhood.After...) {
		if string(n["key"]) == `"`+ids["Sign in"]+`"` {
			assert.NotContains(t, n, "target", "the wire leaves the target out, as the host does")
			assert.NotContains(t, n, "status")
		}
	}
}

// TestReviewContext_NeedsATargetLocale: the context is per (block, locale), so
// a request naming no locale is answered as the bad request it is rather than
// silently gathered for the wrong side.
func TestReviewContext_NeedsATargetLocale(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	only := pendingFrBlock("only", "Hello", "Bonjour")
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{only})

	e := s.GetEcho()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "rc"}, {Name: "id", Value: projID}, {Name: "ref", Value: "main"}, {Name: "bid", Value: ids["Hello"]}})
	c.Set("workspace_id", wsID)
	setCallerPermissions(c, platauth.PermAll)
	require.NoError(t, s.HandleGetReviewContext(c))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// TestReviewContext_RequiresViewContent: the payload carries source and target
// wording, so it is gated exactly as the rest of the content surfaces are.
func TestReviewContext_RequiresViewContent(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	only := pendingFrBlock("only", "Hello", "Bonjour")
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{only})

	e := s.GetEcho()
	r := httptest.NewRequest(http.MethodGet, "/?target_locale=fr", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "rc"}, {Name: "id", Value: projID}, {Name: "ref", Value: "main"}, {Name: "bid", Value: ids["Hello"]}})
	c.Set("workspace_id", wsID)
	setCallerPermissions(c, platauth.Permission(0))
	require.Error(t, s.HandleGetReviewContext(c))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// TestReviewContext_HandEditReadsAsHuman: a reviewer who rewrites an AI draft
// produced the wording in front of them, and the provenance card is where they
// read that. A person's edit stamps it, whether the content is sent as text or
// as runs.
func TestReviewContext_HandEditReadsAsHuman(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	ctx := context.Background()

	drafted := pendingFrBlock("h", "Open the app", "Ouvrir l'application")
	setTargetOrigin(t, drafted, "fr", model.Origin{
		Kind: "ai", Engine: "claude", Tool: "translate", Timestamp: "2026-09-01T10:00:00Z",
	})
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{drafted})
	bid := ids["Open the app"]

	_, asDrafted := getReviewContext(t, s, wsID, projID, bid, "fr")
	require.NotNil(t, asDrafted.Provenance.Origin)
	require.Equal(t, "ai", asDrafted.Provenance.Origin.Kind, "the fixture starts as an AI draft")

	editAsPerson(t, s, projID, bid, "fr", textContent("Ouvre l'application"))

	_, edited := getReviewContext(t, s, wsID, projID, bid, "fr")
	require.NotNil(t, edited.Provenance.Origin)
	assert.Equal(t, "human", edited.Provenance.Origin.Kind)
	assert.Empty(t, edited.Provenance.Origin.Engine, "the model that drafted it wrote none of this wording")
	assert.Empty(t, edited.Provenance.Origin.Tool)
	assert.NotEmpty(t, edited.Provenance.Origin.Timestamp)

	// Back to an AI draft, then rewritten through the run-native path.
	sb, err := s.ContentStore.GetBlock(ctx, projID, "main", bid)
	require.NoError(t, err)
	setTargetOrigin(t, sb.Block, "fr", model.Origin{Kind: "ai", Engine: "claude"})
	require.NoError(t, s.ContentStore.StoreBlocks(ctx, projID, "main", []*model.Block{sb.Block}))

	editAsPerson(t, s, projID, bid, "fr", change.Content{Runs: []model.Run{{Text: &model.TextRun{Text: "Ouvrez l'application"}}}})

	_, rewritten := getReviewContext(t, s, wsID, projID, bid, "fr")
	require.NotNil(t, rewritten.Provenance.Origin)
	assert.Equal(t, "human", rewritten.Provenance.Origin.Kind)
	assert.Empty(t, rewritten.Provenance.Origin.Engine)
}

// TestReviewContext_ReadsTheSameFactsAsTheHost seeds one unit and holds this
// assembler to the core/review functions the host's assembler composes, over
// the same blocks, memory entry and decision. It compares the neighbourhood,
// the prior version, the memory match and the decision in force. The point is each venue's own (a recipe on
// the host, a workspace here) and the checks each venue runs are its own, so
// those two are pinned by the cases above rather than compared.
func TestReviewContext_ReadsTheSameFactsAsTheHost(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	ctx := context.Background()

	authored := []*model.Block{
		pendingFrBlock("a", "Open the app", "Ouvrir l'application"),
		pendingFrBlock("b", "Reset your password", "Réinitialisez votre mot de passe"),
		pendingFrBlock("c", "Close the app", "Fermer l'application"),
	}
	for _, b := range authored {
		// The chain identity the version chain is keyed on, and the stamp the
		// producer leaves on what it produced.
		b.Key = "auth." + b.ID
		setTargetOrigin(t, b, "fr", model.Origin{Kind: "ai", Engine: "claude", ContextFingerprint: "fp-1"})
	}
	authored[0].SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
	authored[1].AddNote(&model.NoteAnnotation{Text: "A link under the sign-in form", From: model.NoteFromDeveloper})
	keys := make([]string, 0, len(authored))
	for _, b := range authored {
		keys = append(keys, b.Key)
	}
	projID, _ := seedGovernedProject(t, s, wsID, authored)

	// Both assemblers are asked about the same middle unit with the same sides:
	// the host reads the file, and the server reads the positions the push
	// declared for it.
	require.NoError(t, s.ContentStore.SetBlockOrder(ctx, projID, "main", "greetings.txt", keys))
	stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{
		ProjectID: projID, Stream: "main", ItemName: "greetings.txt",
		Order: platstore.BlockOrderDocument,
	})
	require.NoError(t, err)
	require.Len(t, stored, 3)
	bySource := map[string]*model.Block{}
	for _, b := range authored {
		bySource[b.SourceText()] = b
	}
	ordered := authored
	middle := stored[1]

	unit := bySource[middle.Block.SourceText()]

	// The same approved answers in both memories: the previous wording of the
	// middle unit, produced under the context still in force, and the one it has.
	at := time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)
	answer := func(id, source, target string, at time.Time) memory.Entry {
		return memory.Entry{
			ID: id, Unit: unit.Key, HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{
				"en": {model.TextR(source)},
				"fr": {model.TextR(target)},
			},
			Origins:   []memory.Origin{{Source: "tool", AddedAt: at, ContextFingerprint: "fp-1"}},
			CreatedAt: at, UpdatedAt: at,
		}
	}
	entries := []memory.Entry{
		answer("m-prior", "Reset the password", "Réinitialisez le mot de passe", at),
		answer("m-now", unit.SourceText(), unit.TargetText("fr"), at.Add(time.Hour)),
	}
	// The same store implementation on both sides, so the two lookups classify
	// a match the same way and the comparison is about the assemblers.
	s.wsStores.memoryFactory = func(storekey.Key) memory.Store { return memory.NewInMemoryStore() }
	serverMemory, merr := s.wsStores.getMemory(t.Context(), "rc")
	require.NoError(t, merr)
	localMemory := memory.NewInMemoryStore()
	for _, e := range entries {
		require.NoError(t, serverMemory.Add(ctx, e))
		require.NoError(t, localMemory.Add(ctx, e))
	}

	// The same decision on both sides: the server's ledger row, and the state
	// record the host reads.
	ds, ok := s.ContentStore.(platstore.DecisionStore)
	require.True(t, ok)
	_, derr := ds.UpsertUnitDecisions(ctx, projID, "main", []venue.UnitDecision{{
		ItemName: middle.ItemName, Unit: middle.SourceID, Variant: "fr", Status: "established",
		ReviewState: "approved", DecidedBy: "owner@rc.test", DecidedAt: "2026-09-01T11:00:00Z",
		Note: "Matches the approved wording", Basis: middle.SourceRevision,
		Revision: platstore.TargetRevision(middle, "fr"), Updated: "2026-09-01T11:00:00Z",
	}})
	require.NoError(t, derr)
	record := &state.UnitState{
		Status: model.TargetStatusEstablished,
		Decision: state.Decision{
			ReviewState: "approved", By: "owner@rc.test", At: "2026-09-01T11:00:00Z",
			Note: "Matches the approved wording",
		},
		Basis: middle.SourceRevision,
	}

	_, got := getReviewContext(t, s, wsID, projID, middle.Block.ID, "fr")

	// Neighbourhood: the same blocks, in the same order, on the same rungs.
	wantHood := review.NeighbourhoodOf(ordered, 1, review.DefaultWindow, "fr")
	assert.Equal(t, wantHood.Window, got.Neighbourhood.Window)
	assert.Equal(t, "A link under the sign-in form", wantHood.Note)
	assert.Equal(t, wantHood.Note, got.Neighbourhood.Note)
	assert.Equal(t, neighbourFacts(wantHood.Before), neighbourFacts(got.Neighbourhood.Before))
	assert.Equal(t, neighbourFacts(wantHood.After), neighbourFacts(got.Neighbourhood.After))
	assert.Equal(t, stored[0].Block.ID, got.Neighbourhood.Before[0].Key, "keyed by the block the platform addresses")

	// History: one prior version, one score, one scale.
	fingerprint := review.GoverningFingerprint(unit, "fr", record.GoverningContext())
	wantPrior, err := review.PriorVersionOf(ctx, localMemory, "", unit, "en", "fr", fingerprint)
	require.NoError(t, err)
	require.NotNil(t, wantPrior)
	assert.Equal(t, "Reset the password", wantPrior.Source, "the wording before this one")
	assert.Equal(t, wantPrior, got.History.Prior)
	assert.True(t, got.History.Prior.Governed, "produced under the context still in force")
	lookup := model.NewRunsBlock("review-lookup", unit.SourceRuns())
	wantMatch, lerr := review.ApprovedFor(ctx, localMemory, lookup, "en", "fr", "", nil)
	require.NoError(t, lerr)
	require.NotNil(t, wantMatch)
	require.NotNil(t, got.History.Match)
	assert.Equal(t, wantMatch.Score, got.History.Match.Score)
	assert.Equal(t, wantMatch.Target, got.History.Match.Target)
	assert.Equal(t, wantMatch.Source, got.History.Match.Source)

	// Provenance: the decision in force, and the target's origin. A checkout
	// records whoever decided as Git names them, and the server names their
	// account.
	want := review.ProvenanceOf(unit, "fr", record)
	assert.Equal(t, "owner@rc.test", want.By)
	want.By = "Owner"
	assert.Equal(t, want, got.Provenance)
	assert.Equal(t, "established", got.Provenance.Status)
	assert.False(t, got.Provenance.Stale)

	// Point: each venue's own, but the language it answers for is the same.
	assert.Equal(t, "fr", got.Point.Language)
	assert.False(t, got.Point.IsSource)
}

// neighbourFacts reduces a neighbour list to what both assemblers must agree
// on: the wording on both sides and the rung, in order. The keys differ by
// design: the host addresses a block by its stable unit key, the platform by
// the id it minted.
func neighbourFacts(ns []review.Neighbour) [][3]string {
	out := make([][3]string, 0, len(ns))
	for _, n := range ns {
		out = append(out, [3]string{model.RunsText(n.Source), model.RunsText(n.Target), n.Status})
	}
	return out
}

// TestReviewContext_NeighbourhoodReadsTheDocument is the defect this exists
// for: the neighbourhood was built from the block's id neighbours, so a
// reviewer judging a sentence in a file stored in any order but its reading
// order was shown two other paragraphs beside it.
func TestReviewContext_NeighbourhoodReadsTheDocument(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	ctx := context.Background()

	seeded := []*model.Block{
		pendingFrBlock("a", "Open the app", "Ouvrir l'application"),
		pendingFrBlock("b", "Use the app", "Il faut utiliser l'application"),
		pendingFrBlock("c", "Close the app", "Fermer l'application"),
		pendingFrBlock("d", "Sign in", "Se connecter"),
		pendingFrBlock("e", "Sign out", "Se deconnecter"),
	}
	// The store stamps its own id onto each block as it lands, so the keys a
	// push declares are read off the authored blocks first.
	sourceOf := map[string]string{}
	keyOf := map[string]string{}
	for _, b := range seeded {
		sourceOf[b.ID] = b.SourceText()
		keyOf[b.SourceText()] = b.ID
	}
	projID, byText := seedGovernedProject(t, s, wsID, seeded)

	textAt := func(keys []string) []string {
		out := make([]string, 0, len(keys))
		for _, k := range keys {
			out = append(out, sourceOf[k])
		}
		return out
	}

	// The ids the store minted give one order. The item reads in another,
	// which is what a push declares when a heading is authored after the
	// sections it introduces: the third, fifth, first, fourth and second
	// blocks by id. Deriving it from the id order keeps the two orders apart
	// whatever ids the store mints.
	stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{
		ProjectID: projID, Stream: "main", ItemName: "greetings.txt",
	})
	require.NoError(t, err)
	require.Len(t, stored, 5)
	idOrder := make([]string, len(stored))
	for i, sb := range stored {
		idOrder[i] = keyOf[sb.Block.SourceText()]
	}
	document := []string{idOrder[2], idOrder[4], idOrder[0], idOrder[3], idOrder[1]}
	require.NoError(t, s.ContentStore.SetBlockOrder(ctx, projID, "main", "greetings.txt", document))
	require.NotEqual(t, document, idOrder, "the case needs the two orders to differ")

	// The middle block of the document has a full window each side.
	_, got := getReviewContext(t, s, wsID, projID, byText[sourceOf[document[2]]], "fr")

	require.Len(t, got.Neighbourhood.Before, review.DefaultWindow)
	require.Len(t, got.Neighbourhood.After, review.DefaultWindow)
	assert.Equal(t, textAt(document[0:2]), neighbourSources(got.Neighbourhood.Before),
		"the two blocks the document holds before this one, nearest last")
	assert.Equal(t, textAt(document[3:5]), neighbourSources(got.Neighbourhood.After),
		"the two blocks the document holds after this one, nearest first")

	// The first and last blocks of the DOCUMENT are the ends of the
	// neighbourhood, whatever their ids say.
	_, first := getReviewContext(t, s, wsID, projID, byText[sourceOf[document[0]]], "fr")
	assert.Empty(t, first.Neighbourhood.Before, "the block the document opens with has no predecessor")
	assert.Equal(t, textAt(document[1:3]), neighbourSources(first.Neighbourhood.After))

	_, last := getReviewContext(t, s, wsID, projID, byText[sourceOf[document[4]]], "fr")
	assert.Empty(t, last.Neighbourhood.After, "the block the document ends with has no successor")
	assert.Equal(t, textAt(document[2:4]), neighbourSources(last.Neighbourhood.Before))
}

// neighbourSources reads the source text of each block beside the unit, in the
// order the neighbourhood listed them.
func neighbourSources(ns []review.Neighbour) []string {
	out := make([]string, 0, len(ns))
	for _, n := range ns {
		out = append(out, model.RunsText(n.Source))
	}
	return out
}
