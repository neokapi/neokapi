package server

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

const verdictItem = "locales/en.json"

// verdictPush is a project without review that has one document of two texts,
// both translated into Norwegian, and a checkout that pushes to it.
type verdictPush struct {
	t      *testing.T
	srv    *Server
	client *apiclient.Client
	proj   *platstore.Project
}

func newVerdictPush(t *testing.T) verdictPush {
	t.Helper()
	srv, token := newTestServer(t)
	pid := createProject(t, srv, token)
	ts := httptest.NewServer(srv.GetEcho())
	t.Cleanup(ts.Close)
	proj, err := srv.ContentStore.GetProject(t.Context(), pid)
	require.NoError(t, err)
	proj.TargetLanguages = []model.LocaleID{"nb"}
	proj.Properties = map[string]string{"workflow_enabled": "false"}
	require.NoError(t, srv.ContentStore.UpdateProject(t.Context(), proj))
	p := verdictPush{t: t, srv: srv, client: apiclient.NewProjectBearerClient(ts.URL, pid, token), proj: proj}
	_, err = p.client.Push(t.Context(), p.translated("Hallo verden"), catalogItems, nil, nil)
	require.NoError(t, err)
	drainWithAuthority(t, srv)
	texts, ready := p.ships()
	require.ElementsMatch(t, []string{"Hallo verden", "Ha det"}, texts)
	require.True(t, ready)
	return p
}

// translated is the document with a translation of each text, as a push sends
// it.
func (p verdictPush) translated(greeting string) map[string][]*model.Block {
	blocks := catalog(map[string]string{"greeting": "Hello world", "farewell": "Goodbye now"})
	blocks[verdictItem][0].SetTargetText("nb", greeting)
	blocks[verdictItem][1].SetTargetText("nb", "Ha det")
	return blocks
}

// rewrite stores another translation of the greeting on the server.
func (p verdictPush) rewrite(greeting string) {
	p.t.Helper()
	require.NoError(p.t, p.srv.ContentStore.StoreBlocksForItem(p.t.Context(), p.proj.ID, "main", verdictItem,
		p.translated(greeting)[verdictItem]))
}

// record pushes one decision and no content.
func (p verdictPush) record(d venue.UnitDecision) {
	p.t.Helper()
	_, err := p.client.Push(p.t.Context(), map[string][]*model.Block{}, nil, nil, []venue.UnitDecision{d})
	require.NoError(p.t, err)
	drainWithAuthority(p.t, p.srv)
}

// ships is what a delivery hands over, and whether the project calls the
// language ready.
func (p verdictPush) ships() ([]string, bool) {
	p.t.Helper()
	docs, err := p.srv.materializeDelivery(p.t.Context(), p.proj, "main")
	require.NoError(p.t, err)
	var out []string
	for _, doc := range docs {
		for _, text := range doc.Texts {
			if len(text.Translation) > 0 {
				out = append(out, model.RunsText(text.Translation))
			}
		}
	}
	stats, err := editorGetDashboardStats(p.t.Context(), p.srv.ContentStore, p.proj, "main")
	require.NoError(p.t, err)
	require.NoError(p.t, deriveShipStates(p.t.Context(), p.srv.ContentStore, p.proj.ID, "main", nil, stats))
	return out, shipManifestFromStats(stats)["nb"].Shippable
}

// greetingVerdict is a verdict on the greeting that names no wording.
func greetingVerdict(review string, status model.TargetStatus, at time.Time) venue.UnitDecision {
	return venue.UnitDecision{
		ItemName: verdictItem, Unit: "greeting", Variant: "nb", Status: string(status), ReviewState: review,
		DecidedBy: "test-user", Updated: at.UTC().Format(time.RFC3339),
	}
}

// A pushed rejection that names no wording is about the translation the server
// has: that one stays out of a delivery, and the language is not ready, until
// there is another.
func TestSyncPush_ARejectionThatNamesNoWordingHoldsItsTranslationBack(t *testing.T) {
	p := newVerdictPush(t)
	record := greetingVerdict(venue.ReviewStateRejected, model.TargetStatusDraft, time.Now())
	p.record(record)
	texts, ready := p.ships()
	assert.Equal(t, []string{"Ha det"}, texts)
	assert.False(t, ready)

	p.rewrite("Hei, verden")
	texts, ready = p.ships()
	assert.ElementsMatch(t, []string{"Hei, verden", "Ha det"}, texts, "somebody wrote another one")
	assert.True(t, ready)

	// The checkout sends its record again with every push until it has pulled.
	// It says nothing about the new wording.
	p.record(record)
	texts, ready = p.ships()
	assert.ElementsMatch(t, []string{"Hei, verden", "Ha det"}, texts)
	assert.True(t, ready)
}

// The ledger can hold a verdict without a wording. An approval then approves no
// translation, and a rejection holds back the one there is until somebody writes
// another, which gives it the name of the one replaced. Sent again the record
// stays without one. Given anew, the verdict judges the translation there is.
func TestSyncPush_AStoredVerdictThatNamesNoWordingStaysWithoutOne(t *testing.T) {
	given := time.Now().Add(-time.Hour)
	for review, status := range map[string]model.TargetStatus{
		venue.ReviewStateApproved: model.TargetStatusEstablished,
		venue.ReviewStateRejected: model.TargetStatusDraft,
	} {
		t.Run(review, func(t *testing.T) {
			rejected := review == venue.ReviewStateRejected
			shipped := []string{"Hallo verden", "Ha det"}
			if rejected {
				shipped = shipped[1:]
			}
			p := newVerdictPush(t)
			ledger, ok := platstore.Capability[platstore.DecisionStore](p.srv.ContentStore)
			require.True(t, ok)
			record := greetingVerdict(review, status, given)
			_, err := ledger.UpsertUnitDecisions(t.Context(), p.proj.ID, "main", []venue.UnitDecision{record})
			require.NoError(t, err)

			held := func() (venue.UnitDecision, model.TargetStatus) {
				t.Helper()
				decisions, err := ledger.ListUnitDecisions(t.Context(), p.proj.ID, "main")
				require.NoError(t, err)
				require.Len(t, decisions, 1)
				blocks, err := p.srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{
					ProjectID: p.proj.ID, Stream: "main", ItemName: verdictItem,
				})
				require.NoError(t, err)
				for _, sb := range blocks {
					if sb.SourceID == "greeting" {
						e, _ := sb.Block.TargetEdition("nb")
						return decisions[0], model.TargetStatus(e.Status)
					}
				}
				require.Fail(t, "no greeting")
				return venue.UnitDecision{}, ""
			}
			_, before := held()
			for _, step := range []func(){func() {}, func() { p.record(record) }} {
				step()
				d, now := held()
				assert.Empty(t, d.Revision)
				assert.Empty(t, d.Basis)
				assert.Equal(t, before, now)
				texts, ready := p.ships()
				assert.ElementsMatch(t, shipped, texts)
				assert.Equal(t, !rejected, ready)
			}

			p.rewrite("Hei, verden")
			d, _ := held()
			replaced := ""
			if rejected {
				replaced = model.RunsRevision(model.Variant("nb"), []model.Run{model.TextR("Hallo verden")})
			}
			assert.Equal(t, replaced, d.Revision)
			texts, ready := p.ships()
			assert.ElementsMatch(t, []string{"Hei, verden", "Ha det"}, texts)
			assert.True(t, ready)

			p.record(greetingVerdict(review, status, time.Now()))
			d, now := held()
			assert.Equal(t, model.RunsRevision(model.Variant("nb"), []model.Run{model.TextR("Hei, verden")}), d.Revision)
			assert.NotEmpty(t, d.Basis)
			assert.Equal(t, status, now)
			_, ready = p.ships()
			assert.Equal(t, !rejected, ready)
		})
	}
}
