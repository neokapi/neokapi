package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A push whose source text stays behind the server's can still carry
// translations and approvals. They were made for the text in the file, and
// none of them may stand as made for the server's.

var nb = model.Variant("nb")

func nbText(text string) string {
	return model.RunsRevision(nb, []model.Run{{Text: &model.TextRun{Text: text}}})
}

func enText(text string) string {
	return model.RunsRevision(model.Variant("en"), []model.Run{{Text: &model.TextRun{Text: text}}})
}

// translated is the paragraph with a Norwegian translation, as a checkout
// holds it.
func (c *checkout) translated(source, translation string, status model.TargetStatus) []*model.Block {
	c.t.Helper()
	blocks := c.read([]string{source})
	blocks[0].SetEdition(nb, model.Edition{
		Runs: []model.Run{{Text: &model.TextRun{Text: translation}}}, Status: model.Status(status),
	})
	return blocks
}

// approve pushes one paragraph with a translation somebody approved in the
// checkout, as a member who may review Norwegian. A decision names the unit
// without the source it was made for when bare is set.
func (c *checkout) approve(source, translation string, bare bool) {
	c.t.Helper()
	c.deps.ReviewAuthority = pushAuthority{review: map[string]bool{"nb": true}}
	extra := map[string]any{"actor_id": "u-reviewer", "actor_review": PushReviewReach{Review: true}}
	if bare {
		extra["decisions"] = []venue.UnitDecision{{
			ItemName: guide, Unit: c.rows()[0].SourceID, Variant: "nb",
			Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved,
			DecidedBy: "u-reviewer", Updated: "2026-12-24T10:00:00Z",
		}}
	}
	c.pushBlocks(c.translated(source, translation, model.TargetStatusEstablished), extra)
}

// approveOnServer translates the paragraph on the server and approves it for
// the source the server holds.
func (c *checkout) approveOnServer(translation string) {
	c.t.Helper()
	ctx := c.t.Context()
	row := c.rows()[0]
	_, err := c.deps.ContentStore.UpdateBlock(ctx, c.pid, c.stream, row.ID, func(cur *venue.StoredBlock) error {
		cur.Block.SetEdition(nb, model.Edition{
			Runs: []model.Run{{Text: &model.TextRun{Text: translation}}}, Status: model.Status(model.TargetStatusEstablished),
			Derived: &model.Derivation{From: model.Variant("en"), Rev: cur.SourceRevision},
		})
		return nil
	})
	require.NoError(c.t, err)
	_, err = c.deps.ContentStore.(store.DecisionStore).UpsertUnitDecisions(ctx, c.pid, c.stream, []venue.UnitDecision{{
		ItemName: guide, Unit: row.SourceID, Variant: "nb",
		Status: string(model.TargetStatusEstablished), ReviewState: venue.ReviewStateApproved, DecidedBy: "u-ingrid",
		Revision: nbText(translation), Basis: row.SourceRevision, Updated: "2026-12-23T10:00:00Z",
	}})
	require.NoError(c.t, err)
}

// translation is the paragraph's Norwegian translation on the server.
func (c *checkout) translation() model.Edition {
	c.t.Helper()
	rows := c.rows()
	require.Len(c.t, rows, 1)
	e, _ := rows[0].Block.Edition(nb)
	return e
}

// decision is the ledger's record of the Norwegian translation.
func (c *checkout) decision() venue.UnitDecision {
	c.t.Helper()
	held, err := c.deps.ContentStore.(store.DecisionStore).ListUnitDecisions(c.t.Context(), c.pid, c.stream)
	require.NoError(c.t, err)
	for _, d := range held {
		if d.Variant == "nb" {
			return d
		}
	}
	return venue.UnitDecision{}
}

// fileTexts are a file that is behind the correction, and one that holds an
// edit of its own.
var fileTexts = map[string]string{"behind": "Hello", "clash": "Hello, world"}

// An approval made beside the file's text is not one of the server's. The
// translation lands, made for the file's text and unreviewed, and a decision
// that names no source is recorded for the one the file holds.
func TestAPushedApprovalIsOfTheFilesText(t *testing.T) {
	for name, source := range fileTexts {
		for _, bare := range []bool{false, true} {
			t.Run(name+map[bool]string{false: "/status", true: "/decision"}[bare], func(t *testing.T) {
				c := newCheckout(t, "approval-"+name)
				c.push("Hello")
				c.correct("Hello", "Hello there")
				c.force = true
				c.approve(source, "Hei", bare)

				assert.Equal(t, []string{"Hello there"}, c.texts())
				got := c.translation()
				assert.Equal(t, "Hei", model.RunsText(got.Runs), "the translation is kept")
				assert.Equal(t, model.TargetStatusTranslated, model.TargetStatus(got.Status))
				require.NotNil(t, got.Derived, "it records the text it was made for")
				assert.Equal(t, enText(source), got.Derived.Rev)
				if bare {
					assert.Equal(t, enText(source), c.decision().Basis)
				}
			})
		}
	}
}

// An approval of a translation the server holds already, made beside the old
// text, does not lift it beside the corrected one. The block travels with the
// push, or stays out of it because the server lists the text its file holds.
func TestAnApprovalOfAHeldTranslationIsOfTheFilesText(t *testing.T) {
	for name, sent := range map[string]bool{"sent": true, "unsent": false} {
		t.Run(name, func(t *testing.T) {
			c := newCheckout(t, "approval-held-"+name)
			c.pushBlocks(c.translated("Hello", "Hei", model.TargetStatusTranslated), nil)
			c.correct("Hello", "Hello there")
			c.force = sent
			c.approve("Hello", "Hei", true)

			assert.Equal(t, []string{"Hello there"}, c.texts())
			assert.Equal(t, model.TargetStatusTranslated, model.TargetStatus(c.translation().Status))
			assert.Equal(t, enText("Hello"), c.decision().Basis)
			assert.Equal(t, nbText("Hei"), c.decision().Revision)
		})
	}
}

// A translation somebody approved on the server for the corrected text stays,
// with its approval, whatever the file carries: other words, the same words,
// or an approval of either.
func TestAnApprovalOfTheCorrectedTextStays(t *testing.T) {
	for name, source := range fileTexts {
		for _, words := range []string{"Hei", "Hei der"} {
			for _, bare := range []bool{false, true} {
				t.Run(name+"/"+words+map[bool]string{false: "/status", true: "/decision"}[bare], func(t *testing.T) {
					c := newCheckout(t, "approved-there-"+name)
					c.push("Hello")
					c.correct("Hello", "Hello there")
					c.approveOnServer("Hei der")
					c.force = true
					c.approve(source, words, bare)

					got := c.translation()
					assert.Equal(t, "Hei der", model.RunsText(got.Runs))
					assert.Equal(t, model.TargetStatusEstablished, model.TargetStatus(got.Status))
					assert.Equal(t, enText("Hello there"), got.Derived.Rev)
					d := c.decision()
					assert.Equal(t, enText("Hello there"), d.Basis)
					assert.Equal(t, nbText("Hei der"), d.Revision)
					assert.Equal(t, "u-ingrid", d.DecidedBy)
				})
			}
		}
	}
}
