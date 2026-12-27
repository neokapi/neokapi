package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// tokenRefusalReport is the report the server gives a push that an API token
// made and that carried one approved source and one approved Norwegian
// translation. The client's own test (host/venue/source,
// TestRetireRefusedVerdicts_KeepsWhatATokenCouldNotCarry) feeds a checkout
// this same report and finds its record unchanged byte for byte.
const tokenRefusalReport = `{"refusals":[
	{"locale":"en","kind":"approval","reason":"an API token cannot record approvals: a person approves with their own sign-in","count":1},
	{"locale":"nb","kind":"approval","reason":"an API token cannot record approvals: a person approves with their own sign-in","count":1}
]}`

// A push made with an API token carries no approval, whatever the token's
// scopes and whatever its issuer may review. Through the server's real routes,
// with a real full-access token of a member who holds review and the real
// client: the content lands, the server holds the source and the translation
// unapproved, and the report counts the approvals it did not carry and names
// no unit. The same push from the member's own sign-in is accepted.
func TestSyncPush_AnAPITokenCarriesNoApprovals(t *testing.T) {
	srv, session := newTestServer(t)
	pid := createProject(t, srv, session)
	ts := httptest.NewServer(srv.GetEcho())
	defer ts.Close()
	ctx := context.Background()

	_, bwt, err := srv.Services.Auth.CreateAPIToken(ctx, service.APITokenSpec{
		UserID: "test-user", WorkspaceID: "test-ws", Name: "nightly", ScopesJSON: `["*"]`,
	})
	require.NoError(t, err)

	const item = "locales/en.json"
	approved := func() (map[string][]*model.Block, []venue.UnitDecision) {
		blocks := catalog(map[string]string{"greeting": "Hello world"})
		b := blocks[item][0]
		b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
		b.SetTargetText("nb", "Hei, verden")
		b.SetEditionStatus(model.Variant("nb"), model.Status(model.TargetStatusEstablished))
		now := time.Now().UTC().Format(time.RFC3339)
		return blocks, []venue.UnitDecision{
			{ItemName: item, Unit: "greeting", Variant: "en",
				Status: string(model.SourceStatusEstablished), ReviewState: venue.ReviewStateApproved,
				Basis: enSourceRevision("Hello world"), DecidedBy: "a-reviewer", Updated: now},
			{ItemName: item, Unit: "greeting", Variant: "nb",
				Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
				Revision: textRevision("nb", "Hei, verden"), Basis: enSourceRevision("Hello world"),
				DecidedBy: "a-reviewer", Updated: now},
		}
	}
	held := func() (source model.SourceStatus, target model.TargetStatus, verdicts int) {
		rows, err := srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: pid, Stream: "main", ItemName: item})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		src, _ := rows[0].Block.Edition(rows[0].Block.Authoritative(model.AuthorityPolicy{}))
		nb, ok := rows[0].Block.Edition(model.EditionKey{Locale: "nb"})
		require.True(t, ok, "the translation lands whatever the server says about its approval")
		ds, ok := srv.ContentStore.(platstore.DecisionStore)
		require.True(t, ok)
		records, err := ds.ListUnitDecisions(t.Context(), pid, "main")
		require.NoError(t, err)
		for _, d := range records {
			if d.CarriesVerdict() {
				verdicts++
			}
		}
		return model.SourceStatus(src.Status), model.TargetStatus(nb.Status), verdicts
	}

	// The nightly: a token pushes the content and the checkout's approvals.
	blocks, decisions := approved()
	nightly := apiclient.NewProjectBearerClient(ts.URL, pid, bwt)
	resp, err := nightly.Push(ctx, blocks, catalogItems, nil, decisions)
	require.NoError(t, err)
	drainWithAuthority(t, srv)

	status, err := nightly.PushStatus(ctx, resp.PushID)
	require.NoError(t, err)
	require.NotNil(t, status.Governance, "the push reports the approvals it could not carry")
	report, err := json.Marshal(venue.PushGovernance{Refusals: status.Governance.Refusals})
	require.NoError(t, err)
	assert.JSONEq(t, tokenRefusalReport, string(report))
	var timed []string
	for _, v := range status.Governance.Verdicts {
		assert.NotEmpty(t, v.VerdictAt)
		timed = append(timed, v.ItemName+" "+v.Unit+" "+v.Variant)
	}
	assert.ElementsMatch(t, []string{"locales/en.json greeting en", "locales/en.json greeting nb"}, timed,
		"the report names the time of each basis the push kept")
	assert.Empty(t, status.Governance.Units, "no unit is named, so no client retires a record")

	source, target, verdicts := held()
	assert.NotEqual(t, model.SourceStatusEstablished, source, "the source is stored unapproved")
	assert.Equal(t, model.TargetStatusTranslated, target, "the translation is stored unapproved")
	assert.Zero(t, verdicts, "the ledger records no approval")

	// The commit's own answer, which a client falls back to, says the same.
	require.NotNil(t, resp.Governance)
	for _, r := range resp.Governance.Refusals {
		assert.Equal(t, venue.RefusedTokenApproval, r.Reason)
	}
	assert.Empty(t, resp.Governance.Units)

	// A reviewer pushes the same record with their own sign-in.
	blocks, decisions = approved()
	person := apiclient.NewProjectBearerClient(ts.URL, pid, session)
	resp, err = person.Push(ctx, blocks, catalogItems, nil, decisions)
	require.NoError(t, err)
	drainWithAuthority(t, srv)

	status, err = person.PushStatus(ctx, resp.PushID)
	require.NoError(t, err)
	assert.True(t, status.Governance == nil || status.Governance.Empty(), "a person's approvals are accepted")
	source, target, verdicts = held()
	assert.Equal(t, model.SourceStatusEstablished, source)
	assert.Equal(t, model.TargetStatusEstablished, target)
	assert.Equal(t, 2, verdicts)
}
