package host

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/gate"
)

// The ship column is a gate verdict, not a percentage. These tests pin both
// halves of that: the verdict names the first unmet gate, and the pipeline
// column reports distance to the bar, derived from the existing gate model, so
// the number and the verdict can never disagree.

// covRow builds a LocaleCoverage the way RollupGates would, from a gate and a
// state distribution, so the rendering tests exercise the real derivation rather
// than hand-set fields.
func covRow(locale string, g gate.Gate, states ...string) LocaleCoverage {
	ladder := gate.TargetLadder()
	cov := gate.NewCoverage(states)
	lc := LocaleCoverage{Locale: locale, Total: cov.Total, Pct: map[string]int{}}
	for _, rung := range ladder {
		lc.Pct[rung] = int(cov.AtLeastPct(ladder, rung))
	}
	if len(g) == 0 {
		lc.Shippable = true
		lc.ShipProgress = 100
		lc.ShipState = ShipStateNotGated
		return lc
	}
	res := gate.Evaluate(g, cov, ladder)
	lc.Gated = true
	lc.Shippable = res.Pass
	lc.ShipState = ShipStateWithheld
	if res.Pass {
		lc.ShipState = ShipStateTranslated
	}
	lc.Pending = res.Shortfalls
	lc.ShipProgress = res.Progress
	lc.Blocking = res.Blocking
	return lc
}

func renderStatus(t *testing.T, out StatusOutput) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, out.FormatText(&b))
	return b.String()
}

// TestStatusShipColumnIsAVerdict is the shape of the reworked view: every gated
// scope reads its ship state or `blocked: <gate>`, and never a percentage.
func TestStatusShipColumnIsAVerdict(t *testing.T) {
	twoBar := gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}

	out := StatusOutput{Locales: []LocaleCoverage{
		covRow("de", twoBar, rep("translated", 4)...),
		covRow("fr", twoBar, rep("established", 4)...),
		covRow("ja", twoBar, append(rep("translated", 1), rep("", 3)...)...),
		covRow("nb", twoBar, append(rep("established", 2), rep("translated", 2)...)...),
	}}

	text := renderStatus(t, out)
	lines := map[string]string{}
	for ln := range strings.SplitSeq(text, "\n") {
		for _, loc := range []string{"de", "fr", "ja", "nb"} {
			if strings.HasPrefix(strings.TrimSpace(ln), loc+" ") {
				lines[loc] = ln
			}
		}
	}
	require.Len(t, lines, 4, "one row per scope:\n%s", text)

	assert.Contains(t, lines["de"], "blocked: review", "translated but unreviewed")
	assert.Contains(t, lines["fr"], "translated", "clears every bar")
	assert.Contains(t, lines["ja"], "blocked: translate", "the lowest unmet gate, not review")
	assert.Contains(t, lines["nb"], "blocked: review", "only the top bar is left")

	assert.NotContains(t, text, "shippable", "the verdict is a ship state, not a percentage-adjacent word")
	assert.Contains(t, text, "1 of 4 ready to ship")
}

// TestStatusPipelineColumnTracksTheGate: the bar is distance to the ship bar, so
// its percentage must equal the gate progress and read 100 exactly when ready.
func TestStatusPipelineColumnTracksTheGate(t *testing.T) {
	twoBar := gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}

	de := covRow("de", twoBar, rep("translated", 4)...)
	assert.Equal(t, 50, de.ShipProgress, "half the bar cleared")
	assert.Equal(t, "established", de.Blocking)

	fr := covRow("fr", twoBar, rep("established", 4)...)
	assert.Equal(t, 100, fr.ShipProgress)
	assert.True(t, fr.Shippable)
	assert.Empty(t, fr.Blocking)

	text := renderStatus(t, StatusOutput{Locales: []LocaleCoverage{de, fr}})
	assert.Contains(t, text, "50%")
	assert.Contains(t, text, "100%")
	assert.Contains(t, text, "█", "a bar renders on a plain writer (UTF-8, not an escape sequence)")
	assert.Contains(t, text, "░")
}

// TestStatusUngatedScopeHasNoBarAndNoVerdict: with no gate there is nothing to
// be ready for, so both columns read as not-applicable rather than inventing a
// pass.
func TestStatusUngatedScopeHasNoBarAndNoVerdict(t *testing.T) {
	row := covRow("de", nil, rep("translated", 2)...)
	assert.False(t, row.Gated)
	assert.Equal(t, "—", pipelineCell(row, true))

	text := renderStatus(t, StatusOutput{Locales: []LocaleCoverage{row}})
	assert.NotContains(t, text, "ready to ship", "no gated scope means no ship summary")
	assert.NotContains(t, text, "blocked")
}

// TestStatusPipelineDegradesInANarrowTerminal keeps the number when the bar will
// not fit: the percentage is the information, the bar is only the affordance.
func TestStatusPipelineDegradesInANarrowTerminal(t *testing.T) {
	row := covRow("de", gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}, rep("translated", 4)...)

	wide := pipelineCell(row, true)
	assert.Contains(t, wide, "█")
	assert.Contains(t, wide, "50%")

	narrow := pipelineCell(row, false)
	assert.NotContains(t, narrow, "█")
	assert.NotContains(t, narrow, "░")
	assert.Contains(t, narrow, "50%")
}

// TestStatusGridHeadersNameWhatTheyShow: the first column holds a locale, or
// a locale and a collection, and the bar column holds progress toward the
// ship gate; the headers say so. "scope" and "pipeline" never reach the grid.
func TestStatusGridHeadersNameWhatTheyShow(t *testing.T) {
	g := gate.Gate{"translated": {Pct: 100}}
	header := func(text string) string {
		for ln := range strings.SplitSeq(text, "\n") {
			if strings.Contains(ln, "blocks") {
				return strings.Join(strings.Fields(ln), " ")
			}
		}
		return ""
	}

	plain := renderStatus(t, StatusOutput{Locales: []LocaleCoverage{covRow("de", g, rep("translated", 2)...)}})
	assert.Equal(t, "locale blocks draft translated approved progress ship", header(plain), plain)

	row := covRow("de", g, rep("translated", 2)...)
	row.Collection = "docs"
	named := renderStatus(t, StatusOutput{Locales: []LocaleCoverage{row}})
	assert.Equal(t, "locale/collection blocks draft translated approved progress ship", header(named), named)

	for _, text := range []string{plain, named} {
		assert.NotRegexp(t, `(?i)\bscopes?\b|\bpipeline\b`, text)
	}
}

// TestStatusAllReadySummary: the closing line is the number a release decision
// reads, so "all ready" must be stated as such.
func TestStatusAllReadySummary(t *testing.T) {
	g := gate.Gate{"translated": {Pct: 100}}
	out := StatusOutput{Locales: []LocaleCoverage{
		covRow("de", g, rep("translated", 2)...),
		covRow("fr", g, rep("established", 2)...),
	}}
	assert.Contains(t, renderStatus(t, out), "2 of 2 ready to ship")
}

// TestStatusBlockingLabelsAreActions: the ladder rungs are lifecycle states, but
// a verdict reads as the work that clears them.
func TestStatusBlockingLabelsAreActions(t *testing.T) {
	tests := map[string]string{
		"draft":       "draft",
		"translated":  "translate",
		"established": "review",
	}
	for rung, want := range tests {
		t.Run(rung, func(t *testing.T) {
			assert.Equal(t, want, shipBlockingLabel(LocaleCoverage{Gated: true, Blocking: rung}))
		})
	}
	assert.Equal(t, "gate", shipBlockingLabel(LocaleCoverage{Gated: true}),
		"a blocked scope with no recorded rung still says something true")
	assert.Equal(t, "review", shipBlockingLabel(LocaleCoverage{
		Gated:   true,
		Pending: []gate.Shortfall{{State: "established"}},
	}), "the label falls back to the first pending shortfall")
}

// TestStatusJSONCarriesTheVerdict: the machine-readable form must expose both
// the distance and the blocking gate, so a CI job or a dashboard can render the
// same verdict without re-deriving it.
func TestStatusJSONCarriesTheVerdict(t *testing.T) {
	t.Chdir(writeStatusProject(t))
	out := runStatusJSON(t)

	nb, ok := localeCoverage(out, "nb")
	require.True(t, ok)
	assert.True(t, nb.Gated)
	assert.False(t, nb.Shippable)
	assert.Equal(t, "translated", nb.Blocking, "nb is 67% translated against a 100% bar")
	assert.Greater(t, nb.ShipProgress, 0)
	assert.Less(t, nb.ShipProgress, 100)

	ja, ok := localeCoverage(out, "ja")
	require.True(t, ok)
	assert.Equal(t, "translated", ja.Blocking)
	assert.Equal(t, 0, ja.ShipProgress, "no ja file at all")
}

// TestStatusTextOfAProjectWithNoTargetLanguage: with no target language the
// source line is the whole report. Nothing stands in for the coverage grid, so
// a one-language project reads nothing about languages it does not have. With
// no source content the source line says so, so the report is never empty. A
// project that names target languages and tracks none still says so.
func TestStatusTextOfAProjectWithNoTargetLanguage(t *testing.T) {
	source := &SourceCoverage{Total: 2, Pct: map[string]int{"written": 100, "established": 0}}
	tests := []struct {
		name    string
		out     StatusOutput
		want    string
		without []string
	}{
		{
			name:    "no target language",
			out:     StatusOutput{Source: source, Monolingual: true},
			want:    "source      2 blocks · written 100% · approved 0%\n",
			without: []string{"Monolingual", "per-language", "target"},
		},
		{
			name:    "no target language and no source content",
			out:     StatusOutput{Monolingual: true},
			want:    "source      no content yet: add files with `kapi add <pattern>`\n",
			without: []string{"Monolingual", "No target content tracked"},
		},
		{
			name:    "no target language and only unreadable content",
			out:     StatusOutput{Source: &SourceCoverage{Unreadable: []string{"okf_idml"}}, Monolingual: true},
			want:    "source      no content read: no reader for okf_idml\n",
			without: []string{"Monolingual", "no content yet"},
		},
		{
			name: "target languages with nothing tracked",
			out:  StatusOutput{Source: source},
			want: "source      2 blocks · written 100% · approved 0%\n\n" +
				"No target content tracked (no content collections with target locales).\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := renderStatus(t, tt.out)
			assert.Equal(t, tt.want, text)
			for _, s := range tt.without {
				assert.NotContains(t, text, s)
			}
		})
	}

	raw, err := json.Marshal(StatusOutput{Source: source, Monolingual: true})
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"monolingual":true`, "the JSON keeps the field")
}

func rep(state string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = state
	}
	return out
}

// TestStatus_ANewTranslationAfterADecisionWaitsForAReview: a unit whose source
// changed is stale until it has a translation of the new source. From then on a
// review is what it waits for, and the ship column and the lines below the table
// state that.
func TestStatus_ANewTranslationAfterADecisionWaitsForAReview(t *testing.T) {
	ship := map[string]gate.RuleSet{
		"no gate":                      {},
		"the gate is met":              {Rules: []gate.Rule{{Gate: gate.Gate{"translated": {Pct: 100}}}}},
		"the gate requires a decision": {Rules: []gate.Rule{{Gate: gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}}}},
	}
	for name, gates := range ship {
		t.Run(name, func(t *testing.T) {
			tally := convergence.NewCoverageTally()
			nl := convergence.Scope{Locale: "nl"}
			tally.Add(nl, "established")
			tally.AddRedrafted(nl)
			text := renderStatus(t, StatusOutput{Locales: tally.Rollup(gates)})
			assert.Contains(t, text, "blocked: review")
			assert.Contains(t, text, "1 block(s) have a new translation, because the source changed after the last decision.")
			assert.NotContains(t, text, "stale")

			tally.AddStale(nl, false)
			text = renderStatus(t, StatusOutput{Locales: tally.Rollup(gates)})
			assert.Contains(t, text, "blocked: stale")
			assert.Contains(t, text, "1 block(s) stale")
			assert.Contains(t, text, "1 still have the earlier translation")
			assert.NotContains(t, text, "wait for a person")
		})
	}
}
