package cli

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
	facefixture "github.com/neokapi/neokapi/host/facetest/fixture"
	"github.com/neokapi/neokapi/host/output"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The CLI leg of the face parity contract.
//
// Each question is asked through the verb a person types, parsed from the
// structured document the verb prints, projected into the contract's shapes and
// compared against the record every face is held to (host/facetest). The verb is
// driven rather than the host function it calls, because a face's own entry
// point is where a face drifts: a flag defaulted differently, a field dropped
// on the way to the renderer, a limit applied twice.

// runVerb executes one kapi verb against the fixture and returns its stdout.
func runVerb(t *testing.T, a *App, build func(*App) *cobra.Command, args ...string) string {
	t.Helper()
	root := &cobra.Command{Use: "kapi"}
	AddCommandGroups(a, root)
	output.AddPersistentFlags(root.PersistentFlags())
	root.AddCommand(build(a))
	root.SetArgs(args)
	root.SilenceUsage, root.SilenceErrors = true, true

	// stdout is the verb's result and stderr its progress and warnings,
	// which a slow run writes and a fast one does not, so the result is
	// read from stdout alone.
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	require.NoError(t, root.Execute(), "verb failed: %s%s", out.String(), errOut.String())
	return out.String()
}

func TestFaceParity_CLIMatchesTheRecord(t *testing.T) {
	p := facetest.Write(t)
	want := facetest.Golden(t)

	t.Run("context <path>", func(t *testing.T) {
		out := runVerb(t, &App{}, NewContextCmd, "context", p.ContextPath, "--json",
			"--limit", "10")
		var answer host.ContextAnswer
		require.NoError(t, json.Unmarshal([]byte(out), &answer), "context --json is a structured document")
		assert.Equal(t, want.ContextAt, facetest.ContextFactsFrom(&answer))
	})

	t.Run("context search", func(t *testing.T) {
		out := runVerb(t, &App{}, NewContextCmd, "context", "search", p.SearchQuery, "--json",
			"--limit", "10")
		var result host.ContextSearchResult
		require.NoError(t, json.Unmarshal([]byte(out), &result))
		assert.Equal(t, want.ContextSearch, facetest.SearchFactsFrom(&result))
	})

	t.Run("check", func(t *testing.T) {
		out := runVerb(t, &App{}, NewCheckCmd, "check", p.CheckPath,
			"--profile-file", ".kapi/voice.yaml", "--json", "--no-fail")
		var report check.Report
		require.NoError(t, json.Unmarshal([]byte(out), &report))
		assert.Equal(t, want.Check, facetest.CheckFactsFrom(report))
	})

	t.Run("context navigation", func(t *testing.T) {
		verb := func(out any, args ...string) {
			t.Helper()
			raw := runVerb(t, &App{}, NewContextCmd, append(append([]string{"context"}, args...), "--json")...)
			require.NoError(t, json.Unmarshal([]byte(raw), out), "%v --json is a structured document", args)
		}
		ans := facefixture.NavAnswers{
			Concept: &contextnav.NeighboursAnswer{}, Map: &contextnav.MapSummary{},
			Zoom: &contextnav.MapSummary{}, SameTerms: &contextnav.SimilarAnswer{},
		}
		verb(ans.Concept, "neighbours", "term:"+facefixture.NavConcept)
		verb(ans.Map, "map")
		verb(ans.Zoom, "map", facefixture.NavPoint)
		ans.Slice, ans.Market = &contextnav.MapSummary{}, &contextnav.MapSummary{}
		verb(ans.Slice, "map", "--by", facefixture.NavSliceAxis, "--where", facefixture.NavSliceWhere)
		verb(ans.Market, "map", "--by", facefixture.NavMarketAxis)
		ans.Unset = &contextnav.MapSummary{}
		verb(ans.Unset, "map", "--by", facefixture.NavUnsetAxis, "--where", facefixture.NavUnsetWhere)
		ans.Terms, ans.Voices, ans.SliceTerms = &contextnav.LensSummary{}, &contextnav.LensSummary{}, &contextnav.LensSummary{}
		verb(ans.Terms, "map", "--lens", "terms")
		verb(ans.Voices, "map", "--lens", "voices")
		verb(ans.SliceTerms, "map", "--lens", "terms", "--where", facefixture.NavSliceWhere)
		doc := &contextnav.NeighboursAnswer{}
		verb(doc, "neighbours", "document:"+facefixture.NavDocument)
		verb(ans.SameTerms, "similar", "block:"+facefixture.NavBlockKey(t, doc), "--mode", "terms")
		ans.Block = &contextnav.NeighboursAnswer{}
		verb(ans.Block, "neighbours", "block:"+facefixture.NavBlockKey(t, doc))
		assert.Equal(t, want.Nav, facefixture.NavFactsFrom(ans))
	})

	t.Run("context impact", func(t *testing.T) {
		raw := runVerb(t, &App{}, NewContextCmd, "context", "impact",
			"--term-rule", facefixture.NavImpactTerm+"="+facefixture.NavImpactReplacement,
			"--locale", facefixture.NavImpactLocale, "--json")
		var ans contextnav.ImpactAnswer
		require.NoError(t, json.Unmarshal([]byte(raw), &ans), "impact --json is a structured document")
		assert.Equal(t, want.Impact, facefixture.ImpactFactsFrom(&ans))
	})

	// Last, because it records an approval the questions above must not see.
	t.Run("context explain and decision", func(t *testing.T) {
		verb := func(out any, args ...string) {
			t.Helper()
			raw := runVerb(t, &App{}, NewContextCmd, append(append([]string{"context"}, args...), "--json")...)
			require.NoError(t, json.Unmarshal([]byte(raw), out), "%v --json is a structured document", args)
		}
		explain := &contextnav.ExplainAnswer{}
		verb(explain, "explain", facefixture.ExplainPath)
		facetest.ApproveDecision(t, p)
		person := &contextnav.NeighboursAnswer{}
		verb(person, "neighbours", "person:")
		decision := &contextnav.DecisionContextAnswer{}
		verb(decision, "decision", facefixture.DecisionRef(t, person))
		assert.Equal(t, want.Governance, facetest.GovernanceFacts{
			Explain: facefixture.ExplainFactsFrom(explain), Decision: facefixture.DecisionFactsFrom(decision),
		})
	})
}

// Status is driven separately: the verb declares its own --json, and it is one
// of the two questions the MCP surface does not answer at all.
func TestFaceParity_CLIStatusMatchesTheRecord(t *testing.T) {
	facetest.Write(t)
	want := facetest.Golden(t)

	out := runVerb(t, &App{}, NewStatusCmd, "status", "--json")
	var status host.StatusOutput
	require.NoError(t, json.Unmarshal([]byte(out), &status), "status --json is a structured document")

	got := facetest.StatusFacts{Project: status.Project}
	seen := map[string]bool{}
	for _, lc := range status.Locales {
		if lc.Collection != "" && !seen[lc.Collection] {
			seen[lc.Collection] = true
			got.Collections = append(got.Collections, lc.Collection)
		}
		got.Locales = append(got.Locales, facetest.LocaleFacts{
			Locale:     lc.Locale,
			Translated: lc.Pct["translated"],
		})
	}
	facetest.SortLocales(got.Locales)
	assert.Equal(t, want.Status, got)
}
