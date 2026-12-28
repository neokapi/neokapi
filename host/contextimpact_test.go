//go:build !js

package host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/facetest"
)

// impactFixture is the navigation fixture with a governed nb context: a
// concept with a Norwegian term holds across the project, and one scoped to
// the support profile holds only at support's points. Without them every nb
// fingerprint is empty, and an empty basis is one the gate never fails.
func impactFixture(t *testing.T) (*host.App, facetest.Project, host.Command) {
	t.Helper()
	a, p, cmd := navFixture(t)
	db, err := a.ProjectDB(t.Context(), filepath.Dir(p.Recipe))
	require.NoError(t, err)
	require.NoError(t, db.Terms().AddConcept(t.Context(), termtypes.Concept{
		ID: "c-quay",
		Terms: []termtypes.Term{
			{Text: "quay", Locale: "en", Status: model.TermPreferred},
			{Text: "kai", Locale: "nb", Status: model.TermPreferred},
		},
	}))
	scoped := termtypes.Concept{
		ID: "c-ticket",
		Terms: []termtypes.Term{
			{Text: "ticket", Locale: "en", Status: model.TermPreferred},
			{Text: "billett", Locale: "nb", Status: model.TermPreferred},
		},
	}
	scoped.ScopeToProfile("support")
	require.NoError(t, db.Terms().AddConcept(t.Context(), scoped))
	return a, p, cmd
}

// scopeOf finds a collection's row in an impact answer.
func scopeOf(t *testing.T, ans *contextnav.ImpactAnswer, collection string) contextnav.ImpactScope {
	t.Helper()
	for _, s := range ans.Scopes {
		if s.Collection == collection {
			return s
		}
	}
	t.Fatalf("no scope %q in %+v", collection, ans.Scopes)
	return contextnav.ImpactScope{}
}

func nbOf(t *testing.T, s contextnav.ImpactScope) contextnav.LocaleImpact {
	t.Helper()
	for _, l := range s.Locales {
		if l.Locale == "nb" {
			return l
		}
	}
	t.Fatalf("no nb row in %+v", s.Locales)
	return contextnav.LocaleImpact{}
}

// approve records an approval on the ledger, under a governing fingerprint.
func approve(t *testing.T, w *state.WorkStore, document, unit, fingerprint string) {
	t.Helper()
	scope := document
	if key, ok, err := w.DocumentKey(t.Context(), document); err == nil && ok {
		scope = key
	}
	require.NoError(t, w.Put(t.Context(), state.UnitState{
		Scope: scope, Unit: unit, Variant: model.EditionKey{Locale: "nb"},
		Status:               model.TargetStatusEstablished,
		Decision:             state.Decision{ReviewState: "approved"},
		ContentHash:          "src-" + unit,
		TargetHash:           "tgt-" + unit,
		GoverningFingerprint: fingerprint,
	}))
}

func termRule(term, repl, scope, locale string) contextnav.Change {
	return contextnav.Change{Kind: contextnav.ChangeTermRule, Term: term, Replacement: repl, Scope: scope, Locale: locale}
}

// An added term rule stales the approvals made under the context in force,
// leaves the stale and unstamped ones as the gate reads them, and writes
// nothing: not the recipe, not a store, not the operation log.
func TestContextImpactOfATermRule(t *testing.T) {
	a, p, cmd := impactFixture(t)
	probe, err := a.ContextImpact(t.Context(), cmd, termRule("berth", "kaiplass", "", "nb"))
	require.NoError(t, err)
	require.True(t, probe.Evaluated)
	current := nbOf(t, scopeOf(t, probe, "Docs")).Fingerprint.Before
	require.NotEmpty(t, current, "the nb context is governed")
	// What a producer at Docs would stamp: the same rules, the same fold.
	point := a.GovernancePointFor("Docs", "")
	rules, err := a.ResolveTermRulesFor(cmd, "nb", point)
	require.NoError(t, err)
	proj, err := project.Load(p.Recipe)
	require.NoError(t, err)
	voices, release, err := a.VoiceLookupStore(cmd)
	require.NoError(t, err)
	defer release()
	voice, _, _, err := a.ResolveVoiceProfile(t.Context(), proj, p.Root, host.VoiceResolveOptions{Store: voices, Point: point})
	require.NoError(t, err)
	_, _, stamped := coreprofile.GovernanceContext(voice, rules, constraint.Limit{})
	require.Equal(t, stamped, current, "impact reads the fingerprint producers stamp")

	db, err := a.ProjectDB(t.Context(), filepath.Dir(p.Recipe))
	require.NoError(t, err)
	w := db.Work()
	for _, u := range []string{"u1", "u2", "u3"} {
		approve(t, w, "docs/guide.md", u, current)
	}
	approve(t, w, "docs/legacy.md", "u4", "an-older-context")
	approve(t, w, "docs/legacy.md", "u5", "")

	recipe, err := os.ReadFile(p.Recipe)
	require.NoError(t, err)
	before := storeDigest(t, a, p)

	ans, err := a.ContextImpact(t.Context(), cmd, termRule("berth", "kaiplass", "", "nb"))
	require.NoError(t, err)
	docs := nbOf(t, scopeOf(t, ans, "Docs"))
	assert.True(t, docs.Changed)
	assert.Equal(t, current, docs.Fingerprint.Before)
	assert.Equal(t, 3, docs.Current)
	assert.Equal(t, 3, docs.WouldStale, "the three approvals made under the context in force")
	assert.Equal(t, 1, docs.AlreadyStale)
	assert.Equal(t, 1, docs.Unstamped, "an approval with no basis is reported, never staled")
	assert.Greater(t, docs.TokenEstimate, 100*docs.WouldStale, "the price includes the instructions of the requests")
	assert.True(t, scopeOf(t, ans, "App").Changed, "a rule with no scope holds everywhere")
	assert.Equal(t, 3, ans.Totals.WouldStale)

	after, err := os.ReadFile(p.Recipe)
	require.NoError(t, err)
	assert.Equal(t, recipe, after, "the recipe file is byte-identical")
	assert.Equal(t, before, storeDigest(t, a, p), "impact wrote nothing")

	scoped, err := a.ContextImpact(t.Context(), cmd, termRule("berth", "kaiplass", "support", "nb"))
	require.NoError(t, err)
	assert.True(t, scopeOf(t, scoped, "Docs").Changed)
	assert.False(t, scopeOf(t, scoped, "App").Changed, "a rule scoped to support leaves the default point alone")

	other, err := a.ContextImpact(t.Context(), cmd, termRule("berth", "kaiplass", "", "de"))
	require.NoError(t, err)
	assert.Zero(t, other.Totals.Collections, "a rule for a language the project does not target changes nothing")

	shadowed, err := a.ContextImpact(t.Context(), cmd, termRule("quay", "brygge", "", "nb"))
	require.NoError(t, err)
	assert.Zero(t, shadowed.Totals.WouldStale, "the rule already in force for the term wins")
	assert.Contains(t, strings.Join(shadowed.Notes, " "), "first rule for a term wins")
}

// A move resolved over the in-memory copy of the recipe gives the fingerprint
// the moved recipe gives once it is written: the impact is the gate's answer
// after the change, not an approximation of it.
func TestContextImpactOfAMoveMatchesTheMovedRecipe(t *testing.T) {
	a, p, cmd := impactFixture(t)
	ans, err := a.ContextImpact(t.Context(), cmd, contextnav.Change{Kind: contextnav.ChangeMove, Collection: "App", To: "support/docs"})
	require.NoError(t, err)
	app := scopeOf(t, ans, "App")
	assert.True(t, app.Changed)
	assert.Empty(t, app.Before.Point)
	assert.Equal(t, "support/docs", app.After.Point)
	moved := nbOf(t, app).Fingerprint
	assert.True(t, moved.Changed(), "the support-scoped concept holds at App's new point")
	assert.False(t, scopeOf(t, ans, "Docs").Changed)

	recipe, err := os.ReadFile(p.Recipe)
	require.NoError(t, err)
	rewritten := strings.Replace(string(recipe), "  - name: App\n", "  - name: App\n    channel: support/docs\n", 1)
	require.NotEqual(t, string(recipe), rewritten)
	require.NoError(t, os.WriteFile(p.Recipe, []byte(rewritten), 0o644))

	probe, err := a.ContextImpact(t.Context(), cmd, termRule("berth", "kaiplass", "", "de"))
	require.NoError(t, err)
	assert.Equal(t, moved.After, nbOf(t, scopeOf(t, probe, "App")).Fingerprint.Before,
		"the in-memory move resolves what the written recipe resolves")
}

func TestContextImpactRefusesWhatItCannotEvaluate(t *testing.T) {
	a, _, cmd := impactFixture(t)
	_, err := a.ContextImpact(t.Context(), cmd, contextnav.Change{Kind: contextnav.ChangeMove, Collection: "App", To: "support/web"})
	require.ErrorContains(t, err, "not declared")
	_, err = a.ContextImpact(t.Context(), cmd, contextnav.Change{Kind: contextnav.ChangeVoice, Profile: "nowhere", Voice: "plain"})
	require.ErrorContains(t, err, "no profile")
	_, err = a.ContextImpact(t.Context(), cmd, contextnav.Change{Kind: contextnav.ChangeVoice, Profile: "support", Voice: "absent"})
	require.ErrorContains(t, err, "not in the project's voice store")

	ans, err := a.ContextImpact(t.Context(), cmd, contextnav.Change{
		Kind: contextnav.ChangeConstraint, Constraint: &contextnav.ConstraintChange{Point: "support/docs", Constraint: "max_length", Value: "80"},
	})
	require.NoError(t, err)
	assert.False(t, ans.Evaluated)
	assert.Equal(t, "impact cannot preview a constraint change. Existing constraints still apply when comparing governance", ans.Unsupported)
}

func TestContextImpactOverMCPIsTheHostAnswer(t *testing.T) {
	a, p, cmd := impactFixture(t)
	want, err := a.ContextImpact(t.Context(), cmd, termRule("berth", "kaiplass", "", "nb"))
	require.NoError(t, err)
	session := mcpSession(t, a)
	res, err := session.CallTool(t.Context(), mcpCall("context_impact", map[string]any{
		"kind": "term_rule", "term": "berth", "replacement": "kaiplass", "locale": "nb", "project": p.Recipe,
	}))
	require.NoError(t, err)
	require.False(t, res.IsError, "%+v", res.Content)
	var got contextnav.ImpactAnswer
	require.NoError(t, json.Unmarshal(structuredJSON(t, res), &got))
	assert.Equal(t, want, &got)
}
