package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// TestPull_AValueOutsideTheBlocksFollowsTheSource pins that a pull writes
// every translation from its source's skeleton, including one the server sent
// nothing new for. A narration sidecar's setup command is not translated, so
// a change to it in the master reaches no block and the server never sends the
// sidecar's item again. The pull still writes the sidecar with the master's
// command and the translation its file holds, a second pull leaves the file
// untouched, and a translation no file holds yet is not created.
func TestPull_AValueOutsideTheBlocksFollowsTheSource(t *testing.T) {
	ctx := context.Background()
	const (
		master  = "demos/a/demo.yaml"
		sidecar = "demos/a/demo.nb.yaml"
		other   = "demos/b/demo.yaml"
	)
	p := newPulling(t, "nb", coreproj.Collection{Name: "demos", Base: "demos",
		Content: []coreproj.ContentItem{{
			Path: "*/demo.yaml", Target: "{dir}/demo.{lang}.yaml",
			Format: &coreproj.FormatSpec{Name: "yaml", Config: map[string]any{"key_path_patterns": []any{"title"}}},
		}}},
		map[string]string{
			master:  "title: Hello world\nsetup: kapi store import ./context\n",
			sidecar: "title: Hei verden\nsetup: kapi store import ./context\n",
			other:   "title: Untranslated\nsetup: kapi up\n",
		})

	// The first pull brings the sidecar's translation.
	local, err := p.conn.readBlocks(ctx, filepath.Join(p.root, master), "yaml")
	require.NoError(t, err)
	for _, b := range local {
		if b.Translatable {
			b.SetTargetRuns("nb", []model.Run{model.TextR("Hei verden")})
			p.served = append(p.served, apiclient.BlockToSyncBlock(b, master))
		}
	}
	require.Len(t, p.served, 1)
	_, err = p.conn.Pull(ctx, venueconn.PullOptions{})
	require.NoError(t, err)

	// The master's command changes, and the server has nothing new.
	require.NoError(t, os.WriteFile(filepath.Join(p.root, master), []byte("title: Hello world\nsetup: kapi store import --yes ./context\n"), 0o644))
	p.served = nil
	res, err := p.conn.Pull(ctx, venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, "title: Hei verden\nsetup: kapi store import --yes ./context\n", p.read(t, sidecar),
		"the sidecar takes the master's command and keeps its translation")
	assert.Equal(t, 1, res.FilesWritten)
	assert.NoFileExists(t, filepath.Join(p.root, "demos/b/demo.nb.yaml"), "a translation no file holds is not created")

	// A file that already follows its source is not written again.
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(p.root, sidecar), old, old))
	res, err = p.conn.Pull(ctx, venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Zero(t, res.FilesWritten)
	info, err := os.Stat(filepath.Join(p.root, sidecar))
	require.NoError(t, err)
	assert.True(t, info.ModTime().Equal(old), "the second pull left the file untouched")
}

// TestPull_AFrozenLanguageFollowsTheSource pins that the follow pass covers
// the recipe's frozen languages. A frozen language keeps its translations and
// gets no new ones, so the server sends nothing for it. A value outside the
// blocks that changed in the master still reaches its file, which keeps its
// translation.
func TestPull_AFrozenLanguageFollowsTheSource(t *testing.T) {
	ctx := context.Background()
	const (
		master  = "demos/a/demo.yaml"
		sidecar = "demos/a/demo.nb.yaml"
	)
	p := newPulling(t, "qpa", coreproj.Collection{Name: "demos", Base: "demos",
		Content: []coreproj.ContentItem{{
			Path: "*/demo.yaml", Target: "{dir}/demo.{lang}.yaml",
			Format: &coreproj.FormatSpec{Name: "yaml", Config: map[string]any{"key_path_patterns": []any{"title"}}},
		}}},
		map[string]string{
			master:  "title: Hello world\nsetup: kapi store import --yes ./context\n",
			sidecar: "title: Hei verden\nsetup: kapi store import ./context\n",
		})
	// nb is frozen in the recipe on disk, which the change service reads, and
	// in the connector's copy, which picks the languages to pull.
	recipe, err := coreproj.Load(p.conn.project.RecipePath())
	require.NoError(t, err)
	recipe.Defaults.FrozenLanguages = []model.LocaleID{"nb"}
	require.NoError(t, coreproj.Save(p.conn.project.RecipePath(), recipe))
	p.conn.project.Recipe.Defaults.FrozenLanguages = recipe.Defaults.FrozenLanguages

	res, err := p.conn.Pull(ctx, venueconn.PullOptions{})
	require.NoError(t, err)
	assert.Equal(t, "title: Hei verden\nsetup: kapi store import --yes ./context\n", p.read(t, sidecar),
		"the frozen sidecar takes the master's command and keeps its translation")
	assert.Equal(t, 1, res.FilesWritten)
}
