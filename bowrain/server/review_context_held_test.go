package server

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// forbiddenTerm is a concept with a word rule: write "better <word>" instead.
func forbiddenTerm(word string) termtypes.Concept {
	return termtypes.Concept{ID: "rule-" + word, Source: termtypes.TermSourceTerminology, Terms: []termtypes.Term{
		{Text: word, Locale: "en", Status: model.TermForbidden}, {Text: "better " + word, Locale: "en", Status: model.TermPreferred},
	}}
}

// memoryHarness is newRecheckHarness with a content memory, which is empty.
func memoryHarness(t *testing.T) (*Server, string) {
	t.Helper()
	s, wsID, _ := newRecheckHarness(t)
	s.wsStores.memoryFactory = func(storekey.Key) memory.Store { return memory.NewInMemoryStore() }
	return s, wsID
}

// The review context reads the terms once for as long as nobody changes them,
// and the item opened after a change is shown under the terms as they are then.
func TestReviewContext_ReadsTheTermsOnceForEachRevision(t *testing.T) {
	s, wsID := memoryHarness(t)
	tb := &revisionedTestTerms{testTermStore: &testTermStore{terms.NewInMemoryStore()}, revision: "r1"}
	s.wsStores.termsFactory = func() terms.Store { return tb }
	require.NoError(t, tb.AddConcept(t.Context(), forbiddenTerm("app")))
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{
		pendingFrBlock("a", "Open the app", "Ouvrir l'application"), pendingFrBlock("b", "Close the window", "Fermer la fenêtre"),
	})
	ask := func(source string) (rules, found []string) {
		_, got := getReviewContext(t, s, wsID, projID, ids[source], "fr")
		assert.Empty(t, got.Point.Notes)
		assert.Len(t, got.Point.TermRules, got.Point.TermsTotal)
		for _, r := range got.Point.TermRules {
			rules = append(rules, r.Term)
		}
		for _, m := range got.Terms {
			found = append(found, m.SourceTerm)
		}
		return rules, found
	}
	for _, tc := range []struct {
		source string
		found  []string
	}{{"Open the app", []string{"app"}}, {"Close the window", nil}, {"Open the app", []string{"app"}}} {
		rules, found := ask(tc.source)
		assert.Equal(t, []string{"app"}, rules)
		assert.Equal(t, tc.found, found, tc.source)
	}
	assert.Equal(t, 1, tb.reads, "three items, one read of the terms")

	require.NoError(t, tb.AddConcept(t.Context(), forbiddenTerm("window")))
	tb.revision = "r2"
	rules, found := ask("Close the window")
	assert.ElementsMatch(t, []string{"app", "window"}, rules)
	assert.Equal(t, []string{"window"}, found)
	assert.Equal(t, 2, tb.reads)
}

// unreadVersions is a memory whose version chain cannot be read.
type unreadVersions struct{ *memory.InMemoryStore }

func (unreadVersions) Versions(context.Context, memory.VersionQuery, string) ([]memory.Version, error) {
	return nil, errors.New("dial tcp db.internal:5432: connection refused")
}

// unreadLookup is one whose lookups fail.
type unreadLookup struct{ *memory.InMemoryStore }

func (unreadLookup) Lookup(context.Context, *model.Block, model.LocaleID, model.LocaleID, memory.LookupOptions) ([]memory.Match, error) {
	return nil, errors.New("dial tcp db.internal:5432: connection refused")
}

// A content memory that cannot be read is a note on the point in a sentence of
// our own, once, and the empty history does not read as "nothing was approved".
func TestReviewContext_SaysThatTheMemoryCouldNotBeRead(t *testing.T) {
	for name, tm := range map[string]memory.Store{
		"the versions": unreadVersions{memory.NewInMemoryStore()},
		"the lookup":   unreadLookup{memory.NewInMemoryStore()},
		"neither":      memory.NewInMemoryStore(),
	} {
		t.Run(name, func(t *testing.T) {
			s, wsID := memoryHarness(t)
			s.wsStores.memoryFactory = func(storekey.Key) memory.Store { return tm }
			block := pendingFrBlock("a", "Open the app", "Ouvrir l'application")
			projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{block})
			_, got := getReviewContext(t, s, wsID, projID, ids["Open the app"], "fr")
			if name == "neither" {
				assert.Empty(t, got.Point.Notes)
				return
			}
			assert.Equal(t, []string{"the content memory could not be read; try again"}, got.Point.Notes)
			assert.Nil(t, got.History.Prior)
			assert.Nil(t, got.History.Match)
		})
	}
}

// Terms that cannot be read are a note on the point. The rest of the context
// is answered, and the next item reads them again.
func TestReviewContext_SaysThatTheTermsCouldNotBeRead(t *testing.T) {
	s, wsID := memoryHarness(t)
	tb := &revisionedTestTerms{testTermStore: &testTermStore{terms.NewInMemoryStore()}, revision: "r1", failRead: true}
	s.wsStores.termsFactory = func() terms.Store { return tb }
	require.NoError(t, tb.AddConcept(t.Context(), forbiddenTerm("app")))
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("a", "Open the app", "Ouvrir l'application")})

	_, got := getReviewContext(t, s, wsID, projID, ids["Open the app"], "fr")
	assert.Equal(t, []string{"the voice and the terms bound here could not be read; try again"}, got.Point.Notes)
	assert.NotNil(t, got.Terms)
	assert.Empty(t, got.Terms)
	require.NotNil(t, got.Neighbourhood.Unit)

	tb.failRead = false
	_, got = getReviewContext(t, s, wsID, projID, ids["Open the app"], "fr")
	assert.Empty(t, got.Point.Notes)
	assert.Len(t, got.Terms, 1)
}

// The match is what was approved for these words. A text that reads alike and
// says something else is no match, and a changed text has its earlier version.
func TestReviewContext_MatchIsForTheseWords(t *testing.T) {
	s, wsID := memoryHarness(t)
	tm, err := s.wsStores.getMemory(t.Context(), "rc")
	require.NoError(t, err)
	at := time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)
	require.NoError(t, tm.Add(t.Context(), memory.Entry{
		ID: "approved", Unit: "greet.changed", HintSrcLang: "en", CreatedAt: at, UpdatedAt: at,
		Variants: map[model.LocaleID][]model.Run{"en": {model.TextR("Open the settings now")}, "fr": {model.TextR("Ouvrez les réglages")}},
		Origins:  []memory.Origin{{Source: "tool", AddedAt: at}},
	}))
	blocks := []*model.Block{
		pendingFrBlock("same", "Open the settings now", "A"), pendingFrBlock("cosmetic", "open the settings now!", "B"),
		pendingFrBlock("changed", "Open the settings later", "C"), pendingFrBlock("other", "Close the settings now", "D"),
	}
	for _, b := range blocks {
		b.Key = "greet." + b.ID
	}
	projID, ids := seedGovernedProject(t, s, wsID, blocks)
	for source, want := range map[string]struct{ match, prior bool }{
		"Open the settings now":   {match: true},
		"open the settings now!":  {match: true},
		"Open the settings later": {prior: true},
		"Close the settings now":  {},
	} {
		_, got := getReviewContext(t, s, wsID, projID, ids[source], "fr")
		if assert.Equal(t, want.match, got.History.Match != nil, "%s: match", source) && want.match {
			assert.Equal(t, "Ouvrez les réglages", got.History.Match.Target)
		}
		if assert.Equal(t, want.prior, got.History.Prior != nil, "%s: earlier version", source) && want.prior {
			assert.Equal(t, "Open the settings now", got.History.Prior.Source)
			assert.Equal(t, "Ouvrez les réglages", got.History.Prior.Target)
		}
	}
}

// Held terms are of one project. Whoever may view it gets them, somebody who
// may not gets nothing, also right after somebody who may, and a project's
// answer never names a term of another.
func TestReviewContext_HeldTermsServeWhoMaySeeTheProject(t *testing.T) {
	env := newThingsEnv(t)
	ctx, srv := t.Context(), env.srv
	// The store of a live server, which names its revision.
	tb, err := sqlterms.NewPostgresStoreFromDB(srv.ContentStore.(*bstore.PostgresStore).DB(), storekeytest.Key(t, env.ws))
	require.NoError(t, err)
	storesAt(t, srv, env.ws).terms = tb
	at := map[string]string{}
	for word, project := range map[string]string{"syndicate": env.feeds, "handbook": env.pid} {
		c := forbiddenTerm(word)
		termscope.Limit(&c, project)
		require.NoError(t, tb.AddConcept(ctx, c))
		b := model.NewBlock("draft", "The syndicate wrote the handbook")
		b.Translatable = true
		require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, project, "main", "draft.json", []*model.Block{b}))
		stored, err := srv.ContentStore.(platstore.BlockWriteStore).ItemBlocks(ctx, project, "main", "draft.json", []string{"draft"})
		require.NoError(t, err)
		require.Len(t, stored, 1)
		at[word] = "/" + project + "/blocks/main/" + stored[0].Block.ID + "/review-context?target_locale=fr"
	}
	seen := func(who, word, other string) {
		t.Helper()
		rec := env.ask(t, who, http.MethodGet, at[word], "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "better "+word)
		assert.NotContains(t, rec.Body.String(), "better "+other)
	}
	refused := func(who, word string) {
		t.Helper()
		rec := env.ask(t, who, http.MethodGet, at[word], "")
		assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "better")
	}
	env.shutOut(t)
	seen("owner", "syndicate", "handbook")
	refused("member", "syndicate")
	seen("owner", "handbook", "syndicate")
	seen("member", "handbook", "syndicate")
	assert.Len(t, srv.termSnapshots.kept.sets, 2, "the terms of both projects are held")

	require.NoError(t, srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: env.wsID, ProjectID: env.pid, SubjectType: platauth.DenySubjectUser,
		SubjectID: env.userID(t, "member"), DeniedPerms: platauth.PermViewContent,
	}, nil))
	refused("member", "handbook")
	seen("owner", "handbook", "syndicate")
}

// governanceUnread is a content store whose kapi.yaml cannot be read.
type governanceUnread struct{ platstore.ContentStore }

func (governanceUnread) GetProjectGovernance(context.Context, string, string) (*platstore.ProjectGovernance, error) {
	return nil, errors.New("dial tcp db.internal:5432: connection refused")
}

// Limits that cannot be read are a note on the point, so that a translation with
// none shown does not read as one that may be any length.
func TestReviewContext_SaysThatTheLimitsCouldNotBeRead(t *testing.T) {
	s, wsID := memoryHarness(t)
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("a", "Open the app", "Ouvrir l'application")})
	col := &platstore.Collection{ProjectID: projID, Name: "app", Kind: platstore.CollectionUploaded, Stream: "main"}
	require.NoError(t, s.ContentStore.CreateCollection(t.Context(), col))
	require.NoError(t, s.ContentStore.StoreItem(t.Context(), projID, "main", &platstore.Item{Name: "greetings.txt", Format: "txt", ItemType: "file", CollectionID: col.ID}))
	proj, err := s.ContentStore.GetProject(t.Context(), projID)
	require.NoError(t, err)
	blocks, err := s.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projID, Stream: "main", ItemName: "greetings.txt"})
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	require.Equal(t, ids["Open the app"], blocks[0].Block.ID)

	s.ContentStore = governanceUnread{s.ContentStore}
	out := reviewContextResponse{}
	s.fillReviewPoint(t.Context(), &out, proj, blocks[0], "main", "fr", nil, nil)
	assert.Equal(t, []string{"the limits that apply here could not be read; try again"}, out.Point.Notes)
	assert.Nil(t, out.Point.Length)
}
