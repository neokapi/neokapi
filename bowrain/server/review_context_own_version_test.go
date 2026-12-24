package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
)

// Two projects that hold the same file give its blocks the same key. The
// earlier version a text shows is of its own project, whoever asks and however
// new the other project's is.
func TestReviewContext_EarlierVersionIsOfItsOwnProject(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	ctx, srv := t.Context(), env.srv
	tm, err := srv.wsStores.getMemory(ctx, env.ws)
	require.NoError(t, err)
	approved := func(project, fr string, at time.Time) {
		t.Helper()
		require.NoError(t, tm.Add(ctx, memory.Entry{
			ID: "entry-" + project, ProjectID: project, Unit: "title", HintSrcLang: "en", CreatedAt: at, UpdatedAt: at,
			Variants: map[model.LocaleID][]model.Run{"en": {model.TextR("Our plans")}, "fr": {model.TextR(fr)}},
		}))
	}
	block := model.NewBlock("title", "What we do next")
	block.Translatable = true
	require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, env.pid, "main", "en.json", []*model.Block{block}))
	stored, err := srv.ContentStore.(platstore.BlockWriteStore).ItemBlocks(ctx, env.pid, "main", "en.json", []string{"title"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Equal(t, "title", stored[0].Block.ChainKey())
	ask := func(who string) string {
		t.Helper()
		rec := env.ask(t, who, http.MethodGet, "/"+env.pid+"/blocks/main/"+stored[0].Block.ID+"/review-context?target_locale=fr", "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec.Body.String()
	}

	now := time.Now()
	approved(env.feeds, "Nos projets secrets", now)
	for _, who := range []string{"owner", "member"} {
		assert.NotContains(t, ask(who), "Nos projets", "%s: the other project's version", who)
	}
	approved(env.pid, "Nos projets publics", now.Add(-time.Hour))
	for _, who := range []string{"owner", "member"} {
		assert.Contains(t, ask(who), "Nos projets publics", "%s: an older one of its own is found behind it", who)
		assert.NotContains(t, ask(who), "secrets", who)
	}
}

// Two projects approved the French of one pair and share its entry. The project
// the entry names adds German to it. The other reads its French there, and the
// German neither in the Review history nor in the context graph.
func TestSharedMemoryEntry_ShowsOnlyWhatTheProjectApproved(t *testing.T) {
	env := newThingsEnv(t)
	ctx, srv := t.Context(), env.srv
	tm, err := srv.wsStores.getMemory(ctx, env.ws)
	require.NoError(t, err)
	at := time.Now().Add(-time.Hour)
	source, french := []model.Run{model.TextR("Our plans")}, []model.Run{model.TextR("Nos projets")}
	require.NoError(t, tm.Add(ctx, memory.Entry{
		ID: "shared", ProjectID: env.feeds, Unit: "title", HintSrcLang: "en", CreatedAt: at, UpdatedAt: at,
		Variants: map[model.LocaleID][]model.Run{"en": source, "fr": french},
	}))
	_, err = tm.(memory.DecisionHistory).RecordDecision(ctx, "shared", memory.Decision{
		Locale: "fr", Action: memory.DecisionApproved, DecidedBy: "ana", DecidedAt: at, Unit: "title", ProjectID: env.pid,
		PairHash: memory.PairHash("en", "fr", source, french),
	})
	require.NoError(t, err)
	revisions, err := tm.(interface {
		Revisions(ctx context.Context, ids []string) (map[string]string, error)
	}).Revisions(ctx, []string{"shared"})
	require.NoError(t, err)
	rec := env.ask(t, "owner", http.MethodPut, "/translation-memory/shared",
		`{"source":"Our plans","target":"Geheime Projekte","source_locale":"en","target_locale":"de","base_revision":"`+revisions["shared"]+`"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	ask := map[string]func(locale string) string{}
	for _, project := range []string{env.pid, env.feeds} {
		block := model.NewBlock("title", "What we do next")
		require.NoError(t, srv.ContentStore.StoreBlocksForItem(ctx, project, "main", "en.json", []*model.Block{block}))
		stored, err := srv.ContentStore.(platstore.BlockWriteStore).ItemBlocks(ctx, project, "main", "en.json", []string{"title"})
		require.NoError(t, err)
		require.Len(t, stored, 1)
		ask[project] = func(locale string) string {
			rec := env.ask(t, "owner", http.MethodGet, "/"+project+"/blocks/main/"+stored[0].Block.ID+"/review-context?target_locale="+locale, "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var got reviewContextResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			if got.History.Prior == nil {
				return ""
			}
			return got.History.Prior.Target
		}
	}
	assert.Equal(t, "Nos projets", ask[env.pid]("fr"))
	assert.Empty(t, ask[env.pid]("de"), "nobody approved German here")
	assert.Equal(t, "Nos projets", ask[env.feeds]("fr"))
	assert.Equal(t, "Geheime Projekte", ask[env.feeds]("de"))

	versions := func(project string) string {
		graph := env.ask(t, "owner", http.MethodGet, "/"+project+"/context/neighbours?node=document:en.json", "")
		require.Equal(t, http.StatusOK, graph.Code, graph.Body.String())
		var doc contextnav.NeighboursAnswer
		require.NoError(t, json.Unmarshal(graph.Body.Bytes(), &doc))
		for _, shelf := range doc.Shelves {
			for _, it := range shelf.Items {
				if shelf.Relation == "holds" && it.Ref.Label == "title" {
					rec := env.ask(t, "owner", http.MethodGet, "/"+project+"/context/neighbours?node="+url.QueryEscape("block:"+it.Ref.ID), "")
					require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
					return rec.Body.String()
				}
			}
		}
		t.Fatalf("no block in %s", graph.Body)
		return ""
	}
	assert.Contains(t, versions(env.pid), "Nos projets")
	assert.NotContains(t, versions(env.pid), "Geheime")
	assert.Contains(t, versions(env.feeds), "Geheime Projekte")
}
