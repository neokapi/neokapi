package server

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/tool"
)

// A project without review ships its translations as they are made, and not one
// somebody rejected: that text stays in the language of the document until the
// translation is another one or the decision is. Until then the language is
// not ready to ship.
func TestDelivery_ARejectedTranslationStaysOut(t *testing.T) {
	h, p := deliveryProjectWithRuns(t)
	// The same sentence stands in two documents, and only one of its
	// translations is rejected.
	p.write(t, "site", "guide.md", "Pay now.\n\nSave often.\n")
	p.write(t, "site", "terms.md", "Pay now.\n")
	p.fetch(t, "site")
	p.translate(t, "guide.md", map[string][]string{"Pay now.": {"Payez."}, "Save often.": {"Enregistrez."}})
	p.translate(t, "terms.md", map[string][]string{"Pay now.": {"Payez."}})
	pay := p.texts(t, "guide.md")[0].Block.ID
	on := at("guide.md", pay, "fr")
	send := func(op change.Op) {
		t.Helper()
		op.IfMatch = targetRev(t, h.cs, "proj1", pay, "fr")
		_, res := sendChanges(t, h.s, "proj1", fullCaller, change.Set{Ops: []change.Op{op}})
		require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	}
	reject := func() { t.Helper(); send(decide(on, "", change.OutcomeReject)) }
	const without = "Pay now.\n\nEnregistrez.\n"
	delivered := func() string {
		t.Helper()
		p.deliver(t)
		assert.Equal(t, "Payez.\n", p.read(t, "site", "terms.fr.md"), "nobody rejected this one")
		guide := p.read(t, "site", "guide.fr.md")

		// The project calls the language ready exactly when the delivery left
		// no text out.
		proj, err := h.cs.GetProject(t.Context(), "proj1")
		require.NoError(t, err)
		stats, err := editorGetDashboardStats(t.Context(), h.cs, proj, "main")
		require.NoError(t, err)
		require.NoError(t, deriveShipStates(t.Context(), h.cs, "proj1", "main", nil, stats))
		assert.Equal(t, guide != without, shipManifestFromStats(stats)["fr"].Shippable, "%+v", stats.LocaleStats)
		return guide
	}
	awaitsDraft := func() bool {
		t.Helper()
		waiting, err := rejectedAwaitingDraft(t.Context(), h.cs, "proj1", "main", nil)
		require.NoError(t, err)
		return waiting[platstore.TargetRef{BlockID: pay, Locale: "fr"}]
	}

	require.Equal(t, "Payez.\n\nEnregistrez.\n", delivered())
	reject()
	require.True(t, awaitsDraft())
	assert.Equal(t, without, delivered())

	send(decide(on, "", change.OutcomeWithdraw))
	assert.Equal(t, "Payez.\n\nEnregistrez.\n", delivered(), "the rejection was taken back")
	reject()
	send(decide(on, "", change.OutcomeEstablish))
	assert.Equal(t, "Payez.\n\nEnregistrez.\n", delivered(), "somebody approved it afterwards")
	reject()
	assert.Equal(t, without, delivered())

	for i := range tool.MaxRejections {
		text := fmt.Sprintf("Réglez %d.", i)
		send(setText(on, "", text))
		assert.Equal(t, text+"\n\nEnregistrez.\n", delivered(), "it is another wording")
		reject()
		assert.Equal(t, without, delivered())
	}
	assert.False(t, awaitsDraft(), "the project makes no more drafts of it")
}
