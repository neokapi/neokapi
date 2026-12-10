package host

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/tool"
)

// A block a selector places at another point is checked under the governance
// there. A change set that edits it records the fingerprint the staleness gate
// recomputes for that block: the tab label's is the mobile point's and the
// body's is the document's. An edit to both records one over the two.
func TestCommitCheck_FingerprintsAPlacedBlockWhereItSits(t *testing.T) {
	root := blockPointsProject(t)
	recipe := filepath.Join(root, project.RecipeFileName)
	app := &App{SourceLang: "en"}
	t.Cleanup(app.Shutdown)
	app.InitRegistries()
	cmd := commitCommand(t, recipe)

	blocks, err := app.readBlocks(t.Context(), filepath.Join(root, "ui", "strings.json"), "en")
	require.NoError(t, err)
	byKey := map[string]*model.Block{}
	for _, b := range blocks {
		byKey[blockKey(b)] = b
	}
	require.Contains(t, byKey, "tabs.home")
	require.Contains(t, byKey, "body")

	proj, err := project.Load(recipe)
	require.NoError(t, err)
	current, err := newContextFingerprints(app, cmd, proj, root)
	require.NoError(t, err)
	defer current.close()
	point := app.GovernancePointFor("", "ui/strings.json")
	want := map[string]string{}
	for _, key := range []string{"tabs.home", "body"} {
		g, err := current.forBlock(t.Context(), point, "en", byKey[key])
		require.NoError(t, err)
		require.NotEmpty(t, g.fingerprint)
		want[key] = g.fingerprint
	}
	require.NotEqual(t, want["tabs.home"], want["body"], "the tab sits at the mobile point, the body at the document's")

	editOf := func(key, text string) change.EditionChange {
		return editIn(t, byKey[key].CopyEditionSet(), "ui/strings.json", "", text)
	}
	cc := app.CommitCheck(cmd)

	_, got, err := cc.Check(t.Context(), []change.EditionChange{editOf("tabs.home", "Home")})
	require.NoError(t, err)
	assert.Equal(t, want["tabs.home"], got, "the placed block's fingerprint")

	_, got, err = cc.Check(t.Context(), []change.EditionChange{editOf("body", "Select here to use it")})
	require.NoError(t, err)
	assert.Equal(t, want["body"], got, "the document's fingerprint")

	both := []string{want["tabs.home"], want["body"]}
	slices.Sort(both)
	_, got, err = cc.Check(t.Context(), []change.EditionChange{editOf("tabs.home", "Home"), editOf("body", "Select here to use it")})
	require.NoError(t, err)
	assert.Equal(t, tool.OverlayConfigFingerprint(both...), got)
}
