package flow_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
)

// dropping is a script step that leaves each of the texts out of the run.
func dropping(texts ...string) tool.Tool {
	return tools.NewScriptTool(&tools.ScriptConfig{Code: `
		var texts = ["` + strings.Join(texts, `","`) + `"];
		function process(part) {
			if (part.type === "block" && texts.indexOf(part.block.source[0].content.text) >= 0) return null;
			return part;
		}`})
}

// dropAll is a script step that leaves every part out of the run.
func dropAll() tool.Tool { return tools.NewScriptTool(&tools.ScriptConfig{Code: "skip()"}) }

func pseudoFrench(t *testing.T) tool.Tool {
	t.Helper()
	pt, err := tools.NewPseudoTranslateFromConfig(nil, "fr")
	require.NoError(t, err)
	return pt
}

// leftOutRunner is a runner that notes what its runs report as left out.
func leftOutRunner() (*flow.FileRunner, map[string][]flow.LeftOutTexts) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	reported := map[string][]flow.LeftOutTexts{}
	return flow.NewFileRunner(flow.FileRunnerConfig{
		FormatReg: reg, SourceLocale: "en",
		LeftOut: func(path string, texts []flow.LeftOutTexts) { reported[filepath.Base(path)] = texts },
	}), reported
}

// The files a script leaves the text "Drop this" out of. It is the second text
// of each.
var leftOutFiles = map[string]string{
	"t.json":       `{"a": "Keep this", "b": "Drop this", "c": "Keep that"}` + "\n",
	"t.yaml":       "a: Keep this\nb: Drop this\nc: Keep that\n",
	"t.properties": "a=Keep this\nb=Drop this\nc=Keep that\n",
	"t.md":         "# Keep this\n\nDrop this\n\nKeep that\n",
	"t.html":       "<html><body><p>Keep this</p><p>Drop this</p><p>Keep that</p></body></html>\n",
	"t.txt":        "Keep this\n\nDrop this\n\nKeep that\n",
	"t.csv":        "text\nKeep this\nDrop this\nKeep that\n",
	"t.po":         "msgid \"Keep this\"\nmsgstr \"\"\n\nmsgid \"Drop this\"\nmsgstr \"\"\n",
}

// A file has a place for each of its texts. A text that a script leaves out of
// the run stays in its place, and the run reports it.
func TestFileRunner_ATextLeftOutStaysInTheFile(t *testing.T) {
	for name, content := range leftOutFiles {
		t.Run(name, func(t *testing.T) {
			runner, reported := leftOutRunner()
			dir := t.TempDir()
			in, out := filepath.Join(dir, name), filepath.Join(dir, "out", name)
			require.NoError(t, os.WriteFile(in, []byte(content), 0o644))

			require.NoError(t, runner.RunFile(t.Context(), "filter", []tool.Tool{dropping("Drop this")}, in, out, ""))
			got, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.Equal(t, content, string(got))
			assert.Equal(t, map[string][]flow.LeftOutTexts{name: {{Step: "script", Texts: []int{2}}}}, reported)
		})
	}
}

// The steps after the script receive the other texts only, and each kept text
// goes back to its own place, whichever of two scripts left it out.
func TestFileRunner_LaterStepsNeverReceiveATextLeftOut(t *testing.T) {
	runner, reported := leftOutRunner()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "t.md"), filepath.Join(dir, "fr.md")
	require.NoError(t, os.WriteFile(in, []byte("# One\n\nTwo\n\nThree\n\nFour\n\nFive\n"), 0o644))

	steps := []tool.Tool{dropping("Two", "Five"), dropping("Three"), pseudoFrench(t)}
	require.NoError(t, runner.RunFile(t.Context(), "filter", steps, in, out, "fr"))
	got, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "# ▒ Öñé ▒\n\nTwo\n\nThree\n\n▒ Ḟöüŕ ▒\n\nFive\n", string(got))
	assert.Equal(t, []flow.LeftOutTexts{{Step: "script", Texts: []int{2, 3, 5}}}, reported["t.md"], "both steps are the script tool")
}

// Another format has no place that waits for the text, so a conversion writes
// a file without it.
func TestFileRunner_AConversionIsWithoutATextLeftOut(t *testing.T) {
	runner, reported := leftOutRunner()
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	reader, err := reg.NewReader("markdown")
	require.NoError(t, err)
	writer, err := reg.NewWriter("html")
	require.NoError(t, err)
	dir := t.TempDir()
	in, out := filepath.Join(dir, "t.md"), filepath.Join(dir, "t.html")
	require.NoError(t, os.WriteFile(in, []byte(leftOutFiles["t.md"]), 0o644))

	require.NoError(t, runner.RunFileWithReaderWriter(t.Context(), "filter", []tool.Tool{dropping("Drop this")}, in, out, "", reader, writer))
	got, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Contains(t, string(got), "Keep that")
	assert.NotContains(t, string(got), "Drop this")
	assert.Empty(t, reported)
}

// A Word file is rebuilt from its original, as an entry of an archive is.
func TestRunStream_ATextLeftOutStaysInTheDocument(t *testing.T) {
	runner, reported := leftOutRunner()
	content, err := os.ReadFile(filepath.Join("..", "formats", "openxml", "testdata", "simple.docx"))
	require.NoError(t, err)
	run := func(steps ...tool.Tool) []byte {
		var out bytes.Buffer
		require.NoError(t, runner.RunStream(t.Context(), "filter", steps, bytes.NewReader(content), "simple.docx", "openxml", &out, ""))
		return out.Bytes()
	}
	assert.Equal(t, run(noopTools()...), run(dropAll()))
	require.Len(t, reported["simple.docx"], 1)
	assert.NotEmpty(t, reported["simple.docx"][0].Texts)
}

// remove-target with remove_block_if_empty leaves a block out of the run as a
// script does, and the file keeps its source text.
func TestFileRunner_RemoveTargetKeepsTheSource(t *testing.T) {
	runner, _ := leftOutRunner()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "t.po"), filepath.Join(dir, "out.po")
	require.NoError(t, os.WriteFile(in, []byte("msgid \"Save\"\nmsgstr \"Enregistrer\"\n"), 0o644))
	for _, parallel := range []int{1, 4} {
		remove := tool.Tool(tools.NewRemoveTargetTool(&tools.RemoveTargetConfig{RemoveBlockIfEmpty: true}))
		if parallel > 1 {
			remove = tool.NewParallelBlockTool(remove, parallel)
		}
		require.NoError(t, runner.RunFile(t.Context(), "clear", []tool.Tool{remove}, in, out, "fr"))
		got, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.Equal(t, "msgid \"Save\"\nmsgstr \"\"\n", string(got), "%d at once", parallel)
	}
}

// redactingAda is a redact step whose rule withholds the name "Ada Example".
func redactingAda(t *testing.T) tool.Tool {
	t.Helper()
	rt, err := tools.NewRedactTool(&tools.RedactConfig{
		Detectors: []string{tools.DetectRules},
		Rules:     []redaction.Rule{{Term: "Ada Example", Category: "person"}},
	})
	require.NoError(t, err)
	return rt
}

// A redact step reads the texts that reach it. A text that an earlier step left
// out does not, so the file cannot keep it, and the run writes no file.
func TestFileRunner_ATextLeftOutBeforeRedactStopsTheRun(t *testing.T) {
	const content = "Call us\n\nCall Ada Example\n\nThank you\n"
	drop := func() tool.Tool { return dropping("Call Ada Example") }
	recorder := flow.NewTraceRecorder()
	for name, steps := range map[string][]tool.Tool{
		"redact right after":       {drop(), redactingAda(t)},
		"another step between":     {drop(), pseudoFrench(t), redactingAda(t)},
		"redact on both sides":     {redactingAda(t), dropAll(), redactingAda(t)},
		"a wrapped redact step":    {drop(), flow.NewTracingTool(tool.NewParallelBlockTool(redactingAda(t), 4), "r", recorder)},
		"every text left out":      {dropAll(), redactingAda(t)},
		"the drop of a typed tool": {tools.NewRemoveTargetTool(&tools.RemoveTargetConfig{RemoveBlockIfEmpty: true}), redactingAda(t)},
	} {
		t.Run(name, func(t *testing.T) {
			runner, reported := leftOutRunner()
			dir := t.TempDir()
			in, out := filepath.Join(dir, "t.txt"), filepath.Join(dir, "out.txt")
			require.NoError(t, os.WriteFile(in, []byte(content), 0o644))

			err := runner.RunFile(t.Context(), "late", steps, in, out, "")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "2")
			assert.Contains(t, err.Error(), "leaves out block")
			assert.NotContains(t, err.Error(), "Ada")
			assert.NoFileExists(t, out)
			assert.Empty(t, reported)

			// A stream has no staged file, so its bytes must be without the name.
			var stream bytes.Buffer
			require.Error(t, runner.RunStream(t.Context(), "late", steps, strings.NewReader(content), "t.txt", "plaintext", &stream, ""))
			assert.NotContains(t, stream.String(), "Ada")
		})
	}
}

// inLayers is a step that runs steps over each embedded JSON layer.
func inLayers(steps ...tool.Tool) tool.Tool {
	return tools.NewLayerProcessorTool(&tools.LayerProcessorConfig{Pipelines: map[string][]tool.Tool{"json": steps}})
}

// layeredRun runs steps over a document with an embedded layer, in which the
// second text holds a name, and returns what goes to the writer.
func layeredRun(t *testing.T, steps ...tool.Tool) (string, *flow.LeftOut) {
	t.Helper()
	text := func(id, s string) *model.Part {
		return &model.Part{Type: model.PartBlock, Resource: model.NewBlock(id, s)}
	}
	root := &model.Layer{ID: "root", Format: "html"}
	child := &model.Layer{ID: "child", ParentID: "root", Format: "json"}
	parts := []*model.Part{
		{Type: model.PartLayerStart, Resource: root}, text("a", "One"),
		{Type: model.PartLayerStart, Resource: child}, text("b", "Two"), text("c", "Call Ada Example"),
		{Type: model.PartLayerEnd, Resource: child}, text("d", "Four"),
		{Type: model.PartLayerEnd, Resource: root},
	}
	builder := flow.NewFlow("layers")
	for _, s := range steps {
		builder = builder.AddTool(s)
	}
	f, err := builder.Build()
	require.NoError(t, err)
	kept := &flow.LeftOut{}
	in, out, wait := flow.NewExecutor().ExecuteWithChannels(kept.Context(t.Context()), f)
	go func() {
		defer close(in)
		for _, p := range parts {
			in <- p
		}
	}()
	received := func(yield func(*model.Part) bool) {
		for p := range out {
			if !yield(p) {
				return
			}
		}
	}
	var texts []string
	for p := range kept.Restored(received) {
		if b, ok := p.Resource.(*model.Block); ok {
			texts = append(texts, b.SourceText())
		}
	}
	require.NoError(t, wait())
	return strings.Join(texts, "|"), kept
}

// The steps of a nested pipeline have no position in the run, so a text left
// out there, or by a step before it, is never put back.
func TestLeftOut_NestedPipeline(t *testing.T) {
	drop := func() tool.Tool { return dropping("Call Ada Example") }
	for name, tc := range map[string]struct {
		steps []tool.Tool
		want  []int
	}{
		"left out and redacted in one layer":     {[]tool.Tool{inLayers(drop(), redactingAda(t))}, []int{3}},
		"every text of the layer left out":       {[]tool.Tool{inLayers(dropAll(), redactingAda(t))}, []int{2, 3}},
		"left out before the layer is redacted":  {[]tool.Tool{drop(), inLayers(redactingAda(t))}, []int{3}},
		"every part left out before":             {[]tool.Tool{dropAll(), inLayers(redactingAda(t))}, []int{1, 2, 3, 4}},
		"left out in a layer, redacted after it": {[]tool.Tool{inLayers(drop()), redactingAda(t)}, []int{3}},
		"no redact step":                         {[]tool.Tool{inLayers(drop())}, []int{3}},
	} {
		t.Run(name, func(t *testing.T) {
			got, kept := layeredRun(t, tc.steps...)
			assert.NotContains(t, got, "Ada")
			assert.Empty(t, kept.Texts())
			require.Error(t, kept.Err())
			assert.Contains(t, kept.Err().Error(), "script leaves out "+flow.LeftOutTexts{Texts: tc.want}.Numbers(10)+",")
		})
	}

	t.Run("left out after the layer was redacted", func(t *testing.T) {
		got, kept := layeredRun(t, inLayers(redactingAda(t)), dropAll())
		require.NoError(t, kept.Err())
		assert.Equal(t, "One|Two|Call |Four", got, "the stand-in is an inline code, which SourceText leaves out")
	})
	t.Run("a layer processor without pipelines", func(t *testing.T) {
		got, kept := layeredRun(t, drop(), tools.NewLayerProcessorTool(nil))
		require.NoError(t, kept.Err())
		assert.Equal(t, "One|Two|Call Ada Example|Four", got)
	})
}

// A text left out behind the redact step keeps the stand-in it had there. Only
// an unredact step puts the value back, and it does not read the text either.
func TestFileRunner_ATextLeftOutAfterRedact(t *testing.T) {
	const content = "Call us\n\nCall Ada Example\n\nThank you\n"
	run := func(t *testing.T, steps ...tool.Tool) (string, error) {
		runner, _ := leftOutRunner()
		dir := t.TempDir()
		in, out := filepath.Join(dir, "t.txt"), filepath.Join(dir, "out.txt")
		require.NoError(t, os.WriteFile(in, []byte(content), 0o644))
		if err := runner.RunFile(t.Context(), "f", steps, in, out, ""); err != nil {
			assert.NoFileExists(t, out)
			return "", err
		}
		got, err := os.ReadFile(out)
		return string(got), err
	}
	unredact := func() tool.Tool {
		ut, err := tools.NewUnredactTool(&tools.UnredactConfig{})
		require.NoError(t, err)
		return ut
	}
	got, err := run(t, redactingAda(t), dropAll())
	require.NoError(t, err)
	assert.NotContains(t, got, "Ada")
	assert.Contains(t, got, "[REDACTED:Person]")

	_, err = run(t, redactingAda(t), dropAll(), unredact())
	require.ErrorContains(t, err, "leaves out block 2,", "the other two texts hold no withheld value")

	got, err = run(t, redactingAda(t), dropping("Call us", "Thank you"), unredact())
	require.NoError(t, err)
	assert.Equal(t, content, got)
}

func TestLeftOutTexts_Numbers(t *testing.T) {
	for want, texts := range map[string][]int{
		"block 4":                   {4},
		"blocks 4 and 7":            {4, 7},
		"blocks 4, 7 and 9":         {4, 7, 9},
		"blocks 4, 7, 9 and 1 more": {4, 7, 9, 12},
	} {
		assert.Equal(t, want, flow.LeftOutTexts{Texts: texts}.Numbers(3))
	}
}

func TestLeftOut_Restored(t *testing.T) {
	part := func(id string) *model.Part {
		return &model.Part{Type: model.PartBlock, Resource: model.NewBlock(id, id)}
	}
	a, b, c, d, e := part("a"), part("b"), part("c"), part("d"), part("e")
	end := &model.Part{Type: model.PartLayerEnd, Resource: &model.Layer{ID: "l"}}
	ids := func(parts []*model.Part) string {
		var out []string
		for _, p := range parts {
			if blk, ok := p.Resource.(*model.Block); ok {
				out = append(out, blk.ID)
			} else {
				out = append(out, "end")
			}
		}
		return strings.Join(out, " ")
	}
	leave := func(kept *flow.LeftOut, parts []*model.Part, before *model.Part) {
		left := tool.LeavingOut(tool.AtStep(kept.Context(context.Background()), 0), "script")
		for _, p := range parts {
			left.Add(p)
		}
		left.Before(before)
	}

	t.Run("the first and the last text", func(t *testing.T) {
		kept := &flow.LeftOut{}
		leave(kept, []*model.Part{a}, b)
		leave(kept, []*model.Part{d, e}, end)
		assert.Equal(t, "a b c d e end", ids(slices.Collect(kept.Restored(slices.Values([]*model.Part{b, c, end})))))
	})
	t.Run("a later step leaves out the part after it", func(t *testing.T) {
		kept := &flow.LeftOut{}
		leave(kept, []*model.Part{a}, b)
		leave(kept, []*model.Part{b, c}, d)
		assert.Equal(t, "a b c d end", ids(slices.Collect(kept.Restored(slices.Values([]*model.Part{d, end})))))
	})
	t.Run("every part", func(t *testing.T) {
		kept := &flow.LeftOut{}
		leave(kept, []*model.Part{a}, b)
		leave(kept, []*model.Part{b, c, end}, nil)
		assert.Equal(t, "a b c end", ids(slices.Collect(kept.Restored(slices.Values([]*model.Part{})))))
		assert.Equal(t, []flow.LeftOutTexts{{Step: "script", Texts: []int{1, 2, 3}}}, kept.Texts())
	})
	t.Run("a run that keeps nothing", func(t *testing.T) {
		var kept *flow.LeftOut
		leave(kept, []*model.Part{a}, b)
		assert.Equal(t, "b end", ids(slices.Collect(kept.Restored(slices.Values([]*model.Part{b, end})))))
		assert.Empty(t, kept.Texts())
	})
}
