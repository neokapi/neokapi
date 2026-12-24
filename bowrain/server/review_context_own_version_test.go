package server

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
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
