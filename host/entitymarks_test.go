package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/tool"
)

const noMarks = "redact detects entities by the marks an entity-extract step leaves, and this text has none"

// `kapi exec redact` with entity detection writes no file from a document that
// brings no entity marks along, since it would write each name as it stands.
func TestToolRun_RedactByEntitiesNeedsMarks(t *testing.T) {
	isolateKapiEnv(t)
	onlyDemoProvider(t)
	dir := t.TempDir()
	page := filepath.Join(dir, "page.txt")
	require.NoError(t, os.WriteFile(page, []byte("Go on.\n\nAsk Ada Lovelace.\n"), 0o600))
	a := &App{SourceLang: "en"}
	a.InitRegistries()
	run := func(name, in, out string, config map[string]any, build func() (tool.Tool, error)) error {
		return a.RunToolOnFiles(t.Context(), ToolRunConfig{
			ToolName: name, Files: []string{in}, OutputTemplate: out, ToolConfig: config, NewTool: build,
		})
	}
	redact := func(in, out string, config map[string]any) error {
		return run("redact", in, out, config, func() (tool.Tool, error) {
			return a.ToolReg.NewToolWithConfig(registry.ToolID("redact"), config, "")
		})
	}

	for what, config := range map[string]map[string]any{
		"categories":         {"entity_types": []string{"person"}},
		"the detector":       {"detectors": []string{"entities"}},
		"both kinds of them": {"detectors": []string{"rules", "entities"}},
	} {
		t.Run(what, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.txt")
			require.ErrorContains(t, redact(page, out, config), noMarks)
			assert.NoFileExists(t, out)
		})
	}
	out := filepath.Join(dir, "rules.txt")
	require.NoError(t, redact(page, out, map[string]any{"detectors": []string{"rules"}, "rules": []any{map[string]any{"term": "Ada Lovelace", "category": "person"}}}))
	assert.FileExists(t, out)

}

// The same holds for a package.
func TestKpzTransform_RedactByEntitiesNeedsMarks(t *testing.T) {
	isolateKapiEnv(t)
	a, work := kpzWorkspace(t, "")
	require.ErrorContains(t, runToolOnKpz(a, work, "redact", map[string]any{"entity_types": []string{"person"}}), noMarks)
}

// A document whose reader marked a name is redacted, and one with no text has
// nothing to refuse.
func TestChainFor_RedactByEntitiesReadsTheMarksOfADocument(t *testing.T) {
	a := &App{SourceLang: "en"}
	a.InitRegistries()
	config := map[string]any{"entity_types": []string{"person"}}
	redact, err := a.ToolReg.NewToolWithConfig(registry.ToolID("redact"), config, "")
	require.NoError(t, err)
	chain, err := a.chainFor(toolRunPolicy{}, "redact", config, redact)
	require.NoError(t, err)

	marked := model.NewBlock("b2", "Ask Ada Lovelace.")
	marked.AddOverlaySpan(model.OverlayEntity, model.Span{ID: "e1", Range: model.RangeAnchorForBytes(marked.SourceRuns(), 4, 16),
		Value: &model.EntityAnnotation{Text: "Ada Lovelace", Type: model.EntityPerson}})
	parts, err := runChain(t.Context(), chain.tools(chain.main), []*model.Part{
		{Type: model.PartBlock, Resource: model.NewBlock("b1", "Go on.")}, {Type: model.PartBlock, Resource: marked},
	})
	require.NoError(t, err)
	require.Len(t, parts, 2)
	assert.NotContains(t, model.RunsText(parts[1].Resource.(*model.Block).SourceRuns()), "Ada")

	parts, err = runChain(t.Context(), chain.tools(chain.main), []*model.Part{{Type: model.PartBlock, Resource: model.NewBlock("b1", " ")}})
	require.NoError(t, err)
	assert.Len(t, parts, 1)
}
