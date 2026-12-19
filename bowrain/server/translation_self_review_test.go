package server

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/model"
)

// In a team under a warn or block policy, a reviewer's approval of a
// translation an agent wrote for them is a self-review: it moves no rung, the
// translation leaves their deck, another reviewer sees who self-reviewed it,
// and that reviewer's approval decides it. With the policy off, the
// reviewer's approval decides.
func TestReviewApproveOfDirectedWorkIsASelfReviewInATeam(t *testing.T) {
	for _, mode := range []platauth.SoDMode{platauth.SoDOff, platauth.SoDWarn, platauth.SoDBlock} {
		t.Run(string(mode), func(t *testing.T) {
			s, wsID, _ := newRecheckHarness(t)
			require.NoError(t, s.AuthStore.SetSoDMode(context.Background(), wsID, mode))
			require.NoError(t, s.AuthStore.CreateUser(t.Context(), &platauth.User{ID: "u-reviewer", Email: "ada@example.com", Name: "Ada"}))
			projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
			bid := ids["Hello"]
			writeTarget(t, s, projID, bid, "u-reviewer", "Bonjour à tous", model.Origin{Kind: model.OriginAgent, Engine: "Claude"})

			if mode != platauth.SoDOff {
				before := readDeck(t, s, wsID, projID, url.Values{"locale": {"fr"}})
				require.Len(t, before.Cards, 1)
				assert.False(t, before.Cards[0].OwnWork, "the card offers the approval that records the self-review")
			}

			snapshot, stop := collectEvents(t, s)
			defer stop()
			rec := callReviewBlockGoverned(t, s, wsID, projID, bid, approveBody("fr"), testReviewer, "u-reviewer")
			if mode == platauth.SoDOff {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, projID, bid, "fr"), "with the policy off the reviewer decides")
				return
			}
			assert.Contains(t, rec.Body.String(), `"code":"self_reviewed"`, rec.Body.String())
			assert.Equal(t, model.TargetStatusDraft, targetStatus(t, s, projID, bid, "fr"), "a self-review moves no rung")
			require.Eventually(t, func() bool {
				ev, ok := findEvent(snapshot(), platev.EventType(eventTranslationSelfReview))
				return ok && ev.Data["actor"] == "u-reviewer" && ev.Data["mode"] == string(mode) && ev.Data["decides"] == "false"
			}, 2*time.Second, 20*time.Millisecond, "every self-review is audited")
			_, violated := findEvent(snapshot(), platev.EventType("sod.violation"))
			assert.False(t, violated, "a self-review is not a violation")

			own := readDeck(t, s, wsID, projID, url.Values{"locale": {"fr"}})
			assert.Empty(t, own.Cards, "the self-reviewed translation waits for a peer")

			peer := deckCall(t, s, s.HandleGetReviewDeck, wsID, projID, "", "u-other", testReviewer, nil, url.Values{"locale": {"fr"}})
			require.Equal(t, http.StatusOK, peer.Code, peer.Body.String())
			deck := decodeJSON[reviewDeckResponse](t, peer)
			require.Len(t, deck.Cards, 1)
			require.NotNil(t, deck.Cards[0].SelfReview, "the peer sees who self-reviewed it")
			assert.Equal(t, "Ada", deck.Cards[0].SelfReview.By)

			mine := deckCall(t, s, s.HandleListPendingReview, wsID, projID, "", "u-reviewer", testReviewer, nil, url.Values{"locale": {"fr"}})
			require.Equal(t, http.StatusOK, mine.Code, mine.Body.String())
			assert.Empty(t, decodeJSON[pendingReviewResponse](t, mine).Entries, "the queue leaves it to a peer too")
			queue := deckCall(t, s, s.HandleListPendingReview, wsID, projID, "", "u-other", testReviewer, nil, url.Values{"locale": {"fr"}})
			require.Equal(t, http.StatusOK, queue.Code, queue.Body.String())
			entries := decodeJSON[pendingReviewResponse](t, queue).Entries
			require.Len(t, entries, 1)
			require.NotNil(t, entries[0].SelfReview, "the peer's queue names who self-reviewed it")
			assert.Equal(t, "Ada", entries[0].SelfReview.By)

			rec = callReviewBlockGoverned(t, s, wsID, projID, bid, approveBody("fr"), testReviewer, "u-other")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, projID, bid, "fr"), "the peer's approval decides")
		})
	}
}

// The workspace's only reviewer approves the work they directed under the
// block policy: their self-review decides it, and the audit trail records it
// as one. Work they wrote by hand is still refused.
func TestReviewApproveOfDirectedWorkDecidesForTheOnlyReviewer(t *testing.T) {
	s, wsID, owner := newRecheckHarness(t)
	require.NoError(t, s.AuthStore.SetSoDMode(context.Background(), wsID, platauth.SoDBlock))
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{
		pendingFrBlock("b1", "Hello", "Bonjour"),
		pendingFrBlock("b2", "Bye", "Au revoir"),
	})
	writeTarget(t, s, projID, ids["Hello"], owner, "Bonjour à tous", model.Origin{Kind: model.OriginAI, Engine: "Claude"})
	writeTarget(t, s, projID, ids["Bye"], owner, "Salut", model.Origin{Kind: model.OriginHuman})

	snapshot, stop := collectEvents(t, s)
	defer stop()
	rec := callReviewBlockGoverned(t, s, wsID, projID, ids["Hello"], approveBody("fr"), testReviewer, owner)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, projID, ids["Hello"], "fr"))
	require.Eventually(t, func() bool {
		ev, ok := findEvent(snapshot(), platev.EventType(eventTranslationSelfReview))
		return ok && ev.Data["actor"] == owner && ev.Data["decides"] == "true"
	}, 2*time.Second, 20*time.Millisecond, "the deciding self-review is audited")

	rec = callReviewBlockGoverned(t, s, wsID, projID, ids["Bye"], approveBody("fr"), testReviewer, owner)
	assert.NotEqual(t, http.StatusOK, rec.Code, "hand-written work is refused under block")
	assert.Contains(t, rec.Body.String(), sodRefusal)
	assert.Equal(t, model.TargetStatusDraft, targetStatus(t, s, projID, ids["Bye"], "fr"))
}

// A translation a connector fetch wrote names nobody, whoever wrote what it
// replaced: nobody self-reviews it, and anyone with review permission decides
// it, under the block policy too.
func TestReviewApproveOfFetchedWordingIsNobodysWork(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	require.NoError(t, s.AuthStore.SetSoDMode(context.Background(), wsID, platauth.SoDBlock))
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
	bid := ids["Hello"]
	writeTarget(t, s, projID, bid, "u-reviewer", "Salut", model.Origin{Kind: model.OriginHuman})
	writeTarget(t, s, projID, bid, "", "Bonjour à tous", model.Origin{Kind: model.OriginHuman})

	deck := readDeck(t, s, wsID, projID, url.Values{"locale": {"fr"}})
	require.Len(t, deck.Cards, 1)
	rec := callReviewBlockGoverned(t, s, wsID, projID, bid, approveBody("fr"), testReviewer, "u-reviewer")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, projID, bid, "fr"))
}

// A bulk approval of translations the caller directed, in a team under the
// default warn policy, records each as the caller's self-review, once, and
// leaves it for another member.
func TestApprovePassing_RecordsSelfReviewsOfDirectedWork(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{
		pendingFrBlock("b1", "Hello", "Bonjour"),
		pendingFrBlock("b2", "Bye", "Au revoir"),
	})
	writeTarget(t, s, projID, ids["Hello"], "u-director", "Bonjour à tous", model.Origin{Kind: model.OriginAI, Engine: "Claude"})

	snapshot, stop := collectEvents(t, s)
	defer stop()
	rec := approvePassingAs(t, s, wsID, projID, "u-director", `{"coauthored":"mine"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	res := decodeJSON[ApprovePassingResponse](t, rec)
	assert.Equal(t, 0, res.Approved, "%+v", res)
	assert.Equal(t, 1, res.SelfReviewed, "%+v", res)
	assert.Equal(t, 0, res.SkippedSelfAuthored, "a self-review is not a refusal")
	assert.Equal(t, model.TargetStatusDraft, targetStatus(t, s, projID, ids["Hello"], "fr"))
	require.Eventually(t, func() bool {
		ev, ok := findEvent(snapshot(), platev.EventType(eventTranslationSelfReview))
		return ok && ev.Data["count"] == "1" && ev.Data["decides"] == "false"
	}, 2*time.Second, 20*time.Millisecond, "the pass's self-reviews are audited")

	rec = approvePassingAs(t, s, wsID, projID, "u-director", `{"coauthored":"mine"}`)
	assert.Equal(t, 0, decodeJSON[ApprovePassingResponse](t, rec).SelfReviewed, "a self-review at the same wording is recorded once")

	rec = approvePassingAs(t, s, wsID, projID, "u-other", `{"coauthored":"agent"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, decodeJSON[ApprovePassingResponse](t, rec).Approved, "another member's approval decides it")
	assert.Equal(t, model.TargetStatusEstablished, targetStatus(t, s, projID, ids["Hello"], "fr"))
}
