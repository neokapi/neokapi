package review_test

import (
	"context"
	"errors"
	"testing"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/review"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The gate is one answer asked from three places: the review endpoint, the bulk
// routes, and the sync worker. These are its rules on their own, without a
// store or a request in the way.

type policy struct {
	mode platauth.SoDMode
	err  error
}

func (p policy) GetSoDMode(context.Context, string) (platauth.SoDMode, error) {
	return p.mode, p.err
}

type authors struct {
	by      map[platstore.TargetRef]string
	credits map[platstore.TargetRef]platstore.TargetCredit
	err     error
}

func (a authors) LastTargetAuthors(_ context.Context, _, _ string, _, _ []string) (map[platstore.TargetRef]string, error) {
	return a.by, a.err
}

func (a authors) TargetCredits(_ context.Context, _, _ string, _, _ []string) (map[platstore.TargetRef]platstore.TargetCredit, error) {
	return a.credits, a.err
}

func permits(allowed ...string) func(string) bool {
	set := map[string]bool{}
	for _, l := range allowed {
		set[l] = true
	}
	return func(locale string) bool { return set[locale] }
}

func TestGateAllow(t *testing.T) {
	const actor = "u-1"
	wrote := authors{by: map[platstore.TargetRef]string{{BlockID: "b1", Locale: "fr"}: actor}}

	tests := []struct {
		name    string
		cfg     review.Config
		block   string
		locale  string
		wantErr string
	}{
		{
			name:   "a reviewer of the language may decide",
			cfg:    review.Config{Actor: actor, Permits: permits("fr")},
			block:  "b1",
			locale: "fr",
		},
		{
			name:    "another language is another permission",
			cfg:     review.Config{Actor: actor, Permits: permits("fr")},
			block:   "b1",
			locale:  "de",
			wantErr: venue.RefusedNoReviewPermission,
		},
		{
			name:    "a gate with no way to ask refuses",
			cfg:     review.Config{Actor: actor},
			block:   "b1",
			locale:  "fr",
			wantErr: venue.RefusedNoReviewPermission,
		},
		{
			name: "the policy refuses the decider their own writing",
			cfg: review.Config{
				Actor: actor, Permits: permits("fr"),
				Policy: policy{mode: platauth.SoDBlock}, Authors: wrote,
				BlockIDs: []string{"b1"}, Locales: []string{"fr"},
			},
			block:   "b1",
			locale:  "fr",
			wantErr: venue.RefusedSeparationOfDuties,
		},
		{
			name: "somebody else's writing is not a conflict",
			cfg: review.Config{
				Actor: "u-2", Permits: permits("fr"),
				Policy: policy{mode: platauth.SoDBlock}, Authors: wrote,
				BlockIDs: []string{"b1"}, Locales: []string{"fr"},
			},
			block:  "b1",
			locale: "fr",
		},
		{
			name: "a target the store attributes to nobody stays approvable",
			cfg: review.Config{
				Actor: actor, Permits: permits("fr"),
				Policy: policy{mode: platauth.SoDBlock}, Authors: authors{},
				BlockIDs: []string{"b1"}, Locales: []string{"fr"},
			},
			block:  "b1",
			locale: "fr",
		},
		{
			name: "a warning policy records the conflict and allows it",
			cfg: review.Config{
				Actor: actor, Permits: permits("fr"),
				Policy: policy{mode: platauth.SoDWarn}, Authors: wrote,
				BlockIDs: []string{"b1"}, Locales: []string{"fr"},
			},
			block:  "b1",
			locale: "fr",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, err := review.Open(t.Context(), tt.cfg)
			require.NoError(t, err)
			err = g.Allow(tt.block, tt.locale)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			refusal, ok := errors.AsType[review.Refusal](err)
			require.True(t, ok, "a refusal is typed so a caller can tell it from a failure to ask: %v", err)
			assert.Equal(t, tt.wantErr, refusal.Reason)
			assert.Equal(t, tt.locale, refusal.Locale)
		})
	}
}

// Withdrawing an approval is held to the review permission alone, as the web's
// un-review of an established target is. The separation-of-duties policy judges
// who may bless work; a withdrawal blesses nothing, so it is not asked.
func TestGateAllowWithdrawal(t *testing.T) {
	const actor = "u-1"
	wrote := authors{by: map[platstore.TargetRef]string{{BlockID: "b1", Locale: "fr"}: actor}}

	tests := []struct {
		name    string
		cfg     review.Config
		locale  string
		wantErr string
	}{
		{
			name:   "a reviewer of the language may withdraw",
			cfg:    review.Config{Actor: actor, Permits: permits("fr")},
			locale: "fr",
		},
		{
			name:    "another language is another permission",
			cfg:     review.Config{Actor: actor, Permits: permits("fr")},
			locale:  "de",
			wantErr: venue.RefusedEstablishedWithdrawal,
		},
		{
			name:    "a gate with no way to ask refuses",
			cfg:     review.Config{Actor: actor},
			locale:  "fr",
			wantErr: venue.RefusedEstablishedWithdrawal,
		},
		{
			name: "the author may withdraw the approval on their own writing",
			cfg: review.Config{
				Actor: actor, Permits: permits("fr"),
				Policy: policy{mode: platauth.SoDBlock}, Authors: wrote,
				BlockIDs: []string{"b1"}, Locales: []string{"fr"},
			},
			locale: "fr",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, err := review.Open(t.Context(), tt.cfg)
			require.NoError(t, err)
			err = g.AllowWithdrawal(tt.locale)
			if tt.wantErr == "" {
				require.NoError(t, err)
				assert.Zero(t, g.Violations(), "a withdrawal is no separation-of-duties question")
				return
			}
			refusal, ok := errors.AsType[review.Refusal](err)
			require.True(t, ok, "a refusal is typed so a caller can tell it from a failure to ask: %v", err)
			assert.Equal(t, tt.wantErr, refusal.Reason)
			assert.Equal(t, tt.locale, refusal.Locale)
		})
	}

	var nilGate *review.Gate
	require.Error(t, nilGate.AllowWithdrawal("fr"), "no gate is no permission")
}

// A policy that could not be read refuses the whole pass, whoever wrote the
// translation: the workspace may have it on.
func TestGateOpenRefusesAnUnreadablePolicy(t *testing.T) {
	unreachable := errors.New("unreachable")
	_, err := review.Open(t.Context(), review.Config{
		Actor: "u-1", Permits: permits("fr"),
		Policy: policy{err: unreachable}, Authors: authors{},
		BlockIDs: []string{"b1"}, Locales: []string{"fr"},
	})
	require.ErrorIs(t, err, unreachable)
}

// An authorship read that failed refuses the whole pass. Discarding the error
// would disable the four-eyes check rather than tighten it.
func TestGateOpenRefusesAnUnreadableAuthorship(t *testing.T) {
	_, err := review.Open(t.Context(), review.Config{
		Actor: "u-1", Permits: permits("fr"),
		Policy:   policy{mode: platauth.SoDBlock},
		Authors:  authors{err: errors.New("table unreachable")},
		BlockIDs: []string{"b1"}, Locales: []string{"fr"},
	})
	require.Error(t, err)
}

// The violation count is what a bulk pass files one record with, rather than
// one per block on a bus that drops what it cannot keep up with.
func TestGateCountsViolationsQuietly(t *testing.T) {
	filed := 0
	g, err := review.Open(t.Context(), review.Config{
		Actor: "u-1", Permits: permits("fr"),
		Policy: policy{mode: platauth.SoDWarn},
		Authors: authors{by: map[platstore.TargetRef]string{
			{BlockID: "b1", Locale: "fr"}: "u-1",
			{BlockID: "b2", Locale: "fr"}: "u-1",
		}},
		BlockIDs: []string{"b1", "b2"}, Locales: []string{"fr"},
		Record: func(string, platauth.SoDMode, int) { filed++ },
	})
	require.NoError(t, err)
	g.Quiet()
	require.NoError(t, g.Allow("b1", "fr"))
	require.NoError(t, g.Allow("b2", "fr"))
	assert.Equal(t, 2, g.Violations())
	assert.Zero(t, filed, "a quiet gate counts what it holds back from the bus")
	assert.Equal(t, platauth.SoDWarn, g.Mode())
}

// A permission that could not be resolved is not a permission that was denied.
func TestLanguagePermitsKeepsTheFailure(t *testing.T) {
	p := review.NewLanguagePermits(t.Context(), failingAuthority{}, review.Query{UserID: "u-1"})
	assert.False(t, p.Allows("fr"))
	require.Error(t, p.Err())
}

type failingAuthority struct{}

func (failingAuthority) GetSoDMode(context.Context, string) (platauth.SoDMode, error) {
	return platauth.SoDOff, nil
}

func (failingAuthority) AllowsLanguage(context.Context, review.Query) (bool, error) {
	return false, errors.New("auth store unreachable")
}

// The author a caller names answers for that question alone. The next one
// about the same target is answered by the author on record.
func TestGate_AnAuthorNamedForOneQuestionIsNotKept(t *testing.T) {
	g, err := review.Open(t.Context(), review.Config{
		Actor: "u-ada", BlockIDs: []string{"b1", "b2"}, Locales: []string{"fr"},
		Policy:  policy{mode: platauth.SoDBlock},
		Authors: authors{by: map[platstore.TargetRef]string{{BlockID: "b1", Locale: "fr"}: "u-ada"}},
		Permits: func(string) bool { return true },
	})
	require.NoError(t, err)
	require.NoError(t, g.AllowVariantBy("b1", "fr", "fr", "u-ben"))
	require.Error(t, g.Allow("b1", "fr"), "the record still names the actor")
	require.Error(t, g.AllowOwn("b2", "fr"))
	require.NoError(t, g.Allow("b2", "fr"), "nobody is on record for this one")
}

// A person credited with writing the revision a translation holds counts as
// its author beside the last writer, for that revision only.
func TestGateRefusesACreditedWriter(t *testing.T) {
	ref := platstore.TargetRef{BlockID: "b1", Locale: "fr"}
	open := func(t *testing.T, actor string) *review.Gate {
		t.Helper()
		g, err := review.Open(t.Context(), review.Config{
			Actor: actor, Permits: permits("fr"), Policy: policy{mode: platauth.SoDBlock},
			Authors: authors{
				by:      map[platstore.TargetRef]string{ref: "u-mover"},
				credits: map[platstore.TargetRef]platstore.TargetCredit{ref: {Revision: "r1", Authors: []string{"u-writer"}}},
			},
			BlockIDs: []string{"b1"}, Locales: []string{"fr"},
		})
		require.NoError(t, err)
		return g
	}
	reason := func(err error) string {
		refusal, ok := errors.AsType[review.Refusal](err)
		if !ok {
			return ""
		}
		return refusal.Reason
	}

	assert.Equal(t, venue.RefusedMovedOwnWork, reason(open(t, "u-writer").Allow("b1", "fr")))
	assert.Equal(t, venue.RefusedMovedOwnWork, reason(open(t, "u-writer").AllowRevisionBy("b1", "fr", "fr", "r1", "u-mover")))
	require.NoError(t, open(t, "u-writer").AllowRevisionBy("b1", "fr", "fr", "r2", "u-mover"), "the credit is for another revision")
	assert.Equal(t, venue.RefusedSeparationOfDuties, reason(open(t, "u-mover").Allow("b1", "fr")))
	require.NoError(t, open(t, "u-other").Allow("b1", "fr"))
}

// directing is a store that names the actor on every pair, and says which of
// them the actor directed rather than wrote.
type directing struct {
	authors
	directed map[platstore.TargetRef]bool
}

func (d directing) DirectedTargets(_ context.Context, _, _ string, _, _ []string) (map[platstore.TargetRef]bool, error) {
	return d.directed, nil
}

type soloPolicy struct {
	policy
	solo bool
}

func (p soloPolicy) SoleReviewer(context.Context, string, string) bool { return p.solo }

// A director may review the work they directed. Alone, or with the policy off,
// their approval decides it. In a team under warn or block it is a
// self-review a peer's approval decides. Work they wrote by hand is judged as
// before.
func TestGateSelfReview(t *testing.T) {
	const actor = "u-1"
	tool := platstore.TargetRef{BlockID: "b1", Locale: "fr"}
	hand := platstore.TargetRef{BlockID: "b2", Locale: "fr"}
	store := directing{
		by:       map[platstore.TargetRef]string{tool: actor, hand: actor},
		directed: map[platstore.TargetRef]bool{tool: true},
	}
	open := func(t *testing.T, mode platauth.SoDMode, solo bool) *review.Gate {
		t.Helper()
		g, err := review.Open(t.Context(), review.Config{
			Actor: actor, BlockIDs: []string{"b1", "b2"}, Locales: []string{"fr"},
			Policy: soloPolicy{policy{mode: mode}, solo}, Authors: store, Permits: permits("fr"),
		})
		require.NoError(t, err)
		return g
	}

	for _, mode := range []platauth.SoDMode{platauth.SoDWarn, platauth.SoDBlock} {
		t.Run("a team under "+string(mode), func(t *testing.T) {
			g := open(t, mode, false)
			var refusal review.Refusal
			require.ErrorAs(t, g.Allow("b1", "fr"), &refusal)
			assert.True(t, refusal.SelfReview, "the director's approval is a self-review")
			assert.Equal(t, venue.RefusedSelfReview, refusal.Reason)
			assert.False(t, g.SelfReviewDecided("b1", "fr"))
			assert.Zero(t, g.Violations(), "a self-review is no violation")
		})
	}

	t.Run("alone, the self-review decides", func(t *testing.T) {
		g := open(t, platauth.SoDBlock, true)
		require.NoError(t, g.Allow("b1", "fr"))
		assert.True(t, g.SelfReviewDecided("b1", "fr"))
		var refusal review.Refusal
		require.ErrorAs(t, g.Allow("b2", "fr"), &refusal, "hand-written work is still refused under block")
		assert.False(t, refusal.SelfReview)
	})

	t.Run("with the policy off, the approval decides", func(t *testing.T) {
		g := open(t, platauth.SoDOff, false)
		require.NoError(t, g.Allow("b1", "fr"))
		require.NoError(t, g.Allow("b2", "fr"))
	})

	t.Run("hand-written work in a team is judged as before", func(t *testing.T) {
		var refusal review.Refusal
		require.ErrorAs(t, open(t, platauth.SoDBlock, false).Allow("b2", "fr"), &refusal)
		assert.False(t, refusal.SelfReview)
		g := open(t, platauth.SoDWarn, false)
		require.NoError(t, g.Allow("b2", "fr"), "warn records and allows")
		assert.Equal(t, 1, g.Violations())
	})

	t.Run("a push's new revision is the pusher's to direct", func(t *testing.T) {
		var refusal review.Refusal
		require.ErrorAs(t, open(t, platauth.SoDWarn, false).AllowVariantDirected("b3", "fr", "fr", actor), &refusal)
		assert.True(t, refusal.SelfReview)
		require.NoError(t, open(t, platauth.SoDWarn, true).AllowVariantDirected("b3", "fr", "fr", actor))
	})
}

// A pusher credited with writing a revision by hand at another path is its
// author: the push that brought it here does not make it directed work.
func TestGateMovedOwnWorkBeforeDirection(t *testing.T) {
	ref := platstore.TargetRef{BlockID: "b1", Locale: "fr"}
	g, err := review.Open(t.Context(), review.Config{
		Actor: "u-writer", Permits: permits("fr"), Policy: soloPolicy{policy{mode: platauth.SoDBlock}, true},
		Authors: directing{
			authors: authors{
				by:      map[platstore.TargetRef]string{ref: "u-writer"},
				credits: map[platstore.TargetRef]platstore.TargetCredit{ref: {Revision: "r1", Authors: []string{"u-writer"}}},
			},
			directed: map[platstore.TargetRef]bool{ref: true},
		},
		BlockIDs: []string{"b1"}, Locales: []string{"fr"},
	})
	require.NoError(t, err)
	var refusal review.Refusal
	require.ErrorAs(t, g.AllowRevisionDirected("b1", "fr", "fr", "r1", "u-writer"), &refusal)
	assert.Equal(t, venue.RefusedMovedOwnWork, refusal.Reason)
	assert.False(t, refusal.SelfReview)
	assert.False(t, g.SelfReviewDecided("b1", "fr"))
	require.ErrorAs(t, g.Allow("b1", "fr"), &refusal)
	assert.Equal(t, venue.RefusedMovedOwnWork, refusal.Reason)

	// Another revision carries no credit: the direction decides, alone.
	require.NoError(t, g.AllowRevisionDirected("b1", "fr", "fr", "r2", "u-writer"))
	assert.True(t, g.SelfReviewDecided("b1", "fr"))
}
