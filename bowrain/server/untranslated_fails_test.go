package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// A French translation that is its English text fails the ship gate and is left
// out of approving everything that passes, until a person approves the pair or
// the project's settings keep the text.
func TestShipGate_ATranslationThatIsItsSourcesText(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	pid, ids := seedReviewProject(t, cs, []*model.Block{
		pendingFrBlock("b1", "Billing", "Facturation"),
		pendingFrBlock("b2", "Status", "Status"),
		pendingFrBlock("b3", "Fernwell", "Fernwell"),
	})
	// french derives the project's French ship state and says which texts
	// approving everything that passes would leave out.
	french := func() (failing int, leftOut []string) {
		t.Helper()
		proj, err := cs.GetProject(t.Context(), pid)
		require.NoError(t, err)
		gate := testGate(t, srv, proj, proj.WorkspaceID, "fr")
		stats, err := editorGetDashboardStats(t.Context(), cs, proj, "main")
		require.NoError(t, err)
		require.NoError(t, deriveShipStates(t.Context(), cs, pid, "main", gate, stats))
		for _, source := range []string{"Billing", "Fernwell", "Status"} {
			sb, err := cs.GetBlock(t.Context(), pid, "main", ids[source])
			require.NoError(t, err)
			if blocker := blockApproveBlocker(t.Context(), sb.Block, sb.ItemName, "fr", gate); blocker != approveBlockerNone {
				assert.Equal(t, approveBlockerChecks, blocker)
				leftOut = append(leftOut, source)
			}
		}
		return localeByCode(t, stats.LocaleStats, "fr").FailingChecks, leftOut
	}

	failing, leftOut := french()
	assert.Equal(t, 2, failing)
	assert.Equal(t, []string{"Fernwell", "Status"}, leftOut)

	rec, _ := decideAs(t, srv, cs, pid, ids["Status"], "fr", change.OutcomeEstablish, fullCaller)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	failing, leftOut = french()
	assert.Equal(t, 1, failing, "a person approved the pair")
	assert.Equal(t, []string{"Fernwell"}, leftOut)

	proj, err := cs.GetProject(t.Context(), pid)
	require.NoError(t, err)
	if proj.Properties == nil {
		proj.Properties = map[string]string{}
	}
	proj.Properties["dnt_terms"] = "Fernwell"
	require.NoError(t, cs.UpdateProject(t.Context(), proj))
	failing, leftOut = french()
	assert.Zero(t, failing, "the project keeps the name, and its stored verdict is judged again")
	assert.Empty(t, leftOut)
}

// Writing a translation that is its source's text is accepted without a
// finding, as kapi accepts it: the writer may keep the text. The check of the
// stored translation reports it.
func TestApplyChanges_ATranslationMayKeepItsSourcesText(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	pid, ids := seedReviewProject(t, cs, []*model.Block{pendingFrBlock("b1", "Status", "État")})
	bid := ids["Status"]

	rec, res := sendChanges(t, srv, pid, translateCaller, change.Set{Gate: change.GateEnforce, Ops: []change.Op{
		setText(at("greetings.txt", bid, "fr"), readTargetRevision(t, srv, pid, bid, "fr"), "Status")}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, res.Ops, 1)
	assert.Empty(t, res.Ops[0].Findings)

	sb, err := cs.GetBlock(t.Context(), pid, "main", bid)
	require.NoError(t, err)
	require.Equal(t, "Status", sb.Block.TargetText("fr"))
	issues, err := runChecksOnBlock(t.Context(), sb.Block, pointChecks{TargetLocale: "fr"})
	require.NoError(t, err)
	require.Len(t, issues, 1)
	assert.Equal(t, "error", issues[0].Severity)
}
