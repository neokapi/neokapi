package service

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeTool writes text as the French translation of every block.
func writeTool(name, text string) tool.Tool {
	return &tool.BaseTool{ToolName: name, Produce: func(v tool.VariantView) error {
		v.SetEdition(model.EditionKey{Locale: "fr"}, model.Edition{
			Runs: []model.Run{{Text: &model.TextRun{Text: text}}}, Status: "translated",
		})
		return nil
	}}
}

// A pass whose tools write far more than they were given is stopped, and the
// failure is that of the tool that wrote it.
func TestAPassThatGrowsWithoutEndIsStopped(t *testing.T) {
	blocks := []*model.Block{translatableBlock("a", "Hello."), translatableBlock("b", "Hello again.")}
	_, err := runBlocksThroughTools(t.Context(), "grow", []tool.Tool{
		writeTool("small", "Bonjour."),
		writeTool("large", strings.Repeat("x", growthRoom)),
	}, blocks)
	require.ErrorContains(t, err, "tool large")
	why, shown := refusal.Of(err)
	require.True(t, shown)
	assert.Equal(t, "the flow makes the content too large for the server", why.Error())
}

// A text cut into codes takes far more memory than its characters, so the codes
// count as well.
func TestAPassWeighsTheCodes(t *testing.T) {
	text := []model.Run{{Text: &model.TextRun{Text: "Hello."}}}
	codes := append([]model.Run{{Ph: &model.PlaceholderRun{Data: "<br/>", Equiv: "\n"}}}, text...)
	assert.Greater(t, runsWeight(codes), runsWeight(text)+int64(len("<br/>\n")))
	plural := []model.Run{{Plural: &model.PluralRun{Forms: map[model.PluralForm][]model.Run{"one": text, "other": codes}}}}
	assert.Greater(t, runsWeight(plural), runsWeight(text)+runsWeight(codes))
}

// The same block written again and again is weighed as it stands, not summed.
func TestAPassIsWeighedAsItStands(t *testing.T) {
	blocks := []*model.Block{translatableBlock("a", "Hello.")}
	third := strings.Repeat("x", growthRoom/3)
	out, err := runBlocksThroughTools(t.Context(), "rewrite", []tool.Tool{
		writeTool("one", third), writeTool("two", third), writeTool("three", third), writeTool("four", third),
	}, blocks)
	require.NoError(t, err)
	assert.Len(t, out, 1)
}
