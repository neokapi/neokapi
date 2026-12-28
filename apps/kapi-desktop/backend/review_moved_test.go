package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// Each row of the review queue is read, checked and decided as the page does
// it, on a source that gained or lost a text since the translated file was
// written.
func TestReview_RowsAfterTheSourceGainedOrLostAText(t *testing.T) {
	const (
		before = "Moor the boat.\n\nUnload the crates.\n\nSign the list.\n"
		gained = "Wear a vest.\n\n" + before
		lost   = "Unload the crates.\n\nSign the list.\n"
	)
	french := map[string]string{
		"Moor the boat.": "Amarrez le bateau.", "Unload the crates.": "Déchargez les caisses.", "Sign the list.": "Signez la liste.",
	}
	for name, now := range map[string]string{"gained": gained, "lost": lost} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			app := newTestApp(t)
			tab, root := changeProject(t, app, map[string]string{"harbor.md": before}, []string{"harbor.md"}, "{lang}/harbor.md")
			svc := bindingService{app, tab}

			page, err := svc.Read(ctx, change.ReadRequest{Doc: "harbor.md"})
			require.NoError(t, err)
			var ops []change.Op
			for _, b := range page.Blocks {
				text := french[b.Text]
				at := b.Ref
				at.Edition = model.Variant("fr")
				ops = append(ops, change.Op{Kind: change.KindSetContent, At: at, IfMatch: model.AbsentRevision, Body: &change.SetContent{Text: &text}})
			}
			res, err := svc.Apply(ctx, change.Set{Ops: ops}, change.Actor{})
			require.NoError(t, err)
			require.Equal(t, change.SetApplied, res.Status, "%+v", res)
			require.NoError(t, os.WriteFile(filepath.Join(root, "harbor.md"), []byte(now), 0o644))

			queue, err := app.ReviewQueue(tab, ProjectFilter{})
			require.NoError(t, err)
			rows := queue.Pending
			require.NotEmpty(t, rows)
			for i, row := range rows {
				require.Equal(t, french[row.Source], row.Target)
				unit, err := app.GetReviewUnit(tab, row.Locale, row.File, row.Key)
				require.NoError(t, err)
				assert.Equal(t, row.Target, unit.Target)
				assert.Equal(t, unit.Rev, row.Rev)

				// The page's read of the row, and the revisions of the text that was
				// checked.
				at := change.Ref{Doc: filepath.ToSlash(row.Relative), Block: row.Key, Edition: model.Variant("fr")}
				page, err := svc.Read(ctx, change.ReadRequest{Doc: at.Doc, Blocks: []string{at.Block}, Editions: []model.EditionKey{at.Edition}})
				require.NoError(t, err)
				require.Len(t, page.Blocks, 1)
				assert.Equal(t, row.Target, page.Blocks[0].Editions["fr"].Text)
				assert.Equal(t, unit.Rev, page.Blocks[0].Editions["fr"].Rev)

				approve := change.Set{RequireBasis: true, Ops: []change.Op{{
					Kind: change.KindDecide, At: at, IfMatch: unit.Rev, Basis: unit.Basis, Body: &change.Decide{Outcome: change.OutcomeEstablish},
				}}}
				if i+1 < len(rows) {
					// The same approval at the address of the text below.
					other := approve
					other.Ops = []change.Op{approve.Ops[0]}
					other.Ops[0].At.Block = rows[i+1].Key
					res, err := svc.Apply(ctx, other, change.Actor{})
					require.NoError(t, err)
					require.Equal(t, change.SetRefused, res.Status)
					assert.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
				}
				res, err := svc.Apply(ctx, approve, change.Actor{})
				require.NoError(t, err)
				require.Equal(t, change.SetApplied, res.Status, "%+v", res)
				left, err := app.ReviewQueue(tab, ProjectFilter{})
				require.NoError(t, err)
				var waiting []string
				for _, r := range left.Pending {
					waiting = append(waiting, r.Target)
				}
				var want []string
				for _, r := range rows[i+1:] {
					want = append(want, r.Target)
				}
				assert.Equal(t, want, waiting)
			}
		})
	}
}

// A row shows the beginning of a long text. An approval that names the row's
// revisions holds for the texts as they were listed, to their ends.
func TestReview_ARowHoldsForItsWholeTexts(t *testing.T) {
	long := strings.Repeat("You can cancel your plan on the billing page at any time. ", 3)
	langue := strings.Repeat("Vous pouvez résilier votre abonnement à tout moment. ", 3)
	for name, tc := range map[string]struct {
		file, text, refused string
	}{
		"both as listed":                     {},
		"the end of the original changed":    {file: "plan.md", text: long + "A fee applies.\n", refused: "basis"},
		"the end of the translation changed": {file: "fr/plan.md", text: langue + "Avec frais.\n", refused: "if_match"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			app := newTestApp(t)
			tab, root := changeProject(t, app, map[string]string{
				"plan.md": long + "No fee.\n", "fr/plan.md": langue + "Sans frais.\n",
			}, []string{"plan.md"}, "{lang}/plan.md")
			queue, err := app.ReviewQueue(tab, ProjectFilter{})
			require.NoError(t, err)
			require.Len(t, queue.Pending, 1)
			row := queue.Pending[0]
			require.Contains(t, row.Source, "…")
			require.Contains(t, row.Target, "…")

			if tc.file != "" {
				require.NoError(t, os.WriteFile(filepath.Join(root, tc.file), []byte(tc.text), 0o644))
			}
			res, err := bindingService{app, tab}.Apply(ctx, change.Set{RequireBasis: true, Ops: []change.Op{{
				Kind: change.KindDecide, IfMatch: row.Rev, Basis: row.Basis,
				At:   change.Ref{Doc: filepath.ToSlash(row.Relative), Block: row.Key, Edition: model.Variant("fr")},
				Body: &change.Decide{Outcome: change.OutcomeEstablish},
			}}}, change.Actor{})
			require.NoError(t, err)
			if tc.refused == "" {
				require.Equal(t, change.SetApplied, res.Status, "%+v", res)
				return
			}
			require.Equal(t, change.SetRefused, res.Status)
			assert.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
			assert.Equal(t, tc.refused, res.Ops[0].Error.Field)
		})
	}
}
