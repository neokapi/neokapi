package server

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Two checkouts remove a concept before either pushes. Both logs can still
// advance, and a pull brings each checkout to the server's terms log.
func TestTermsGate_RepeatedRemoval(t *testing.T) {
	ctx := t.Context()
	s, owner := newTestServer(t)
	p := gateProject(t, s)
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	manager := gateMember(t, s, "second", platauth.RoleAdmin)
	first := openGateCheckout(t, "prj_termsgatetermsgatetermsgate")
	second := openGateCheckout(t, first.key)
	pull := func(co gateCheckout, token string) {
		t.Helper()
		sync := co.ws.NewSync(contextRemote(t, hs.URL, "test", p.ID, token), co.key, co.w.Syncer(), workspace.SyncOptions{LocalKinds: projector.LocalKinds})
		_, err := sync.Pull(ctx)
		require.NoError(t, err)
	}
	add := func(co gateCheckout, id, text string) {
		t.Helper()
		require.NoError(t, co.w.Terms().AddConcept(ctx, termtypes.Concept{
			ID: id, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: model.TermApproved}},
		}))
	}
	add(first, "c-berth", "berth")
	first.push(t, hs.URL, p.ID, owner)
	pull(second, manager)
	require.NoError(t, first.w.Terms().DeleteConcept(ctx, "c-berth"))
	require.NoError(t, second.w.Terms().DeleteConcept(ctx, "c-berth"))
	first.push(t, hs.URL, p.ID, owner)
	second.push(t, hs.URL, p.ID, manager)
	add(second, "c-quay", "quay")
	second.push(t, hs.URL, p.ID, manager)
	pull(first, owner)
	pull(second, manager)

	log, key, err := s.ProjectLog(ctx, p.ID)
	require.NoError(t, err)
	ids := func(reader projector.LogReader) []string {
		t.Helper()
		ops, err := reader.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: projector.KindTerms})
		require.NoError(t, err)
		var out []string
		for _, op := range ops {
			out = append(out, op.ID)
		}
		return out
	}
	serverIDs := ids(log)
	require.Len(t, serverIDs, 4)
	for _, co := range []gateCheckout{first, second} {
		assert.ElementsMatch(t, serverIDs, ids(co.ws))
		_, held, err := co.w.Terms().GetConcept(ctx, "c-berth")
		require.NoError(t, err)
		assert.False(t, held)
		_, held, err = co.w.Terms().GetConcept(ctx, "c-quay")
		require.NoError(t, err)
		assert.True(t, held)
	}
	tb, err := s.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	_, held, err := tb.GetConcept(ctx, "c-berth")
	require.NoError(t, err)
	assert.False(t, held)
	assert.Equal(t, model.TermApproved, termStatus(t, s, "c-quay"))
}
