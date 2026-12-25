package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

// nameless takes the names of the manager and the admin away, and returns the
// one name both are then shown by.
func nameless(t *testing.T, env *matrixEnv) string {
	t.Helper()
	for id, domain := range map[string]string{matrixManager: "one.example", matrixAdmin: "two.example"} {
		u, err := env.s.AuthStore.GetUser(t.Context(), id)
		require.NoError(t, err)
		u.Name, u.Email = "", "sam.k@"+domain
		require.NoError(t, env.s.AuthStore.UpdateUser(t.Context(), u))
	}
	shown := env.s.ledgerName(t.Context(), matrixManager)
	require.Equal(t, shown, env.s.ledgerName(t.Context(), matrixAdmin))
	require.NotEqual(t, matrixManager, shown)
	return shown
}

// recordedAs stores the operation r under the actor name it carries, in a
// segment stamped with pusher.
func recordedAs(t *testing.T, env *matrixEnv, f *matrixFixture, d *desktop, pusher platstore.Pusher, r contextop.Record) contextop.Record {
	t.Helper()
	r.Project = f.KeyA
	r, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), r)
	require.NoError(t, err)
	var ops []workspace.Op
	for _, op := range desktopOps(t, d, f.KeyA) {
		if op.ID == r.ID {
			ops = append(ops, op)
		}
	}
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	// A writer id belongs to whoever pushed under it first.
	writer := "mxstored"
	if pusher.Claim != "" {
		writer = "mxclaimed"
	}
	require.NoError(t, env.cs.PutContextObjects(t.Context(), f.A, pusher, []platstore.ContextObject{
		{Name: workspace.SegmentName(writer, r.ID), Data: data},
	}))
	return r
}

// byClaim stamps a segment pushed with a project's claim token, which names
// no member.
var byClaim = platstore.Pusher{Claim: "mx-claim"}

func personNamed(name string) optypes.Actor {
	return optypes.Actor{Kind: optypes.ActorPerson, Name: name}
}

func termRuleNamed(term string) optypes.Subject {
	return optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: term, Replacement: "use"}}
}

// The log records a person under a name, and the name of a member with none
// is read from their account. A decision recorded under a member's id stays
// theirs when they are shown under another name, and a member who shares that
// name is another person.
func TestContextDeck_AMemberWithoutANameStaysTheAuthor(t *testing.T) {
	stamps := map[string]platstore.Pusher{"by the member": {UserID: matrixManager}, "by a claim token": byClaim}
	has := func(deck contextDeckResponse, id string) bool {
		for _, c := range deck.Cards {
			if c.Item.ID == id {
				return true
			}
		}
		return false
	}

	for stamp, pusher := range stamps {
		t.Run("self-review/"+stamp, func(t *testing.T) {
			env := newMatrixEnv(t, backendPostgres)
			f := env.fixture(t)
			require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
			nameless(t, env)
			d := newDesktop(t, f.KeyA)
			rule := recordedAs(t, env, f, d, platstore.Pusher{UserID: matrixManager}, contextop.Record{
				Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"},
				Kind:  contextop.KindObserve, Subject: termRuleNamed("mx-directed"),
			})
			isRule := func(c contextDeckCard) bool { return c.Item.ID == rule.ID }
			card := deckCardWhere(t, deckAs(t, env, f, pManager), isRule)
			require.Equal(t, contextop.BasisSelfReview, card.Basis)

			recordedAs(t, env, f, d, pusher, contextop.Record{
				Actor: personNamed(matrixManager), Kind: contextop.KindAttest,
				Attest: &contextop.Attestation{
					Item: card.Item, Revision: card.Revision, Verdict: contextop.VerdictKeep, Basis: contextop.BasisSelfReview,
				},
			})
			assert.False(t, has(deckAs(t, env, f, pManager), rule.ID), "the member's card has moved to a peer")
			status, raw := keepAs(t, env, f, pManager, card)
			if status == http.StatusOK {
				var res contextDeckDecideResponse
				require.NoError(t, json.Unmarshal([]byte(raw), &res))
				assert.Equal(t, deckOutcomeSelfReviewed, res.Outcome)
			}
			assert.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, rule.ID), "a second keep of their own puts nothing in force")

			require.True(t, has(deckAs(t, env, f, pAdmin), rule.ID), "the card waits for a member of the same shown name")
			peer := deckCardWhere(t, deckAs(t, env, f, pAdmin), isRule)
			require.NotNil(t, peer.SelfReview)
			assert.Equal(t, contextop.BasisAgentAuthored, peer.Basis)
			status, raw = keepAs(t, env, f, pAdmin, peer)
			require.Equal(t, http.StatusOK, status, raw)
			assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID))
		})

		t.Run("own work/"+stamp, func(t *testing.T) {
			env := newMatrixEnv(t, backendPostgres)
			f := env.fixture(t)
			require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
			nameless(t, env)
			rule := recordedAs(t, env, f, newDesktop(t, f.KeyA), pusher, contextop.Record{
				Actor: personNamed(matrixManager), Kind: contextop.KindObserve, Subject: termRuleNamed("mx-own"),
			})
			isRule := func(c contextDeckCard) bool { return c.Item.ID == rule.ID }
			own := deckCardWhere(t, mineAs(t, env, f, pManager), isRule)
			assert.True(t, own.OwnWork)
			assert.Equal(t, keepRefusedOwnWork, own.KeepRefused)
			status, raw := keepAs(t, env, f, pManager, own)
			assert.NotEqual(t, http.StatusOK, status, raw)
			assert.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, rule.ID))

			require.True(t, has(deckAs(t, env, f, pAdmin), rule.ID), "another member of the same shown name reviews it")
			peer := deckCardWhere(t, deckAs(t, env, f, pAdmin), isRule)
			assert.Equal(t, contextop.BasisPeer, peer.Basis)
			status, raw = keepAs(t, env, f, pAdmin, peer)
			require.Equal(t, http.StatusOK, status, raw)
			assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID))
		})
	}
}

// A person's operation whose push names no member, under a name two members
// share, may be either's, so neither of them keeps it.
func TestContextDeck_ASharedNameWithNoMemberIsNobodysPeer(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	shown := nameless(t, env)
	rule := recordedAs(t, env, f, newDesktop(t, f.KeyA), byClaim, contextop.Record{
		Actor: personNamed(shown), Kind: contextop.KindObserve, Subject: termRuleNamed("mx-shared"),
	})
	for _, p := range []principalKind{pManager, pAdmin} {
		card := deckCardWhere(t, mineAs(t, env, f, p), func(c contextDeckCard) bool { return c.Item.ID == rule.ID })
		assert.Equal(t, keepRefusedOwnWork, card.KeepRefused)
		status, raw := keepAs(t, env, f, p, card)
		assert.NotEqual(t, http.StatusOK, status, raw)
	}
	assert.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, rule.ID))
}

// A name says nothing about whose id it is: a member who calls themselves by
// another member's id is still the author of what they push.
func TestContextDeck_AMemberNamedAfterAnotherStaysTheAuthor(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDBlock))
	u, err := env.s.AuthStore.GetUser(t.Context(), matrixManager)
	require.NoError(t, err)
	u.Name = matrixAdmin
	require.NoError(t, env.s.AuthStore.UpdateUser(t.Context(), u))
	rule := recordedAs(t, env, f, newDesktop(t, f.KeyA), platstore.Pusher{UserID: matrixManager}, contextop.Record{
		Actor: personNamed("asgeir"), Kind: contextop.KindObserve, Subject: termRuleNamed("mx-borrowed"),
	})
	card := deckCardWhere(t, mineAs(t, env, f, pManager), func(c contextDeckCard) bool { return c.Item.ID == rule.ID })
	assert.Equal(t, keepRefusedOwnWork, card.KeepRefused)
	status, raw := keepAs(t, env, f, pManager, card)
	assert.NotEqual(t, http.StatusOK, status, raw)
	assert.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, rule.ID))
}

// The card of a suggested term says everything a keep of it puts in force: a
// word to write reads as one, and a standing or a language, which the fields of
// a term rule have no place for, is stated in the card's text.
func TestContextDeck_ATermCardSaysWhatAKeepPutsInForce(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	d := newDesktop(t, f.KeyA)
	for _, tt := range []struct {
		name    string
		subject optypes.Subject
		term    *contextDeckTermRule
		text    string
	}{
		{"a word to write", optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Replacement: "mx-write"}},
			&contextDeckTermRule{Replacement: "mx-write"}, ""},
		{"a word to avoid", optypes.Subject{Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Term: "mx-avoid"}},
			&contextDeckTermRule{Term: "mx-avoid"}, ""},
		{"an accepted word in another language", optypes.Subject{
			Kind: optypes.SubjectTerm, Term: &coreprofile.TermRule{Replacement: "mx-accept"},
			Entry: &optypes.TermEntry{Status: model.TermAdmitted, Locale: "nb"}, Text: "Seen in the help pages.",
		}, nil, "In nb, accept mx-accept. Seen in the help pages."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rule := recordedAs(t, env, f, d, platstore.Pusher{UserID: matrixManager}, contextop.Record{
				Actor: optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"}, Kind: contextop.KindObserve, Subject: tt.subject,
			})
			card := deckCardWhere(t, deckAs(t, env, f, pAdmin), func(c contextDeckCard) bool { return c.Item.ID == rule.ID })
			assert.Equal(t, deckKindTermRule, card.Kind)
			assert.Equal(t, tt.term, card.Term)
			assert.Equal(t, tt.text, card.Text)
			status, raw := keepAs(t, env, f, pAdmin, card)
			require.Equal(t, http.StatusOK, status, raw)
			assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID))
		})
	}
}
