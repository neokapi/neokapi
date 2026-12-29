package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/host/screens/screentypes"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// guests is the form of "client" that a rule asking for "guest" offers.
var guests = screentypes.FormOfferDTO{Word: "client", Form: "clients", Replacement: "guests"}

// seedClients is the parity project with a page about clients and an agent's
// suggestion to write "guest", which it returns the id of. The suggestion avoids
// "client", or the words given.
func seedClients(t *testing.T, e *echo.Echo, cs platstore.ContentStore, avoid ...string) (pid, suggested string) {
	t.Helper()
	if len(avoid) == 0 {
		avoid = []string{"client"}
	}
	pid = seedDecideParity(t, e, cs)
	require.NoError(t, cs.StoreItem(t.Context(), pid, "main", &platstore.Item{Name: "docs/clients.md", Format: "markdown", ItemType: "file"}))
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), pid, "main", "docs/clients.md", []*model.Block{
		model.NewBlock("docs/clients.md#0", "Ask the client."),
		model.NewBlock("docs/clients.md#1", "Two clients wait."),
	}))
	d := newDesktop(t, "prj_decideparityaaaaaaaa")
	r, err := contextop.NewLedger(d.ws, nil).Append(t.Context(), contextop.Record{
		Project: d.key, Kind: contextop.KindObserve,
		Actor:   optypes.Actor{Kind: optypes.ActorAgent, Name: "claude-code", Session: "s-1"},
		Subject: optypes.Subject{Kind: optypes.SubjectTerm, Term: &profile.TermRule{Term: avoid[0], Forms: avoid[1:], Replacement: "guest"}},
	})
	require.NoError(t, err)
	remote := &routeRemote{h: e, base: "/api/v1/ws/" + pid + "/context/objects"}
	require.NoError(t, remote.Put(t.Context(), d.push(t)...))
	return pid, r.ID
}

// keptTerm is the rule the ledger's one keep of target has.
func keptTerm(t *testing.T, srv *Server, pid, target string) profile.TermRule {
	t.Helper()
	ledger, err := srv.ContextLedger(t.Context(), pid, LedgerMember{UserID: "member-a"})
	require.NoError(t, err)
	records, err := ledger.Records(t.Context(), contextop.Filter{})
	require.NoError(t, err)
	for _, r := range records {
		if r.ID == target {
			require.Equal(t, optypes.StatusEstablished, r.Status)
			rule, ok := r.Subject.Rule()
			require.True(t, ok)
			return rule
		}
	}
	require.FailNow(t, "no such rule", target)
	return profile.TermRule{}
}

// A question shows the other forms of the words it avoids, with what keeping
// the rule with them does. Its own consequence stays that of the word alone.
func TestRulesDecide_OffersWordForms_SQLite(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, tb := deckSQLiteServerWithTerms(t, caller)
	pid, id := seedClients(t, e, cs)

	question := func() screentypes.RuleDecisionDTO {
		t.Helper()
		for _, d := range readDecideView(t, e, pid).Decisions {
			if d.ID == id {
				return d
			}
		}
		require.FailNow(t, "the suggestion is not asked about")
		return screentypes.RuleDecisionDTO{}
	}
	d := question()
	assert.Contains(t, d.Consequence, `"client" becomes a finding in 1 block`)
	assert.Equal(t, 1, d.Reported.Blocks)
	require.NotNil(t, d.Also)
	assert.Equal(t, []screentypes.FormOfferDTO{guests}, d.Also.Forms)
	assert.Contains(t, d.Also.Consequence, `"client" or "clients" becomes a finding in 2 blocks`)
	assert.Equal(t, 2, d.Also.Reported.Blocks)

	consequence := func(body any) (out screentypes.RuleConsequenceDTO) {
		t.Helper()
		require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide/consequence", body, &out))
		return out
	}
	alone := consequence(map[string]any{"id": id})
	assert.Equal(t, d.Consequence, alone.Consequence)
	assert.Equal(t, d.Also, alone.Also, "the forms to offer come with the consequence of the word alone")
	with := consequence(ruleConsequenceRequest{ID: id, WordForms: []screentypes.FormOfferDTO{guests}})
	assert.Equal(t, d.Also.Consequence, with.Consequence)
	assert.Nil(t, with.Also, "an answer about the forms is not asked about again")
	none := consequence(ruleConsequenceRequest{ID: id, WordForms: []screentypes.FormOfferDTO{}})
	assert.Equal(t, d.Consequence, none.Consequence)
	assert.Nil(t, none.Also)

	// A form that is a term already is no form of another one.
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-clients", Terms: []termtypes.Term{
		{Text: "clients", Locale: "en", Status: model.TermForbidden},
	}}))
	assert.Nil(t, question().Also)
}

// A question looks the forms up in the project's terms on PostgreSQL without
// reading all of them, and a term limited to another project hides no form.
func TestRulesDecide_LooksUpWordForms_Postgres(t *testing.T) {
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	pg, err := sqlterms.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws-forms"))
	require.NoError(t, err)
	tb := &countingPostgresTerms{PostgresStore: pg}
	e, srv := decideServer(&decideCaller{userID: "member-a", perms: decideAll}, cs)
	srv.wsStores.termsFactory = func() terms.Store { return tb }
	pid, id := seedClients(t, e, cs)
	also := func() (out screentypes.RuleConsequenceDTO) {
		t.Helper()
		require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide/consequence", map[string]any{"id": id}, &out))
		return out
	}

	elsewhere := termtypes.Concept{ID: "c-elsewhere", Terms: []termtypes.Term{{Text: "clients", Locale: "en", Status: model.TermForbidden}}}
	termscope.Limit(&elsewhere, "another-project")
	require.NoError(t, tb.AddConcept(t.Context(), elsewhere))
	require.NotNil(t, also().Also)
	assert.Equal(t, []screentypes.FormOfferDTO{guests}, also().Also.Forms)

	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-account", Terms: []termtypes.Term{
		{Text: "account", Locale: "en", Status: model.TermPreferred, Forms: []string{"Clients"}},
	}}))
	assert.Nil(t, also().Also, "a form that is a word of the terms already is not offered")
	assert.Zero(t, tb.reads, "the terms are not read whole")
}

// A name to keep that a voice file sets gets no other forms: a question that
// writes the name in place of another word offers none.
func TestRulesDecide_OffersNoFormsOfANameToKeep_Postgres(t *testing.T) {
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "content.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	pg, err := sqlterms.NewPostgresStoreFromDB(pgtest.NewTestDB(t), storekeytest.Key(t, "ws-names"))
	require.NoError(t, err)
	tb := &countingPostgresTerms{PostgresStore: pg}
	e, srv := decideServer(&decideCaller{userID: "member-a", perms: decideAll}, cs)
	srv.wsStores.termsFactory = func() terms.Store { return tb }
	pid, id := seedClients(t, e, cs)
	also := func() *screentypes.OfferDTO {
		t.Helper()
		var out screentypes.RuleConsequenceDTO
		require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide/consequence", map[string]any{"id": id}, &out))
		return out.Also
	}
	require.NotNil(t, also())

	n, err := srv.landWordRules(t.Context(), "ws", "ws", []profile.TermRule{{Term: "guest", DoNotTranslate: true}})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	tb.reads = 0
	assert.Nil(t, also())
	assert.Zero(t, tb.reads, "the terms are not read whole")
}

// A keep adds the forms the person was shown and accepted. A request from a
// client that shows no forms has none, and the rule is kept for its word alone. A
// suggestion that lists the word and its plural keeps the plural, unless the answer
// leaves it out.
func TestDecide_KeepsAcceptedWordForms(t *testing.T) {
	// send keeps the suggestion through one of the two routes.
	type send func(t *testing.T, e *echo.Echo, pid, id string, answer map[string]any) int
	routes := map[string]send{
		"rules": func(t *testing.T, e *echo.Echo, pid, id string, answer map[string]any) int {
			answer["id"], answer["answer"] = id, "keep"
			return decideRoute(t, e, http.MethodPost, pid, "/rules/main/decide", answer, nil)
		},
		"deck": func(t *testing.T, e *echo.Echo, pid, id string, answer map[string]any) int {
			card := deckCardWhere(t, readContextDeck(t, e, pid, ""), func(c contextDeckCard) bool { return c.Item.ID == id })
			answer["item"], answer["revision"], answer["action"] = card.Item, card.Revision, "keep"
			return decideRoute(t, e, http.MethodPost, pid, "/context/deck/decide", answer, nil)
		},
	}
	forged := screentypes.FormOfferDTO{Word: "client", Form: "customer", Replacement: "guest"}
	reworded := screentypes.FormOfferDTO{Word: "client", Form: "clients", Replacement: "visitors"}
	tests := []struct {
		name   string
		answer map[string]any
		forms  []profile.FormOffer
		exact  bool
	}{
		{"a request without the fields", map[string]any{}, nil, false},
		{"the forms shown", map[string]any{"word_forms": []screentypes.FormOfferDTO{guests}}, []profile.FormOffer{profile.FormOffer(guests)}, false},
		{"none of the forms shown", map[string]any{"word_forms": []screentypes.FormOfferDTO{}, "exact": true}, nil, true},
		{"a word that is no form", map[string]any{"word_forms": []screentypes.FormOfferDTO{forged}}, nil, false},
		{"a form shown with another word to write", map[string]any{"word_forms": []screentypes.FormOfferDTO{reworded}}, nil, false},
	}
	type listed struct {
		route string
		words []string
	}
	for _, by := range []listed{{"rules", []string{"client"}}, {"deck", []string{"client"}}, {"rules", []string{"clients", "client"}}, {"deck", []string{"client", "clients"}}} {
		route, keep := by.route, routes[by.route]
		for _, tc := range tests {
			t.Run(route+"/"+strings.Join(by.words, " and ")+"/"+tc.name, func(t *testing.T) {
				caller := &decideCaller{userID: "member-a", perms: decideAll}
				e, cs, _, _, srv := deckServer(t, caller)
				pid, id := seedClients(t, e, cs, by.words...)
				srv.AuthStore = &sodAuthStore{mode: platauth.SoDOff}
				require.Equal(t, http.StatusOK, keep(t, e, pid, id, tc.answer))
				rule := keptTerm(t, srv, pid, id)
				assert.Equal(t, "client", rule.Term)
				assert.Equal(t, "guest", rule.Replacement)
				forms := tc.forms
				if len(by.words) > 1 && !tc.exact {
					forms = []profile.FormOffer{profile.FormOffer(guests)}
				}
				assert.Equal(t, forms, rule.WordForms)
				assert.Equal(t, tc.exact, rule.Exact)
				if route == "deck" {
					for _, c := range readContextDeck(t, e, pid, "").Cards {
						assert.NotEqual(t, id, c.Item.ID, "the reviewer attested the rule with its forms, so it waits no longer")
					}
				}
			})
		}
	}
}

// The forms are kapi's offer and no wording of the reviewer: under block, one
// who may keep a card may keep it with them.
func TestContextDeck_WordFormsUnderSoDBlock(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, _, srv := deckServer(t, caller)
	pid, id := seedClients(t, e, cs)
	caller.userID = "member-b"
	srv.AuthStore = &sodAuthStore{mode: platauth.SoDBlock}

	card := deckCardWhere(t, readContextDeck(t, e, pid, ""), func(c contextDeckCard) bool { return c.Item.ID == id })
	require.Contains(t, card.Actions, "keep")
	var out contextDeckDecideResponse
	require.Equal(t, http.StatusOK, decideRoute(t, e, http.MethodPost, pid, "/context/deck/decide", contextDeckDecideRequest{
		Item: card.Item, Revision: card.Revision, Action: "keep",
		WordForms: []screentypes.FormOfferDTO{guests},
	}, &out))
	assert.Equal(t, deckOutcomeKept, out.Outcome)
	assert.Equal(t, []profile.FormOffer{profile.FormOffer(guests)}, keptTerm(t, srv, pid, id).WordForms)
}

// A pull or an earlier version of kapi can bring a suggestion that lists a word and
// its plural. The question, the card and the queue show the word, with the plural as
// a form of it.
func TestSuggestionWithAWordAndItsPlural(t *testing.T) {
	caller := &decideCaller{userID: "member-a", perms: decideAll}
	e, cs, _, _, _ := deckServer(t, caller)
	pid, id := seedClients(t, e, cs, "clients", "client")

	asked := false
	for _, d := range readDecideView(t, e, pid).Decisions {
		if d.ID == id {
			asked = true
			assert.Equal(t, "Write guest, not client.", d.Sentence)
			require.NotNil(t, d.Also)
			assert.Equal(t, []screentypes.FormOfferDTO{guests}, d.Also.Forms)
		}
	}
	assert.True(t, asked)

	card := deckCardWhere(t, readContextDeck(t, e, pid, ""), func(c contextDeckCard) bool { return c.Item.ID == id })
	assert.Equal(t, "client", card.Term.Term)
	assert.Empty(t, card.Term.Forms)
}
