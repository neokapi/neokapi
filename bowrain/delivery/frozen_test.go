package delivery

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
)

// A frozen language is published beside the target languages, from the
// translations the project holds, under its own bar, and the manifest marks
// it frozen. A frozen language that is also a target is published once, as a
// target.
func TestPublisher_PublishesAFrozenLanguage(t *testing.T) {
	ctx := t.Context()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	proj := &platstore.Project{
		WorkspaceID: "acme", Name: "Docs", DefaultSourceLanguage: "en", DashboardVisibility: "public",
		TargetLanguages: []model.LocaleID{"qpa"},
		Properties:      map[string]string{platstore.FrozenLanguagesProperty: "nb,qpa"},
	}
	require.NoError(t, cs.CreateProject(ctx, proj))

	hello, bye := block("hello", "Hello"), block("bye", "Goodbye")
	translated(hello, "qpa", []model.Run{model.TextR("[Ĥéļļö]")}, model.Status(model.TargetStatusDraft), model.OriginAI)
	translated(hello, "nb", []model.Run{model.TextR("Hei")}, model.Status(model.TargetStatusEstablished), model.OriginHuman)
	translated(bye, "nb", []model.Run{model.TextR("Ha det")}, model.Status(model.TargetStatusDraft), model.OriginAI)
	require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "docs/a.md", []*model.Block{hello, bye}))

	bars := bstore.NewDeliveryBarStore(db.DB)
	require.NoError(t, bars.SetOptIn(ctx, proj.ID, true, "u1", "the docs build reads it"))
	p := &Publisher{Content: cs, Checks: checksOnly(cs), Bars: bars, Sink: &MemorySink{}, Workspaces: acmeWorkspace(), now: func() time.Time { return time.Unix(100, 0) }}

	res, err := p.Publish(ctx, Request{Project: proj.ID, Stream: "main"})
	require.NoError(t, err)
	require.Len(t, res.Locales, 2, "nb once, qpa once")
	nb, qpa := res.Locales[0], res.Locales[1]
	assert.Equal(t, "nb", nb.Locale)
	assert.True(t, nb.Frozen)
	assert.Equal(t, 1, nb.Admitted, "the frozen language keeps its default bar: the draft stays out")
	assert.Equal(t, map[string]int{"review": 1}, nb.HeldBy)
	assert.Equal(t, "qpa", qpa.Locale)
	assert.False(t, qpa.Frozen, "a target language is drafted, whatever the property says")
	assert.Equal(t, 1, qpa.Admitted)
}
