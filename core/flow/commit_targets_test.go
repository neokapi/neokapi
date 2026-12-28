package flow

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
)

// commit-targets writes the target TargetRuns reads for the run's locale,
// whatever key it is filed under: no language (a run whose flow needs no
// target language commits under the empty locale, and the KBF reader files a
// bundle's unlabelled edition there), a malformed locale x/text reads in two steps,
// and the source language.
func TestCommitTargets_CommitsTheTargetTargetRunsReads(t *testing.T) {
	twoStep := model.LocaleID("AA-u-00-00-u-00-00")
	once := model.NormalizeLocale(twoStep)
	locales := []model.LocaleID{"", "en-US", "fr", twoStep, once, model.NormalizeLocale(once)}
	ctx := context.Background()

	for _, filed := range locales {
		for _, loc := range locales {
			b := model.NewBlock("b1", "Hello")
			b.SourceLocale = "en-US"
			b.SetTargetRuns(filed, []model.Run{model.TextR("filed")})
			b.StampTargetProvenance(filed, model.TargetStatusTranslated, model.Origin{Kind: model.OriginAI})

			sess, err := blockstore.NewMemoryStore().Begin(ctx)
			require.NoError(t, err)
			kind := blockstore.TargetOverlayKind(loc)
			require.NoError(t, newCommitTargetsTool(loc).commitOne(ctx, sess, &model.Part{Type: model.PartBlock, Resource: b}))

			var got []blockstore.TargetOverlay
			for ov, lerr := range sess.ListOverlays(kind) {
				require.NoError(t, lerr)
				var o blockstore.TargetOverlay
				require.NoError(t, json.Unmarshal(ov.Payload, &o))
				got = append(got, o)
			}
			if len(b.TargetRuns(loc)) == 0 {
				assert.Empty(t, got, "filed under %q, committed under %q", filed, loc)
				continue
			}
			require.Len(t, got, 1, "filed under %q, committed under %q", filed, loc)
			assert.Equal(t, "filed", got[0].TargetText(), "filed under %q, committed under %q", filed, loc)
			assert.Equal(t, string(model.TargetStatusTranslated), got[0].Status, "filed under %q, committed under %q", filed, loc)
		}
	}
}

// Somebody can ask for a new draft of a translation that a file has. A run that
// brings that translation back from the file leaves the draft and its request in
// the store. Any other translation of the run replaces the draft.
func TestCommitTargets_LeavesADraftThatSomebodyAskedFor(t *testing.T) {
	const inFile, draft = "Hele flåten", "Flåten"
	ctx := t.Context()
	kind := blockstore.TargetOverlayKind("nb")
	revision := model.RunsRevision(model.Variant("nb"), []model.Run{model.TextR(inFile)})
	for name, tc := range map[string]struct {
		source      string // of the stored draft
		run         string // the translation the run has
		wantText    string
		wantRequest bool
	}{
		"the run has the translation of the file":      {"Fleet", inFile, draft, true},
		"the run has the draft":                        {"Fleet", draft, draft, true},
		"the run has another translation":              {"Fleet", "Skipene", "Skipene", false},
		"the draft is for an earlier original":         {"Ships", inFile, inFile, false},
		"the run has the draft of an earlier original": {"Ships", draft, draft, false},
	} {
		t.Run(name, func(t *testing.T) {
			b := model.NewBlock("b1", "Fleet")
			b.SourceLocale = "en"
			b.SetTargetRuns("nb", []model.Run{model.TextR(tc.run)})
			sess, err := blockstore.NewMemoryStore().Begin(ctx)
			require.NoError(t, err)
			key := blockstore.OverlayKey(ctx, b.ID, b.SourceText())
			payload, err := json.Marshal(blockstore.TargetOverlay{Runs: []model.Run{model.TextR(draft)}, Provider: "demo", Config: "c",
				Source: blockstore.SourceStamp(tc.source), Replaces: revision, ReplacesApproval: "2026-12-28T10:00:00Z"})
			require.NoError(t, err)
			require.NoError(t, sess.PutOverlay(blockstore.Overlay{Kind: kind, BlockHash: key, Payload: payload}))

			require.NoError(t, newCommitTargetsTool("nb").commitOne(ctx, sess, &model.Part{Type: model.PartBlock, Resource: b}))
			o, err := sess.GetOverlay(kind, key)
			require.NoError(t, err)
			var got blockstore.TargetOverlay
			require.NoError(t, json.Unmarshal(o.Payload, &got))
			assert.Equal(t, tc.wantText, got.TargetText())
			if tc.wantRequest {
				assert.Equal(t, revision, got.Replaces)
				assert.Equal(t, "2026-12-28T10:00:00Z", got.ReplacesApproval)
				assert.Equal(t, "demo", got.Provider)
			} else {
				assert.Empty(t, got.Replaces)
				assert.Empty(t, got.ReplacesApproval)
			}
		})
	}
}
