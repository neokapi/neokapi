package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
)

// A target identical to its source is a heuristic's guess at "nobody translated
// this", and the project has two ways of answering it outright: its terms, and a
// decision bound to that exact pairing. Three surfaces take the same answer: the
// checks gate `kapi check` fails on, the exclusion set that demotes a unit below
// `translated` during `kapi up`, and the findings a review surface shows.

// identicalProject writes a project whose target catalog holds one legitimately
// identical string (a product name), one real translation, and one unit that
// drops its source's placeholder. dnt binds a terms concept keeping the product
// name unchanged in the target locale.
func identicalProject(t *testing.T, dnt bool) string {
	t.Helper()
	if !dnt {
		return identicalProjectKeeping(t)
	}
	return identicalProjectKeeping(t, termtypes.Concept{
		ID: "brand",
		Terms: []termtypes.Term{
			{Text: "Compass", Locale: model.LocaleEnglish, Status: model.TermPreferred},
			{Text: "Compass", Locale: model.LocaleID("nb"), Status: model.TermPreferred},
		},
	})
}

// identicalProjectKeeping is identicalProject with the given concepts in its
// terms store.
func identicalProjectKeeping(t *testing.T, concepts ...termtypes.Concept) string {
	t.Helper()
	devenvtest.DataRoot(t)
	// The dogfood recipe at the repo root is found by an upward walk from any
	// cwd; an empty value does NOT disable discovery, so the fixture below is
	// what these Apps must bind to.
	t.Setenv("KAPI_NO_PROJECT", "")
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "locales", "en"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "locales", "nb"), 0o755))

	recipe := `version: v1
name: identical
defaults:
  source_language: en
  target_languages: [nb]
collections:
  - path: "locales/en/*.json"
    target: "locales/{lang}/*.json"
`
	require.NoError(t, os.WriteFile(filepath.Join(root, "kapi.yaml"), []byte(recipe), 0o644))
	write := func(rel, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, rel), []byte(body), 0o644))
	}
	write("locales/en/app.json", `{"brand":"Compass","greet":"Hello","code":"Hi {name}"}`)
	write("locales/nb/app.json", `{"brand":"Compass","greet":"Hei","code":"Hei"}`)

	if len(concepts) > 0 {
		seedProjectStore(t, root, func(db *projectdb.DB) {
			for _, c := range concepts {
				require.NoError(t, db.Terms().AddConcept(t.Context(), c))
			}
		})
	}
	return root
}

// identicalApp builds an App bound to the fixture's source language.
func identicalApp() *App {
	a := &App{}
	a.InitRegistries()
	a.SourceLang = "en"
	return a
}

// gateFindings runs the checks gate over the fixture and returns the messages it
// reported, plus whether the gate passed.
func gateFindings(t *testing.T, root string) (msgs []string, pass bool) {
	t.Helper()
	a := identicalApp()
	defer a.Shutdown()
	proj, err := project.LoadWithOptions(filepath.Join(root, "kapi.yaml"), project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	cmd := NewEnvCommand(context.Background(), "check")
	AddProjectFlag(cmd)
	require.NoError(t, cmd.Flags().Set("project", filepath.Join(root, "kapi.yaml")))
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)

	gate, err := a.verifyChecks(cmd, proj, root, units, nil, nil)
	require.NoError(t, err)
	for _, f := range gate.Findings {
		msgs = append(msgs, f.Message)
	}
	return msgs, gate.Pass
}

// excludedUnits runs the loop's check exclusions over the fixture and returns
// how many units it would demote below `translated`.
func excludedUnits(t *testing.T, root string) int {
	t.Helper()
	a := identicalApp()
	defer a.Shutdown()
	proj, err := project.LoadWithOptions(filepath.Join(root, "kapi.yaml"), project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	cmd := NewEnvCommand(context.Background(), "up")
	AddProjectFlag(cmd)
	require.NoError(t, cmd.Flags().Set("project", filepath.Join(root, "kapi.yaml")))
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)

	excl, err := a.computeLoopCheckExclusions(context.Background(), cmd, proj, root, units)
	require.NoError(t, err)
	return excl.totalFailing()
}

// translatedUnits is how many units of the fixture coverage counts as
// translated, of the three it has.
func translatedUnits(t *testing.T, root string) int {
	t.Helper()
	a := identicalApp()
	defer a.Shutdown()
	proj, err := project.LoadWithOptions(filepath.Join(root, "kapi.yaml"), project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	cov, err := a.ComputeShipCoverage(t.Context(), proj, root, units, nil)
	require.NoError(t, err)
	require.Len(t, cov, 1)
	require.Equal(t, 3, cov[0].Total)
	return cov[0].AtLeast["translated"]
}

// reviewFindings returns what a review surface shows for one unit of the
// fixture's translation, whether or not the unit still waits for review.
func reviewFindings(t *testing.T, root, key string) (msgs []string) {
	t.Helper()
	a := identicalApp()
	defer a.Shutdown()
	recipe := filepath.Join(root, "kapi.yaml")
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	require.Len(t, units, 1)
	blocks, missing, err := a.bilingualBlocks(t.Context(), units[0])
	require.NoError(t, err)
	require.False(t, missing)
	i := indexOfBlockKey(blocks, key)
	require.GreaterOrEqual(t, i, 0)
	checks := a.NewReviewPointResolver(bindingsCmd(t, recipe), root).
		DocumentChecks(t.Context(), units[0].Collection, units[0].SourcePath, "en", "nb", blocks)
	for _, f := range checks.Findings(t.Context(), blocks[i]) {
		assert.True(t, f.Target, "the finding is about the translation: %s", f.Message)
		msgs = append(msgs, f.Message)
	}
	return msgs
}

// approveIdentical approves the product-name unit for nb through the real review
// path, so the decision binds both halves of the pairing a live approval would.
func approveIdentical(t *testing.T, root, key string) {
	t.Helper()
	a := identicalApp()
	defer a.Shutdown()
	ok, err := decideUnit(context.Background(), a, filepath.Join(root, "kapi.yaml"),
		ReviewUnitRef{File: filepath.Join("locales", "nb", "app.json"), Key: key, Locale: "nb"}, ReviewDecisionApproved, "")
	require.NoError(t, err)
	require.True(t, ok, "the fixture unit must be approvable")
}

// TestIdenticalTarget_EverySurfaceReadsTheSameRule holds the rule on all three
// surfaces at once: whatever settles the identity settles it for the gate, for
// the coverage and for Review, and whatever does not is reported by each.
func TestIdenticalTarget_EverySurfaceReadsTheSameRule(t *testing.T) {
	tests := []struct {
		name string
		// setup prepares the project and returns its root.
		setup func(t *testing.T) string
		// identicalReported is whether the product name is still reported as
		// untranslated; excluded is how many units the loop demotes.
		identicalReported bool
		excluded          int
	}{
		{
			name:              "an identical target nobody decided is still suspicious",
			setup:             func(t *testing.T) string { return identicalProject(t, false) },
			identicalReported: true,
			// The identical unit and the placeholder-dropping one.
			excluded: 2,
		},
		{
			name: "an approval settles the question the rule asks",
			setup: func(t *testing.T) string {
				root := identicalProject(t, false)
				approveIdentical(t, root, "brand")
				return root
			},
			identicalReported: false,
			excluded:          1,
		},
		{
			name:              "the project's terms settle it without any decision",
			setup:             func(t *testing.T) string { return identicalProject(t, true) },
			identicalReported: false,
			excluded:          1,
		},
		{
			// Translating the term fails the terminology gate, so keeping it has
			// to pass this one.
			name: "a term marked do-not-translate settles it, with no rendering given",
			setup: func(t *testing.T) string {
				return identicalProjectKeeping(t, termtypes.Concept{
					ID: "brand", DoNotTranslate: true,
					Terms: []termtypes.Term{{Text: "Compass", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
				})
			},
			identicalReported: false,
			excluded:          1,
		},
		{
			name: "an approval on a unit that drops a placeholder licenses nothing",
			setup: func(t *testing.T) string {
				root := identicalProject(t, false)
				approveIdentical(t, root, "code")
				return root
			},
			identicalReported: true,
			excluded:          2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.setup(t)

			msgs, pass := gateFindings(t, root)
			identical := false
			for _, m := range msgs {
				if m == "Target is identical to source" {
					identical = true
				}
			}
			assert.Equal(t, tc.identicalReported, identical,
				"the checks gate's reading of the identical target: %v", msgs)
			if tc.identicalReported {
				assert.Equal(t, []string{"Target is identical to source"}, reviewFindings(t, root, "brand"))
			} else {
				assert.Empty(t, reviewFindings(t, root, "brand"))
			}
			// The placeholder drop fails the gate in every case, so a passing gate
			// would mean the fixture stopped exercising it.
			assert.False(t, pass, "the placeholder-dropping unit fails the gate throughout")

			assert.Equal(t, tc.excluded, excludedUnits(t, root),
				"the loop's exclusions must reach the same verdict as the gate")

			translated := 3
			if tc.identicalReported {
				translated = 2
			}
			assert.Equal(t, translated, translatedUnits(t, root), "a text reported as untranslated is not counted as translated")
		})
	}
}

// TestIdenticalTarget_ApprovalDoesNotSurviveAnEdit: the approval settles the
// pairing it read, not the string. Editing the translation retires it, and the
// identity is suspicious again on every surface.
func TestIdenticalTarget_ApprovalDoesNotSurviveAnEdit(t *testing.T) {
	root := identicalProject(t, false)
	approveIdentical(t, root, "brand")

	msgs, _ := gateFindings(t, root)
	assert.NotContains(t, msgs, "Target is identical to source")
	assert.Equal(t, 1, excludedUnits(t, root))

	// A person rewrites the approved translation to something else identical to
	// the source — same shape, a pairing nobody read.
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "en", "app.json"),
		[]byte(`{"brand":"Compass Pro","greet":"Hello","code":"Hi {name}"}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "nb", "app.json"),
		[]byte(`{"brand":"Compass Pro","greet":"Hei","code":"Hei"}`), 0o644))

	msgs, _ = gateFindings(t, root)
	assert.Contains(t, msgs, "Target is identical to source",
		"the decision judged another pairing; it settles nothing about this one")
	assert.Equal(t, []string{"Target is identical to source"}, reviewFindings(t, root, "brand"))
	assert.Equal(t, 2, excludedUnits(t, root))
}

// A variety of the source language keeps most of its texts, so the original
// text counts as its translation. Two languages with one script do not.
func TestSameBaseLanguage(t *testing.T) {
	for _, tc := range []struct {
		a, b model.LocaleID
		want bool
	}{
		{"en", "en-GB", true},
		{"en-US", "en", true},
		{"en", "fr", false},
		{"nb", "nn", false},
		{"en", "qps", false},
		{"", "en", false},
	} {
		assert.Equal(t, tc.want, sameBaseLanguage(tc.a, tc.b), "%s and %s", tc.a, tc.b)
	}
}
