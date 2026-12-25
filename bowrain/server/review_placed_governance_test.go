package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"
)

const placedGovernanceRecipe = `version: v1
name: Placed
defaults:
  source_language: en
  target_languages: [fr]
profiles:
  desktop:
    channels: [app]
  mobile:
    channels: [app]
collections:
  - name: ui
    channel: desktop/app
    content:
      - path: src/en.json
        target: "src/{lang}.json"
`

// placedGovernanceContext is the context file beside src/en.json: it places
// the tabs.* blocks at the mobile point, each held to 12 characters.
const placedGovernanceContext = `blocks:
  - keys: ["tabs.*"]
    channel: mobile/app
    max_chars: 12
`

// placedGovernanceFixture is the governing ledger fixture with a stream whose
// governance document places the item's tabs.* blocks at the mobile point,
// which binds a voice of its own, and an item holding one block at each point.
func placedGovernanceFixture(t *testing.T) (*Server, platstore.ContentStore, *platstore.Project, map[string]*venue.StoredBlock) {
	t.Helper()
	srv, cs, proj := governingLedgerFixture(t)
	ctx := t.Context()
	srv.VoiceStore.(*editorFakeVoiceStore).profiles["mobile"] = &coreprofile.VoiceProfile{
		ID: "mobile", Name: "mobile", Tone: coreprofile.ToneProfile{Formality: "casual", Guidelines: "Short and direct"},
	}

	path := filepath.Join(t.TempDir(), project.RecipeFileName)
	require.NoError(t, os.WriteFile(path, []byte(placedGovernanceRecipe), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(filepath.Dir(path), "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(path), "src", "en.json"+project.ContextFileSuffix), []byte(placedGovernanceContext), 0o644))
	recipe, err := project.Load(path)
	require.NoError(t, err)
	doc, digest, err := project.EncodeGovernance(recipe)
	require.NoError(t, err)
	applier, ok := cs.(platstore.PushApplyStore)
	require.True(t, ok)
	require.NoError(t, applier.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		return tx.(platstore.GovernanceWriter).PutProjectGovernance(ctx, &platstore.ProjectGovernance{
			ProjectID: proj.ID, Stream: "main", Digest: digest, Document: doc,
		})
	}))

	require.NoError(t, cs.StoreItem(ctx, proj.ID, "main", &platstore.Item{Name: "src/en.json", Format: "json", ItemType: "file"}))
	tab := &model.Block{ID: "b-tab", Name: "tabs.home", Translatable: true}
	tab.SetSourceText("the software home")
	body := &model.Block{ID: "b-body", Name: "body.intro", Translatable: true}
	body.SetSourceText("the software is ready for you to use")
	require.NoError(t, cs.StoreBlocksForItem(ctx, proj.ID, "main", "src/en.json", []*model.Block{tab, body}))
	stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: proj.ID, Stream: "main", ItemName: "src/en.json"})
	require.NoError(t, err)
	byName := map[string]*venue.StoredBlock{}
	for _, sb := range stored {
		byName[sb.Block.Name] = sb
	}
	require.Len(t, byName, 2)
	return srv, cs, proj, byName
}

// An approval of a block a context file's block entry places at a point of its own
// records that point's governance, the stamp a draft of the block carries,
// while a block placed nowhere records the item's own.
func TestPlatformApprovalRecordsThePlacedBlocksPoint(t *testing.T) {
	srv, cs, proj, blocks := placedGovernanceFixture(t)
	ledger := ledgerFor(t, srv, proj.ID)

	tab := ledger.governingFingerprint(t.Context(), blocks["tabs.home"], "fr")
	body := ledger.governingFingerprint(t.Context(), blocks["body.intro"], "fr")
	require.NotEmpty(t, tab)
	require.NotEmpty(t, body)
	assert.NotEqual(t, body, tab, "the placed block is governed at the mobile point")
	assert.Len(t, ledger.governing, 1, "one item's points are resolved once")

	binding := jobs.TranslateBinding{
		Store:            cs,
		Voice:            srv.VoiceStore,
		WorkspaceDefault: srv.editorVoiceContext().WorkspaceDefault,
		Terms:            termsFor(t, srv.editorVoiceContext(), "acme", proj.ID),
		Project:          proj,
		WorkspaceID:      proj.WorkspaceID,
		ProjectID:        proj.ID,
		Stream:           "main",
		ItemName:         "src/en.json",
		TargetLocale:     "fr",
	}
	governs, err := binding.Resolve(t.Context())
	require.NoError(t, err)
	assert.Equal(t, governs.Fingerprint(), body, "a block placed nowhere records the item's point")

	// The server's draft of each block is stamped with what the decision
	// records: the translate config carries the placements, and the tool
	// stamps a block through PlacedAt.
	cfg := jobs.BuildTranslateConfig(t.Context(), binding, governs)
	require.Len(t, cfg.Placements, 1)
	require.NotNil(t, cfg.Placements[0].Profile)
	assert.Equal(t, "mobile", cfg.Placements[0].Profile.ID, "the mobile point's voice drafts the placed block")
	own := coreprofile.Governance{Profile: cfg.Profile, TermRules: cfg.TermRules, Constraints: cfg.Constraints, Point: cfg.Point}
	for name, want := range map[string]string{"tabs.home": tab, "body.intro": body} {
		g, _ := coreprofile.PlacedAt(own, cfg.Placements, constraint.BlockOf(blocks[name].Block))
		assert.Equal(t, want, coreprofile.StampOf(g, "fr").ContextFP, "%s: the draft and the decision name one context", name)
	}
}
