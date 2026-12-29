package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bevent "github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// pAdminToken is an API token of the admin's own, with all their rights.
const pAdminToken principalKind = "admin-token"

// A reviewer keeps an item they wrote, and one no record names an author for,
// where the separation-of-duties policy is off or warns. Under block another
// person keeps it, and a policy that is not known counts as block. The owner who
// decides alone keeps it under every policy.
func TestContextDeckCardJudge_AnItemWithoutAPeer(t *testing.T) {
	const manages = platauth.PermManageTerms
	own, unknown := contextDeckAuthor{Kind: "person", userID: "u1"}, contextDeckAuthor{Kind: "person"}
	signedIn := func(sod platauth.SoDMode) deckReviewer {
		return deckReviewer{userID: "u1", name: "Ada", perms: manages, sod: sod, person: true, signedIn: true}
	}
	with := func(rv deckReviewer, change func(*deckReviewer)) deckReviewer { change(&rv); return rv }
	for _, tt := range []struct {
		name     string
		rv       deckReviewer
		card     contextDeckCard
		approves bool
		// ownBasis and unknownBasis are the grounds of the keep, empty where none
		// is offered.
		ownBasis, unknownBasis contextop.ReviewBasis
	}{
		{name: "off", rv: signedIn(platauth.SoDOff), ownBasis: contextop.BasisSelfWarned, unknownBasis: contextop.BasisUnknownAuthor},
		{name: "warn", rv: signedIn(platauth.SoDWarn), ownBasis: contextop.BasisSelfWarned, unknownBasis: contextop.BasisUnknownAuthor},
		{name: "block", rv: signedIn(platauth.SoDBlock)},
		{name: "a policy that is not known", rv: signedIn("")},
		{name: "alone, off", rv: with(signedIn(platauth.SoDOff), func(rv *deckReviewer) { rv.solo = true }),
			ownBasis: contextop.BasisSoloOwner, unknownBasis: contextop.BasisSoloOwner},
		{name: "alone, block", rv: with(signedIn(platauth.SoDBlock), func(rv *deckReviewer) { rv.solo = true }),
			ownBasis: contextop.BasisSoloOwner, unknownBasis: contextop.BasisSoloOwner},
		{name: "an API token of their own", rv: with(signedIn(platauth.SoDOff), func(rv *deckReviewer) { rv.signedIn = false })},
		{name: "a tool", rv: with(signedIn(platauth.SoDOff), func(rv *deckReviewer) { rv.person, rv.signedIn = false, false })},
		{name: "somebody who may not decide it", rv: with(signedIn(platauth.SoDOff), func(rv *deckReviewer) { rv.perms = platauth.PermViewContent | platauth.PermTranslate })},
		{name: "a change that waits for approval", rv: signedIn(platauth.SoDOff), approves: true},
		{name: "a change that needs a second person", rv: signedIn(platauth.SoDOff), card: contextDeckCard{secondPerson: true}},
		{name: "a contested item", rv: signedIn(platauth.SoDOff), card: contextDeckCard{Status: string(optypes.StatusContested)},
			ownBasis: contextop.BasisSelfWarned, unknownBasis: contextop.BasisUnknownAuthor},
	} {
		for _, by := range []struct {
			name    string
			author  contextDeckAuthor
			basis   contextop.ReviewBasis
			refused string
		}{
			{"their own", own, tt.ownBasis, keepRefusedOwnWork},
			{"unknown author", unknown, tt.unknownBasis, keepRefusedUnknownAuthor},
		} {
			t.Run(tt.name+"/"+by.name, func(t *testing.T) {
				card := tt.card
				card.Kind, card.Author = deckKindTermRule, by.author
				if tt.approves {
					card.waiting = []string{"op-1"}
					if by.author.userID != "" {
						card.waitingBy = []string{by.author.userID}
					}
				}
				card.judge(tt.rv, manages, true, true, true)
				assert.Equal(t, by.basis, card.Basis)
				assert.Equal(t, by.author.userID != "", card.OwnWork)
				contested := card.Status == string(optypes.StatusContested)
				assert.Equal(t, by.basis != "" && !contested, slices.Contains(card.Actions, deckActionKeep), card.Actions)
				switch {
				case contested:
					assert.Equal(t, keepRefusedContested, card.KeepRefused)
				case by.basis == "":
					assert.Equal(t, by.refused, card.KeepRefused)
				default:
					assert.Empty(t, card.KeepRefused)
				}
			})
		}
	}
}

// Two members decide about terms and voices. One of them keeps a term of their
// own and a voice rule without a known author where the policy is off or warns.
// The log, the feed and the audit log state whose item was kept, and the review
// inbox counts what may be kept. Under block none of it is offered, and the other
// member keeps the term.
func TestContextDeck_AMemberKeepsAnItemWithoutAPeer(t *testing.T) {
	const term = "mx halyard"
	for _, mode := range []platauth.SoDMode{platauth.SoDOff, platauth.SoDWarn, platauth.SoDBlock} {
		t.Run(string(mode), func(t *testing.T) {
			env, f := writerEnv(t)
			require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", mode))
			env.s.ActivityStore = bstore.NewActivityStore(env.cs.SQLDB())
			recorder := bevent.NewActivityRecorder(env.s.ActivityStore, env.s.EventBus,
				bevent.WithProjectWorkspaces(&contentStoreWorkspaceResolver{store: env.s.ContentStore}))
			t.Cleanup(recorder.Close)
			_, token, err := env.s.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
				UserID: matrixAdmin, WorkspaceID: "test-ws", Name: "a script", ScopesJSON: `["*"]`,
			})
			require.NoError(t, err)
			env.bearer[pAdminToken] = token

			env.ask(t, pAdmin, f, http.MethodPost, "/concepts", AddConceptRequest{ProjectID: f.A, Definition: "a rope", Terms: []TermInfoResponse{
				{Text: term, Locale: "en", Status: string(model.TermAdmitted)},
			}}, nil)
			// The log has no write of this voice, so its rules have no known author.
			voice := harbour()
			require.NoError(t, env.s.voiceIn("test-ws").CreateProfile(t.Context(), &voice))
			require.NoError(t, env.cs.CreateCollection(t.Context(), &platstore.Collection{
				ProjectID: f.A, Name: "docs", Kind: platstore.CollectionUploaded, ItemLabel: "file", Stream: "main",
				ConnectorConfig: map[string]string{coreprofile.PropertyProfileID: voice.ID},
			}))

			own := func(p principalKind) contextDeckCard { return conceptCard(t, mineOrDeck(t, env, f, p), term) }
			rule := func(p principalKind) contextDeckCard {
				card := env.voiceCard(t, f, p, ruleSynergy)
				require.True(t, card.Author.unnamed(), "%+v", card.Author)
				return card
			}
			waiting := func(p principalKind) int {
				status, raw := env.send(t, p, f, http.MethodGet, "/api/v1/auth/me/review", nil)
				require.Equal(t, http.StatusOK, status, string(raw))
				var inbox reviewInboxResponse
				require.NoError(t, json.Unmarshal(raw, &inbox))
				for _, e := range inbox.Context {
					if e.Project == f.A {
						return e.Waiting
					}
				}
				return 0
			}
			snapshot, stop := collectEvents(t, env.s)
			defer stop()

			// An API token gets no keep under any policy.
			for _, card := range []contextDeckCard{own(pAdminToken), rule(pAdminToken)} {
				assert.NotContains(t, card.Actions, deckActionKeep)
				status, raw := keepAs(t, env, f, pAdminToken, card)
				assert.Equal(t, http.StatusForbidden, status, raw)
			}

			if mode == platauth.SoDBlock {
				assert.Equal(t, keepRefusedOwnWork, own(pAdmin).KeepRefused)
				assert.Equal(t, keepRefusedUnknownAuthor, rule(pAdmin).KeepRefused)
				assert.Zero(t, waiting(pAdmin))
				for _, card := range []contextDeckCard{own(pAdmin), rule(pAdmin)} {
					assert.NotContains(t, card.Actions, deckActionKeep)
					status, raw := keepAs(t, env, f, pAdmin, card)
					assert.Equal(t, http.StatusForbidden, status, raw)
					assert.Contains(t, raw, deckCodeNotOffered)
				}
				peers := conceptCard(t, deckAs(t, env, f, pOwner), term)
				assert.Equal(t, contextop.BasisPeer, peers.Basis)
				status, raw := keepAs(t, env, f, pOwner, peers)
				require.Equal(t, http.StatusOK, status, raw)
				assert.Empty(t, selfReviews(snapshot))

				// Their own item stays theirs to take back.
				env.ask(t, pAdmin, f, http.MethodPost, "/concepts", AddConceptRequest{ProjectID: f.A, Definition: "a hook", Terms: []TermInfoResponse{
					{Text: "mx shackle", Locale: "en", Status: string(model.TermAdmitted)},
				}}, nil)
				theirs := conceptCard(t, mineOrDeck(t, env, f, pAdmin), "mx shackle")
				assert.True(t, theirs.OwnWork)
				assert.NotContains(t, theirs.Actions, deckActionKeep)
				require.Contains(t, theirs.Actions, deckActionReject)
				status, body := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/deck/decide", contextDeckDecideRequest{
					Item: theirs.Item, Revision: theirs.Revision, BaseRevision: theirs.BaseRevision, Action: deckActionReject,
				})
				require.Equal(t, http.StatusOK, status, string(body))
				return
			}

			require.Equal(t, 5, waiting(pAdmin), "their term and the four rules of the voice")
			for _, k := range []struct {
				card  contextDeckCard
				basis contextop.ReviewBasis
			}{{own(pAdmin), contextop.BasisSelfWarned}, {rule(pAdmin), contextop.BasisUnknownAuthor}} {
				assert.Equal(t, k.basis, k.card.Basis)
				assert.Empty(t, k.card.KeepRefused)
				status, raw := keepAs(t, env, f, pAdmin, k.card)
				require.Equal(t, http.StatusOK, status, raw)
				kept := env.attested(t, f, k.card.Item.ID)
				assert.Equal(t, k.basis, kept.Attest.Basis, "the log states whose item it was")
				assert.Equal(t, k.card.Revision, kept.Attest.Revision)
			}
			assert.Equal(t, 3, waiting(pAdmin))
			for _, c := range deckAs(t, env, f, pOwner).Cards {
				assert.NotEqual(t, term, firstTerm(c), "the keep counts for everybody")
			}

			// Events arrive in the order they were published.
			env.s.EventBus.Publish(platev.Event{Type: "test.after"})
			require.Eventually(t, func() bool { _, ok := findEvent(snapshot(), "test.after"); return ok }, 5*time.Second, 10*time.Millisecond)
			var bases []string
			for _, ev := range selfReviews(snapshot) {
				assert.Equal(t, matrixAdmin, ev.Data["actor"])
				assert.Equal(t, string(mode), ev.Data["mode"])
				bases = append(bases, ev.Data["basis"])
			}
			assert.ElementsMatch(t, []string{string(contextop.BasisSelfWarned), string(contextop.BasisUnknownAuthor)}, bases)
			conflicts := 0
			for _, ev := range snapshot() {
				if ev.Type == "sod.violation" {
					conflicts++
				}
			}
			assert.Equal(t, map[platauth.SoDMode]int{platauth.SoDWarn: 1}[mode], conflicts, "a warning is recorded for their own item, as for a translation")

			// Close returns once every event already delivered is filed.
			recorder.Close()
			_, feed := getFeed(t, env.s, env.bearer[pViewer], f.A, nil)
			var told []string
			for _, e := range feed.Entries {
				if e.ReviewBasis != "" {
					assert.False(t, e.ApprovedAlone)
					told = append(told, e.ReviewBasis)
				}
			}
			assert.ElementsMatch(t, bases, told)
		})
	}
}

// A suggested word rule changes what the checks report, so its author never keeps
// it, whatever the policy is. Another member does.
func TestContextDeck_AWordRuleOfTheirOwnNeedsASecondPerson(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDOff))
	rule := recordedAs(t, env, f, newDesktop(t, f.KeyA), platstore.Pusher{UserID: matrixAdmin}, contextop.Record{
		Actor: personNamed(matrixAdmin), Kind: contextop.KindObserve, Subject: termRuleNamed("mx-bulwark"),
	})
	isRule := func(c contextDeckCard) bool { return c.Item.ID == rule.ID }
	own := deckCardWhere(t, mineAs(t, env, f, pAdmin), isRule)
	assert.Equal(t, keepRefusedOwnWork, own.KeepRefused)
	status, raw := keepAs(t, env, f, pAdmin, own)
	assert.Equal(t, http.StatusForbidden, status, raw)
	assert.Equal(t, optypes.StatusSuggested, env.ruleStatus(t, f.A, rule.ID))

	status, raw = keepAs(t, env, f, pManager, deckCardWhere(t, deckAs(t, env, f, pManager), isRule))
	require.Equal(t, http.StatusOK, status, raw)
	assert.Equal(t, optypes.StatusEstablished, env.ruleStatus(t, f.A, rule.ID))
}

// The author of a proposed term keeps it where it adds a term. Where it would
// change a rule in force, another member keeps it.
func TestContextDeck_AProposedTermOfTheirOwn(t *testing.T) {
	for _, tt := range []struct {
		name  string
		also  []termtypes.Term
		keeps bool
	}{
		{name: "adds a term", keeps: true},
		{name: "beside a term to avoid", also: []termtypes.Term{{Text: "mx hawser old", Locale: "en", Status: model.TermForbidden}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env, f := writerEnv(t)
			require.NoError(t, env.s.AuthStore.SetSoDMode(t.Context(), "test-ws", platauth.SoDOff))
			const term = "mx hawser"
			env.mergeOps(t, pAdmin, pOwner, f, map[string]any{"op": knowledge.OpConceptCreate, "payload": knowledge.ConceptCreatePayload{Concept: termtypes.Concept{
				ID: "c-mx-hawser", ProjectID: f.A, Definition: "a thick rope",
				Terms: append([]termtypes.Term{{Text: term, Locale: "en", Status: model.TermProposed}}, tt.also...),
			}}})
			card := conceptCard(t, mineOrDeck(t, env, f, pAdmin), term)
			require.True(t, card.Proposed)
			require.True(t, card.OwnWork)
			status, raw := keepAs(t, env, f, pAdmin, card)
			if !tt.keeps {
				assert.Equal(t, keepRefusedOwnWork, card.KeepRefused)
				assert.Equal(t, http.StatusForbidden, status, raw)
				assert.Equal(t, string(model.TermProposed), env.termStatus(t, "c-mx-hawser"))
				status, raw = keepAs(t, env, f, pManager, conceptCard(t, deckAs(t, env, f, pManager), term))
			}
			require.Equal(t, http.StatusOK, status, raw)
			assert.Equal(t, string(model.TermPreferred), env.termStatus(t, "c-mx-hawser"))
		})
	}
}

// mineOrDeck is every card a principal reads: their working deck, and what they
// wrote and may not keep.
func mineOrDeck(t *testing.T, env *matrixEnv, f *matrixFixture, p principalKind) contextDeckResponse {
	t.Helper()
	deck := deckAs(t, env, f, p)
	deck.Cards = append(deck.Cards, mineAs(t, env, f, p).Cards...)
	return deck
}

func firstTerm(c contextDeckCard) string {
	if len(c.Terms) == 0 {
		return ""
	}
	return c.Terms[0].Text
}

// attested is the last attestation of item in project A's log.
func (env *matrixEnv) attested(t *testing.T, f *matrixFixture, item string) contextop.Record {
	t.Helper()
	ledger, err := env.s.ContextLedger(t.Context(), f.A, LedgerMember{UserID: matrixOwner})
	require.NoError(t, err)
	records, err := ledger.Records(t.Context(), contextop.Filter{Kinds: []contextop.Kind{contextop.KindAttest}})
	require.NoError(t, err)
	for _, r := range slices.Backward(records) {
		if r.Attest.Item.ID == item {
			return r
		}
	}
	require.FailNow(t, "no attestation of "+item)
	return contextop.Record{}
}
