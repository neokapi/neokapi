package jobs

import (
	"strconv"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
)

func TestOlderPromptRedraftBelow(t *testing.T) {
	current := strconv.Itoa(PromptContract())
	for name, tc := range map[string]struct {
		props map[string]string
		want  int
	}{
		"ask, the default, keeps until a person decides": {nil, 0},
		"always translates again":                        {map[string]string{venue.PropertyRedraftOnContractChange: "always"}, PromptContract()},
		"never keeps":                                    {map[string]string{venue.PropertyRedraftOnContractChange: "never", PropertyRetranslatedThrough: current}, 0},
		"a person asked under this contract":             {map[string]string{PropertyRetranslatedThrough: current}, PromptContract()},
		"a person asked under an earlier contract":       {map[string]string{PropertyRetranslatedThrough: strconv.Itoa(PromptContract() - 1)}, 0},
	} {
		assert.Equal(t, tc.want, OlderPromptRedraftBelow(tc.props), name)
	}
}

// Held to the prompt contract, an AI translation a model wrote under an
// older one fails the checks, and a person's translation never does.
func TestFailsChecks_AITranslationMadeWithAnOlderPrompt(t *testing.T) {
	ctx := t.Context()
	block := func(origin model.Origin, status model.TargetStatus) *model.Block {
		b := model.NewBlock("b1", "Hello")
		b.Translatable = true
		b.SetEdition(model.EditionKey{Locale: "fr"}, model.Edition{
			Runs:   []model.Run{{Text: &model.TextRun{Text: "Bonjour"}}},
			Status: model.Status(status),
			Origin: origin,
		})
		return b
	}
	checks := PointChecks{TargetLocale: "fr", OlderPromptBelow: 2}
	older := block(model.Origin{Kind: model.OriginAI}, model.TargetStatusDraft)
	assert.True(t, FailsChecks(ctx, older, checks), "made under contract 1, held to 2")
	assert.False(t, FailsChecks(ctx, older, PointChecks{TargetLocale: "fr"}), "a project that keeps them holds nothing")
	assert.False(t, FailsChecks(ctx, block(model.Origin{Kind: model.OriginAI, PromptContract: 2}, model.TargetStatusDraft), checks))
	assert.False(t, FailsChecks(ctx, block(model.Origin{Kind: model.OriginHuman}, model.TargetStatusDraft), checks))
	assert.False(t, FailsChecks(ctx, block(model.Origin{Kind: model.OriginAI}, model.TargetStatusEstablished), checks),
		"a decided translation is not drafted again")
}
