package project

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTraceGovernanceReportsEveryRung(t *testing.T) {
	p := loadRecipe(t, ladderRecipe)

	type rung struct {
		field   string
		ref     string
		state   RungState
		profile string
	}
	project := func(tr *GovernanceTrace) []rung {
		out := make([]rung, 0, len(tr.Rungs))
		for _, r := range tr.Rungs {
			out = append(out, rung{r.Field, r.Ref.String(), r.State, r.Governance.Profile})
		}
		return out
	}

	t.Run("the item's channel wins and the coarser rungs are not reached", func(t *testing.T) {
		tr, err := p.TraceGovernance(GovernancePoint{Path: "docs/legal/terms.mdx", At: mustDate(t, "2026-03-15")})
		require.NoError(t, err)
		assert.Equal(t, []rung{
			{"collections[0].content[docs/legal/**/*.mdx].channel", "promo/legal", RungGoverns, "promo"},
			{"collections[0].channel", "evergreen/docs", RungNotReached, "evergreen"},
			{DefaultRungField, "", RungNotReached, ""},
		}, project(tr))
		require.NotNil(t, tr.Rungs[0].Governance.Validity, "the winning rung carries its window")
		assert.Equal(t, "promo", tr.Resolved.Profile)
	})

	t.Run("a rung outside its window is skipped and the next one governs", func(t *testing.T) {
		tr, err := p.TraceGovernance(GovernancePoint{Path: "docs/legal/terms.mdx", At: mustDate(t, "2026-09-15")})
		require.NoError(t, err)
		assert.Equal(t, []rung{
			{"collections[0].content[docs/legal/**/*.mdx].channel", "promo/legal", RungOutOfWindow, "promo"},
			{"collections[0].channel", "evergreen/docs", RungGoverns, "evergreen"},
			{DefaultRungField, "", RungNotReached, ""},
		}, project(tr))
		require.NotNil(t, tr.Resolved.Fallback)
		assert.Equal(t, "evergreen", tr.Resolved.Fallback.Governing)
		assert.Nil(t, tr.Rungs[1].Governance.Fallback, "the rung itself is left as declared")
	})

	t.Run("a file bound to nothing resolves at the project default", func(t *testing.T) {
		tr, err := p.TraceGovernance(GovernancePoint{Path: "README.md", At: mustDate(t, "2026-03-15")})
		require.NoError(t, err)
		assert.Equal(t, []rung{{DefaultRungField, "", RungGoverns, ""}}, project(tr))
		assert.Equal(t, DefaultVoiceField, tr.Resolved.VoiceField)
	})

	t.Run("ResolveGovernanceFor is the trace's result", func(t *testing.T) {
		for _, pt := range []GovernancePoint{
			{Path: "docs/legal/terms.mdx", At: mustDate(t, "2026-09-15")},
			{Path: "site/a.mdx", At: mustDate(t, "2025-12-01")},
			{Collection: "soon"},
		} {
			tr, err := p.TraceGovernance(pt)
			require.NoError(t, err)
			rc, err := p.ResolveGovernanceFor(pt)
			require.NoError(t, err)
			assert.Equal(t, tr.Resolved, rc)
		}
	})
}
