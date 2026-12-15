package venue

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
)

func TestParseRedraftPolicy(t *testing.T) {
	for in, want := range map[string]RedraftPolicy{"": RedraftAsk, "never": RedraftNever, "ask": RedraftAsk, "always": RedraftAlways} {
		got, ok := ParseRedraftPolicy(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	_, ok := ParseRedraftPolicy("sometimes")
	assert.False(t, ok)
}

func TestEditionPromptContract(t *testing.T) {
	draft := model.Status(model.TargetStatusDraft)
	c, ok := EditionPromptContract(model.Edition{Status: draft, Origin: model.Origin{Kind: model.OriginAI}})
	assert.True(t, ok)
	assert.Equal(t, 1, c, "an AI translation recorded before contracts were stamped was made under 1")

	c, ok = EditionPromptContract(model.Edition{Status: draft, Origin: model.Origin{Kind: model.OriginAI, PromptContract: 4}})
	assert.True(t, ok)
	assert.Equal(t, 4, c)

	_, ok = EditionPromptContract(model.Edition{Status: model.Status(model.TargetStatusEstablished), Origin: model.Origin{Kind: model.OriginAI}})
	assert.False(t, ok, "a decided translation is not offered again")
	_, ok = EditionPromptContract(model.Edition{Status: draft, Origin: model.Origin{Kind: model.OriginHuman}})
	assert.False(t, ok, "a person's translation is not an AI translation")
}
