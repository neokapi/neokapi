package tools_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/tool"
)

// A re-draft grant (tool.ReviewFeedbackGrant.Redraft) drafts the one unit it
// names over the target that unit holds, with its prior version in the
// prompt, and asks for no other unit. The units beside it are reference.
func TestARedraftDraftsTheNamedUnitAlone(t *testing.T) {
	t.Parallel()

	priors := &stubPriors{
		unit: "cta.start", point: "acme\x1fweb\x1fsite",
		source: "Get started", target: "Kom i gang",
	}
	cfg := baseConfig()
	cfg.Memory = priors
	cfg.Point = priors.point
	cfg.SkipMatched = true
	cfg.ReviewFeedback = tool.ReviewFeedbackGrant{Redraft: tool.FeedbackUnitKey("", "cta.start")}

	named := blockNamed("cta.start", "Get started today")
	named.SetTargetText("nb", "Kom i gang i dag")
	held := blockNamed("cta.later", "Maybe later")
	held.SetTargetText("nb", "Kanskje senere")
	empty := blockNamed("cta.never", "Never")

	p := &recordingProvider{}
	runTranslate(t, cfg, p, named, held, empty)

	require.Len(t, p.prompts, 1, "one unit is sent to the model")
	seen := flatten(p.prompts[0])
	assert.Contains(t, seen, "Get started today")
	assert.Contains(t, seen, "Kom i gang", "the prior version reaches the prompt")
	assert.Equal(t, []string{"Get started today"}, askedFor(t, p.prompts[0]))
	assert.Contains(t, seen, `- "Maybe later", translated as "Kanskje senere"`+"\n"+`- "Never"`)

	assert.Equal(t, "oversatt", named.TargetText("nb"), "the named unit is drafted over what it held")
	assert.Equal(t, "Kanskje senere", held.TargetText("nb"), "another unit keeps its target")
	assert.Empty(t, empty.TargetText("nb"), "and a unit with none stays without one")
}
