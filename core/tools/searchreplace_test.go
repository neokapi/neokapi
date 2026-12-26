package tools_test

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSearchReplaceTool(t *testing.T) {
	t.Parallel()
	cfg := &tools.SearchReplaceConfig{
		Pairs: []tools.ReplacePair{
			{Search: "Hello", Replace: "Hi"},
			{Search: "world", Replace: "earth"},
		},
	}
	tl := tools.NewSearchReplaceTool(cfg)

	assert.Equal(t, "search-replace", tl.Name())

	block := model.NewBlock("tu1", "Hello world")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.Equal(t, "Hi earth", resultBlock.SourceText())
}

func TestSearchReplaceToolRegex(t *testing.T) {
	t.Parallel()
	cfg := &tools.SearchReplaceConfig{
		Pairs: []tools.ReplacePair{
			{Search: `\b\d{3}\b`, Replace: "XXX", IsRegex: true},
		},
	}
	tl := tools.NewSearchReplaceTool(cfg)

	block := model.NewBlock("tu1", "Call 555 now or 123 later")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.Equal(t, "Call XXX now or XXX later", resultBlock.SourceText())
}

func TestSearchReplaceToolTarget(t *testing.T) {
	t.Parallel()
	cfg := &tools.SearchReplaceConfig{
		Pairs: []tools.ReplacePair{
			{Search: "monde", Replace: "terre"},
		},
		TargetLocale: model.LocaleFrench,
	}
	tl := tools.NewSearchReplaceTool(cfg)

	block := model.NewBlock("tu1", "Hello world")
	block.SetTargetText(model.LocaleFrench, "Bonjour le monde")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.Equal(t, "Hello world", resultBlock.SourceText()) // Source unchanged (no match).
	assert.Equal(t, "Bonjour le terre", resultBlock.TargetText(model.LocaleFrench))
}

func TestSearchReplaceToolSkipsNonTranslatable(t *testing.T) {
	t.Parallel()
	cfg := &tools.SearchReplaceConfig{
		Pairs: []tools.ReplacePair{
			{Search: "Hello", Replace: "Hi"},
		},
	}
	tl := tools.NewSearchReplaceTool(cfg)

	block := model.NewBlock("tu1", "Hello world")
	block.Translatable = false
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.Equal(t, "Hello world", resultBlock.SourceText()) // Unchanged.
}

func TestSearchReplaceConfigValidation(t *testing.T) {
	t.Parallel()
	// Empty search string.
	cfg := &tools.SearchReplaceConfig{
		Pairs: []tools.ReplacePair{
			{Search: "", Replace: "x"},
		},
	}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty search")

	// Invalid regex.
	cfg = &tools.SearchReplaceConfig{
		Pairs: []tools.ReplacePair{
			{Search: "[invalid", Replace: "x", IsRegex: true},
		},
	}
	err = cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid regex")

	// Valid config.
	cfg = &tools.SearchReplaceConfig{
		Pairs: []tools.ReplacePair{
			{Search: `\d+`, Replace: "NUM", IsRegex: true},
			{Search: "foo", Replace: "bar"},
		},
	}
	err = cfg.Validate()
	require.NoError(t, err)
}

// A pattern that matches between any two characters, or a replacement that
// repeats what it matched, multiplies a text with each pair. The tool stops
// before the text is written, and an ordinary replacement in a long text is
// far from the limit.
func TestSearchReplaceToolStopsARunawayReplacement(t *testing.T) {
	t.Parallel()
	run := func(text string, pairs ...tools.ReplacePair) (string, error) {
		tl := tools.NewSearchReplaceTool(&tools.SearchReplaceConfig{Pairs: pairs})
		block := model.NewBlock("tu1", text)
		in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
		in <- &model.Part{Type: model.PartBlock, Resource: block}
		close(in)
		err := tl.Process(t.Context(), in, out)
		return block.SourceText(), err
	}
	const tooLong = "the replacements make the text of one block too long"

	between := tools.ReplacePair{Search: `x*`, Replace: strings.Repeat("-", 1000), IsRegex: true}
	text, err := run("Hello world", between, between, between)
	require.ErrorContains(t, err, tooLong)
	assert.Equal(t, "Hello world", text, "nothing is written")

	twice := tools.ReplacePair{Search: `(?s)(.+)`, Replace: strings.Repeat("$1", 5000), IsRegex: true}
	_, err = run(strings.Repeat("a", 5000), twice)
	require.ErrorContains(t, err, tooLong)

	literal := tools.ReplacePair{Search: "a", Replace: strings.Repeat("b", 4000)}
	_, err = run(strings.Repeat("a", 5000), literal)
	require.ErrorContains(t, err, tooLong)

	long := strings.Repeat("The colour of the sea. ", 50000)
	text, err = run(long, tools.ReplacePair{Search: `\bcolour\b`, Replace: "color", IsRegex: true}, tools.ReplacePair{Search: "sea", Replace: "ocean"})
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("The color of the ocean. ", 50000), text)
}

func TestSearchReplaceToolNoPairs(t *testing.T) {
	t.Parallel()
	cfg := &tools.SearchReplaceConfig{}
	tl := tools.NewSearchReplaceTool(cfg)

	block := model.NewBlock("tu1", "Hello world")
	part := &model.Part{Type: model.PartBlock, Resource: block}
	result := processPart(t, tl, part)

	resultBlock := result.Resource.(*model.Block)
	assert.Equal(t, "Hello world", resultBlock.SourceText()) // Unchanged.
}
