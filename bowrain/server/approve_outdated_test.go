package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/host/reviewdeck"
)

// outdatedCase is one of the two records that show that the original of a
// translation has changed. The row records what the translation was made from,
// or only the decision on it does.
type outdatedCase struct {
	name string
	// before prepares the translation, and is called while its original still
	// reads as it did when the translation was made.
	before func(t *testing.T, s *Server, pid, bid string, reviewer changeCaller)
}

var outdatedCases = []outdatedCase{
	{"the translation records its original", func(t *testing.T, s *Server, pid, bid string, _ changeCaller) {
		editAsPerson(t, s, pid, bid, "fr", change.Content{Text: new("Bonjour à tous")})
	}},
	{"only its approval does", func(t *testing.T, s *Server, pid, bid string, reviewer changeCaller) {
		rec, _ := decideAs(t, s, s.ContentStore.(*bstore.PostgresStore), pid, bid, "fr", change.OutcomeEstablish, reviewer)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		_, recorded := getStoredBlock(t, s.ContentStore.(*bstore.PostgresStore), pid, bid).Derivation(model.Variant("fr"))
		require.False(t, recorded, "the row records no original")
	}},
}

// changeOriginal writes another wording of a block's original.
func changeOriginal(t *testing.T, s *Server, pid, bid, text string) {
	t.Helper()
	editAsPerson(t, s, pid, bid, "", change.Content{Text: new(text)})
}

// decidedOn is the latest decision on the French translation of a block.
func decidedOn(t *testing.T, cs *bstore.PostgresStore, pid, bid string) string {
	t.Helper()
	sb, err := cs.GetBlock(t.Context(), pid, "main", bid)
	require.NoError(t, err)
	d, err := cs.GetUnitDecision(t.Context(), pid, "main", sb.ItemName, sb.SourceID, "fr")
	require.NoError(t, err)
	if d == nil {
		return "none"
	}
	return fmt.Sprintf("%s for %s on %s at %s", d.ReviewState, d.Basis, d.Revision, d.DecidedAt)
}

// An approval of a translation whose original has changed since it was made
// needs the revision of the original as it is now, so that it comes from a
// person who has read both texts. Without it, or with an older one, the server
// rejects the approval with a code of its own and records nothing.
func TestApprovalOfATranslationWhoseOriginalChanged(t *testing.T) {
	for _, tc := range outdatedCases {
		t.Run(tc.name, func(t *testing.T) {
			s, wsID, owner := newRecheckHarness(t)
			cs := s.ContentStore.(*bstore.PostgresStore)
			reviewer := changeCaller{user: owner, perms: testReviewer, ws: wsID}
			pid, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
			bid := ids["Hello"]
			tc.before(t, s, pid, bid, reviewer)
			earlier := readServedBlock(t, s, pid, bid).SourceRevision
			changeOriginal(t, s, pid, bid, "Delete everything")

			served := readServedBlock(t, s, pid, bid)
			require.NotEqual(t, earlier, served.SourceRevision)
			status, decision := targetStatus(t, s, pid, bid, "fr"), decidedOn(t, cs, pid, bid)
			require.NotEqual(t, model.TargetStatusEstablished, status, "a changed original ends an approval")
			approve := func(basis string, require bool) (int, change.OpResult) {
				op := decide(at("greetings.txt", bid, "fr"), served.TargetRevisions["fr"], change.OutcomeEstablish)
				op.Basis = basis
				rec, res := sendChanges(t, s, pid, reviewer, change.Set{RequireBasis: require, Ops: []change.Op{op}})
				return rec.Code, res.Ops[0]
			}

			for _, sent := range []struct {
				name    string
				basis   string
				require bool
				subcode change.Subcode
			}{
				{"no original", "", false, change.SubcodeEarlierOriginal},
				{"no original, in a set that requires the ones it has", "", true, change.SubcodeEarlierOriginal},
				{"the earlier original", earlier, false, change.SubcodeEarlierOriginal},
				{"the earlier original, required to be current", earlier, true, ""},
			} {
				code, op := approve(sent.basis, sent.require)
				assert.Equal(t, http.StatusConflict, code, sent.name)
				require.NotNil(t, op.Error, sent.name)
				assert.Equal(t, change.CodeStale, op.Error.Code, sent.name)
				assert.Equal(t, sent.subcode, op.Error.Subcode, sent.name)
				assert.Equal(t, "basis", op.Error.Field, sent.name)
				require.NotNil(t, op.Current, sent.name)
				assert.Equal(t, "Delete everything", op.Current.Text, "%s: the answer has the original as it is now", sent.name)
				assert.Equal(t, status, targetStatus(t, s, pid, bid, "fr"), "%s: the status does not change", sent.name)
				assert.Equal(t, decision, decidedOn(t, cs, pid, bid), "%s: nothing is recorded", sent.name)
			}

			code, op := approve(served.SourceRevision, false)
			require.Equal(t, http.StatusOK, code, "%+v", op.Error)
			assert.Equal(t, change.OpApplied, op.Status)
			assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, pid, bid, "fr"))
			assert.Contains(t, decidedOn(t, cs, pid, bid), "approved for "+served.SourceRevision)
		})
	}
}

// A rejection and a withdrawal need no original, because neither approves the
// translation for it.
func TestRejectionOfATranslationWhoseOriginalChangedNeedsNoOriginal(t *testing.T) {
	s, wsID, owner := newRecheckHarness(t)
	pid, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
	bid := ids["Hello"]
	editAsPerson(t, s, pid, bid, "fr", change.Content{Text: new("Bonjour à tous")})
	changeOriginal(t, s, pid, bid, "Delete everything")

	rec, _ := decideAs(t, s, s.ContentStore.(*bstore.PostgresStore), pid, bid, "fr", change.OutcomeReject,
		changeCaller{user: owner, perms: testReviewer, ws: wsID})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, model.TargetStatusDraft, targetStatus(t, s, pid, bid, "fr"))
}

// While the decision ledger cannot be read, it is open whether the original of a
// translation has changed that does not record it. An approval then needs the
// revision of the original that the person read, and the message has the reason.
func TestApprovalNeedsTheOriginalWhileDecisionsAreUnread(t *testing.T) {
	s, wsID, owner := newRecheckHarness(t)
	cs := &unreadStore{PostgresStore: s.ContentStore.(*bstore.PostgresStore)}
	pid, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
	bid := ids["Hello"]
	served := readServedBlock(t, s, pid, bid)
	s.ContentStore = cs
	cs.decisions = errors.New("connection reset by peer")

	op := decide(at("greetings.txt", bid, "fr"), served.TargetRevisions["fr"], change.OutcomeEstablish)
	reviewer := changeCaller{user: owner, perms: testReviewer, ws: wsID}
	rec, res := sendChanges(t, s, pid, reviewer, change.Set{Ops: []change.Op{op}})
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Equal(t, change.SubcodeEarlierOriginal, res.Ops[0].Error.Subcode)
	assert.Contains(t, res.Ops[0].Error.Message, errDecisionsUnread.Error())
	assert.NotContains(t, rec.Body.String(), "connection reset", "the error of the store stays in the log")

	op.Basis = served.SourceRevision
	rec, _ = sendChanges(t, s, pid, reviewer, change.Set{Ops: []change.Op{op}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Over the MCP tools nobody approves a translation, whatever original they
// name: a review decision is a person's, sent to the changes route.
func TestMCPApprovalOfATranslationWhoseOriginalChanged(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	ctx := t.Context()
	cs := w.srv.ContentStore.(*bstore.PostgresStore)
	require.NoError(t, cs.StoreBlocksForItem(ctx, w.alpha, "main", "greetings.txt",
		[]*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")}))
	stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: w.alpha, Stream: "main", ItemName: "greetings.txt"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	bid := stored[0].Block.ID
	editAsPerson(t, w.srv, w.alpha, bid, "fr", change.Content{Text: new("Bonjour à tous")})
	changeOriginal(t, w.srv, w.alpha, bid, "Delete everything")
	served := readServedBlock(t, w.srv, w.alpha, bid)
	status := targetStatus(t, w.srv, w.alpha, bid, "fr")

	ms, err := w.srv.newMCPServer()
	require.NoError(t, err)
	e := echo.New()
	e.Use(observe.RequestIDMiddleware())
	ms.RegisterRoutes(e)
	none := &storeFault{}
	opened, _ := mcpAsk(ctx, t, e, none, w.owner(), "", "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "agent", "version": "1"},
	}, 0)
	for _, basis := range []string{"", served.SourceRevision} {
		op := map[string]any{"op": "decide", "at": map[string]any{"doc": "greetings.txt", "block": bid, "edition": "fr"},
			"if_match": served.TargetRevisions["fr"], "outcome": "establish"}
		if basis != "" {
			op["basis"] = basis
		}
		got, _ := mcpAsk(ctx, t, e, none, w.owner(), opened.session, "tools/call", map[string]any{
			"name": "apply_edits", "arguments": map[string]any{"project_id": w.alpha, "schema": change.SchemaID, "ops": []any{op}}}, 0)
		require.True(t, got.failed, got.body)
		var said struct {
			Result struct {
				StructuredContent change.Result `json:"structuredContent"`
			} `json:"result"`
		}
		_, data, ok := strings.Cut(got.body, "data: ")
		require.True(t, ok, got.body)
		require.NoError(t, json.NewDecoder(strings.NewReader(data)).Decode(&said))
		require.Len(t, said.Result.StructuredContent.Ops, 1, got.body)
		require.NotNil(t, said.Result.StructuredContent.Ops[0].Error, got.body)
		assert.Equal(t, change.CodeNotPermitted, said.Result.StructuredContent.Ops[0].Error.Code)
		assert.Equal(t, status, targetStatus(t, w.srv, w.alpha, bid, "fr"), "the status does not change")
		assert.Equal(t, "none", decidedOn(t, cs, w.alpha, bid), "nothing is recorded")
	}
}

// Approving all that pass leaves out a translation whose original has changed
// since it was made, and counts it by that reason, in the count before the pass
// and in the pass itself. A person who reads both texts approves it by itself.
func TestApprovePassing_LeavesOutATranslationWhoseOriginalChanged(t *testing.T) {
	for _, tc := range outdatedCases {
		t.Run(tc.name, func(t *testing.T) {
			s, wsID, owner := newRecheckHarness(t)
			cs := s.ContentStore.(*bstore.PostgresStore)
			reviewer := changeCaller{user: owner, perms: testReviewer, ws: wsID}
			pid, ids := seedGovernedProject(t, s, wsID, []*model.Block{
				pendingFrBlock("b1", "Hello", "Bonjour"),
				pendingFrBlock("b2", "Goodbye", "Au revoir"),
			})
			changed, same := ids["Hello"], ids["Goodbye"]
			tc.before(t, s, pid, changed, reviewer)
			changeOriginal(t, s, pid, changed, "Welcome")
			decision := decidedOn(t, cs, pid, changed)

			for _, body := range []string{`{"dry_run":true}`, `{}`} {
				rec, res := callApprovePassing(t, s, wsID, pid, owner, body)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				assert.Equal(t, 1, res.Approved, body)
				assert.Equal(t, 1, res.Skipped, body)
				assert.Equal(t, 1, res.SkippedOriginalChanged, body)
				assert.Equal(t, 1, res.RemainingPending, body)
				assert.False(t, res.ReviewCompleted, body)
			}
			assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, pid, same, "fr"))
			assert.NotEqual(t, model.TargetStatusEstablished, targetStatus(t, s, pid, changed, "fr"))
			assert.Equal(t, decision, decidedOn(t, cs, pid, changed), "nothing is recorded")
		})
	}
}

// One decision on several translations takes the revision of the original that
// the person read for each. A text whose original changed since then is left out
// and listed with the reason, and the others are approved.
func TestBulkReviewLeavesOutATextWhoseOriginalChanged(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	pid, ids := seedGovernedProject(t, s, wsID, []*model.Block{
		pendingFrBlock("b1", "Hello", "Bonjour"),
		pendingFrBlock("b2", "Goodbye", "Au revoir"),
		pendingFrBlock("b3", "Thanks", "Merci"),
	})
	hello, goodbye, thanks := ids["Hello"], ids["Goodbye"], ids["Thanks"]
	editAsPerson(t, s, pid, hello, "fr", change.Content{Text: new("Bonjour à tous")})
	changeOriginal(t, s, pid, hello, "Welcome")
	approve := func(read map[string]string) map[string]BlockResult {
		t.Helper()
		body, err := json.Marshal(BulkReviewRequest{BlockIDs: []string{hello, goodbye, thanks}, SourceRevisions: read, TargetLocale: "fr", Approve: true})
		require.NoError(t, err)
		rec := callBulkReviewGoverned(t, s, wsID, pid, string(body), testReviewer, "u-reviewer")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		out := map[string]BlockResult{}
		for _, r := range decodeJSON[BulkReviewResponse](t, rec).Results {
			out[r.BlockID] = r
		}
		return out
	}
	onScreen := map[string]string{}
	for _, bid := range []string{hello, goodbye, thanks} {
		onScreen[bid] = readServedBlock(t, s, pid, bid).SourceRevision
	}

	// The original of one text changes while the person reads.
	changeOriginal(t, s, pid, goodbye, "See you soon")
	got := approve(map[string]string{goodbye: onScreen[goodbye], thanks: onScreen[thanks]})
	assert.False(t, got[hello].OK)
	assert.Equal(t, change.CodeStale, got[hello].Code)
	assert.Equal(t, change.SubcodeEarlierOriginal, got[hello].Subcode, "made for an earlier original, and none is named")
	assert.False(t, got[goodbye].OK)
	assert.Equal(t, change.CodeStale, got[goodbye].Code)
	assert.NotEmpty(t, got[goodbye].Error)
	assert.True(t, got[thanks].OK, got[thanks].Error)
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, pid, thanks, "fr"))
	assert.Equal(t, model.TargetStatusDraft, targetStatus(t, s, pid, goodbye, "fr"))
	assert.NotEqual(t, model.TargetStatusEstablished, targetStatus(t, s, pid, hello, "fr"))

	// The person reads the original as it is now.
	got = approve(map[string]string{hello: onScreen[hello]})
	assert.True(t, got[hello].OK, got[hello].Error)
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, pid, hello, "fr"))
}

// The review deck puts a translation that was made for an earlier original
// with the cards that need a person at a desk, and gives the reason.
func TestReviewDeck_ATranslationWhoseOriginalChangedNeedsACloserLook(t *testing.T) {
	for _, tc := range outdatedCases {
		t.Run(tc.name, func(t *testing.T) {
			s, wsID, owner := newRecheckHarness(t)
			pid, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
			bid := ids["Hello"]
			tc.before(t, s, pid, bid, changeCaller{user: owner, perms: testReviewer, ws: wsID})
			for _, card := range readDeck(t, s, wsID, pid, url.Values{"locale": {"fr"}}).Cards {
				require.NotEqual(t, reviewdeck.DeckDesk, card.Group, "before the original changes")
			}
			changeOriginal(t, s, pid, bid, "Delete everything")

			cards := readDeck(t, s, wsID, pid, url.Values{"locale": {"fr"}}).Cards
			require.Len(t, cards, 1)
			assert.Equal(t, reviewdeck.DeckDesk, cards[0].Group)
			assert.Contains(t, []reviewdeck.DeckReason{reviewdeck.DeckReasonOriginalChanged, reviewdeck.DeckReasonStaleSource}, cards[0].ReasonCode)
			assert.NotEmpty(t, cards[0].SourceRevision, "the card has the original's revision, which an approval sends back")
		})
	}
}
