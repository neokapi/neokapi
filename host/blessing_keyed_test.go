//go:build !js

package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
)

// A decision names its block by unit key: the block's Key, else its Name, else
// its reader id (model.Block.UnitKey). Formats that address their entries by
// key give a block a Name its positional id does not carry, so the block
// cache indexes the unit key beside the id, and both the context graph's
// blesses edges and navigation join on it.
//
// The key-value catalogs are the family whose readers name blocks by key; the
// bilingual formats address a unit by its id, which is already the unit key.
// Each catalog reader is held to it, since each derives the name its own way.
var keyedFormats = []struct {
	family, format, file, content string
}{
	{"catalog-keyvalue", "json", "app.json", `{"alerts": {"acknowledge": "Acknowledge"}, "title": "Title"}` + "\n"},
	{"catalog-keyvalue", "yaml", "app.yaml", "alerts:\n  acknowledge: Acknowledge\ntitle: Title\n"},
	{"catalog-keyvalue", "properties", "app.properties", "alerts.acknowledge=Acknowledge\ntitle=Title\n"},
	{"catalog-keyvalue", "androidxml", "strings.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
  <string name="alerts_acknowledge">Acknowledge</string>
  <string name="title">Title</string>
</resources>
`},
	{"catalog-keyvalue", "resx", "app.resx", `<?xml version="1.0" encoding="utf-8"?>
<root>
  <data name="AlertsAcknowledge" xml:space="preserve"><value>Acknowledge</value></data>
  <data name="Title" xml:space="preserve"><value>Title</value></data>
</root>
`},
}

func TestKeyedBlocksJoinTheirDecisions(t *testing.T) {
	for _, tc := range keyedFormats {
		t.Run(tc.family+"/"+tc.format, func(t *testing.T) {
			devenvtest.DataRoot(t)
			t.Setenv("KAPI_NO_PROJECT", "")
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, "src"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(root, "src", tc.file), []byte(tc.content), 0o644))
			recipe := filepath.Join(root, project.RecipeFileName)
			require.NoError(t, os.WriteFile(recipe, []byte(`version: v1
name: keyed
defaults:
  source_language: en
  target_languages: [fr]
collections:
  - name: app
    path: "src/`+tc.file+`"
    format: `+tc.format+`
`), 0o644))
			readProjectContext(t, root)

			a := &App{}
			a.InitRegistries()
			t.Cleanup(a.Shutdown)
			ctx := context.Background()
			extractNow(t, a, recipe)

			proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
			require.NoError(t, err)
			pctx := project.NewProjectContext(proj, recipe)
			resolved, err := pctx.ResolveContent(a.FormatReg)
			require.NoError(t, err)
			require.Len(t, resolved, 1)
			read, _, err := project.ReadSourceBlocks(ctx, a.FormatReg, root, resolved[0].Format, resolved[0].Path, pctx.SourceLocale, "", pctx.FormatConfigFor(resolved[0].Format, resolved[0].Item))
			require.NoError(t, err)

			doc := "src/" + tc.file
			keyed := 0
			var units []string
			for _, b := range read {
				if !b.Translatable {
					continue
				}
				units = append(units, b.UnitKey())
				if b.UnitKey() != b.ID {
					keyed++
				}
			}
			require.NotEmpty(t, units)
			require.Positive(t, keyed, "the %s reader names its blocks by key, which is what this test is about", tc.format)

			db, err := a.ProjectDB(ctx, root)
			require.NoError(t, err)
			cached := map[string]blockstore.UnitBlock{}
			require.NoError(t, db.BlocksAutocommit().(blockstore.UnitLister).BlockUnits(ctx, func(u blockstore.UnitBlock) error {
				cached[u.Unit] = u
				return nil
			}))
			work := db.Work()
			docKey := a.DocumentScope(ctx, root, filepath.Join(root, "src", tc.file))
			for _, unit := range units {
				u, ok := cached[unit]
				require.True(t, ok, "the block cache indexes unit %q", unit)
				assert.Equal(t, doc, u.Document)
				require.NoError(t, work.Put(ctx, state.UnitState{
					Scope: docKey, Unit: unit, Variant: model.Variant("fr"),
					Status:   model.TargetStatusEstablished,
					Decision: state.Decision{ReviewState: ReviewDecisionApproved},
				}))
			}

			// The context graph binds each decision to its block.
			delta, err := blessingDelta(ctx, ProjectScope(proj), db.BlocksAutocommit(), work)
			require.NoError(t, err)
			blessed := map[string]bool{}
			for _, e := range delta.Edges {
				if e.Label == contextgraph.EdgeBlesses {
					if n, ok := contextgraph.ParseNodeID(e.Target); ok {
						blessed[n.Local] = true
					}
				}
			}
			for _, unit := range units {
				assert.True(t, blessed[cached[unit].Hash], "unit %q gets its blesses edge", unit)
			}

			// Navigation reaches a block's decisions from the block.
			cmd := NewEnvCommand(ctx, "context-nav")
			AddProjectFlag(cmd)
			require.NoError(t, cmd.Flags().Set("project", recipe))
			for _, unit := range units {
				ans, err := a.ContextNeighbours(ctx, cmd, contextnav.NeighboursRequest{
					Node: contextnav.Ref{Kind: contextnav.KindBlock, ID: cached[unit].Hash}, Relation: "blessed_by",
				})
				require.NoError(t, err)
				require.Len(t, ans.Shelves, 1)
				assert.Equal(t, 1, ans.Shelves[0].Total, "block %q lists its decision", unit)
			}
		})
	}
}
