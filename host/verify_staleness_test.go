package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
)

// stalenessVoiceYAML is the governing profile the fixture's content is produced
// under. Editing it is what moves the context out from under a target.
const stalenessVoiceYAML = `name: Staleness Voice
version: 1
tone:
  formality: neutral
vocabulary:
  forbidden_terms:
    - term: utilize
      replacement: use
      advisory: true
`

// writeStalenessProject builds a project that binds a voice profile over one
// source file with one target locale, and returns the project root.
func writeStalenessProject(t *testing.T) string {
	t.Helper()
	return writeStalenessProjectWith(t, stalenessVoiceYAML)
}

// writeStalenessProjectWith is writeStalenessProject with the voice profile
// given. An empty voice writes none, and the fixture binds no terms, so nothing
// governs the project's content.
func writeStalenessProjectWith(t *testing.T, voice string) string {
	t.Helper()
	devenvtest.DataRoot(t)
	t.Setenv("KAPI_NO_PROJECT", "")
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "locales", "en"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "locales", "fr"), 0o755))

	recipe := `version: v1
name: staleness
defaults:
  source_language: en
  target_languages: [fr]
collections:
  - path: "locales/en/*.json"
    target: "locales/{lang}/*.json"
`
	require.NoError(t, os.WriteFile(filepath.Join(root, "kapi.yaml"), []byte(recipe), 0o644))
	if voice != "" {
		require.NoError(t, os.WriteFile(layoutVoicePath(t, root), []byte(voice), 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "en", "app.json"),
		[]byte("{\n  \"greeting\": \"Hello there\"\n}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "locales", "fr", "app.json"),
		[]byte("{\n  \"greeting\": \"Bonjour\"\n}\n"), 0o644))
	readProjectContext(t, root)
	return root
}

// stalenessFixture is one prepared project: the verify units, the fingerprint a
// producer running now would stamp, and a writer for the unit states.
type stalenessFixture struct {
	app  *App
	cmd  Command
	proj *project.KapiProject
	root string
	// units are the project's (source, target, locale) units, and governing is
	// the context a producer running over them now would stamp — taken from the
	// gate's own resolver, so the fixture records what a producer records
	// rather than a guess at it.
	units     []VerifyUnit
	governing governingContext
	unitKeys  []string
}

func newStalenessFixture(t *testing.T) *stalenessFixture {
	t.Helper()
	return newStalenessFixtureWith(t, stalenessVoiceYAML)
}

// newStalenessFixtureWith is newStalenessFixture with the voice profile given.
func newStalenessFixtureWith(t *testing.T, voice string) *stalenessFixture {
	t.Helper()
	devenvtest.DataRoot(t)
	root := writeStalenessProjectWith(t, voice)
	t.Chdir(root)

	a := &App{SourceLang: "en"}
	a.InitRegistries()
	cmd := NewEnvCommand(context.Background(), "staleness")
	AddProjectFlag(cmd)
	AddVerifyFlags(cmd)

	proj, err := project.LoadWithOptions(filepath.Join(root, "kapi.yaml"),
		project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)

	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	require.NotEmpty(t, units, "the fixture must resolve at least one unit")

	fps, err := newContextFingerprints(a, cmd, proj, root)
	require.NoError(t, err)
	governing, err := fps.at(t.Context(), a.unitGovernancePoint(root, units[0]), units[0].Locale)
	require.NoError(t, err)
	require.NotEmpty(t, governing.ContextFP, "a governed project must stamp a fingerprint")

	blocks, err := a.readBlocks(context.Background(), units[0].SourcePath, "en")
	require.NoError(t, err)
	var keys []string
	for _, b := range blocks {
		if b.Translatable {
			keys = append(keys, blockKey(b))
		}
	}
	require.NotEmpty(t, keys)

	require.Equal(t, "1", governing.ProfileVersion, "the fixture's profile declares revision 1")

	return &stalenessFixture{
		app: a, cmd: cmd, proj: proj, root: root, units: units,
		governing: governing, unitKeys: keys,
	}
}

// record records a flow's write of every translated unit, stamped exactly as a
// producer running under the context in force would stamp it, except for the
// fingerprint the caller names. The block history keeps the stamp, as a pass
// leaves it.
func (f *stalenessFixture) record(t *testing.T, fingerprint string) {
	t.Helper()
	f.recordFor(t, fingerprint, "")
}

// recordFor is record for a producer that resolved the voice for a language.
func (f *stalenessFixture) recordFor(t *testing.T, fingerprint string, voice model.LocaleID) {
	t.Helper()
	doc, err := filepath.Rel(f.root, f.units[0].SourcePath)
	require.NoError(t, err)
	recordFlowWrite(t, f.app, filepath.Join(f.root, project.RecipeFileName), filepath.ToSlash(doc),
		model.LocaleID(f.units[0].Locale), model.Origin{
			Kind:               model.OriginAI,
			Profile:            f.governing.ProfileID,
			ProfileVersion:     f.governing.ProfileVersion,
			ContextFingerprint: fingerprint,
			VoiceLocale:        voice,
		})
}

func (f *stalenessFixture) run(t *testing.T) (verifyGateResult, bool) {
	t.Helper()
	gate, judged, err := f.app.verifyStaleness(f.cmd, f.proj, f.root, f.units, nil)
	require.NoError(t, err)
	return gate, judged
}

// TestStalenessGate_ThreeOutcomes holds the gate to what a stamp can support:
// a matching stamp passes, a superseded one fails, and a missing one informs
// and never fails — content that predates the stamp is not content produced
// under the wrong context.
func TestStalenessGate_ThreeOutcomes(t *testing.T) {
	t.Run("a target stamped with the context in force passes", func(t *testing.T) {
		f := newStalenessFixture(t)
		f.record(t, f.governing.ContextFP)

		gate, judged := f.run(t)
		require.True(t, judged, "a project with produced targets is judged")
		assert.True(t, gate.Pass)
		assert.Empty(t, gate.Findings)
	})

	t.Run("a target stamped under a superseded context fails", func(t *testing.T) {
		f := newStalenessFixture(t)
		f.record(t, "a-context-that-no-longer-governs")

		gate, judged := f.run(t)
		require.True(t, judged)
		assert.False(t, gate.Pass)
		require.NotEmpty(t, gate.Findings)
		assert.True(t, gate.Findings[0].Fails)
		assert.Contains(t, gate.Findings[0].Message, "superseded context")
		assert.Contains(t, gate.Findings[0].Suggestion, "kapi up")
	})

	t.Run("an unstamped target informs and never fails", func(t *testing.T) {
		f := newStalenessFixture(t)
		f.record(t, "")

		gate, judged := f.run(t)
		require.True(t, judged)
		assert.True(t, gate.Pass, "content that predates the stamp must not fail the gate")
		require.Len(t, gate.Findings, 1)
		assert.False(t, gate.Findings[0].Fails)
		assert.Contains(t, gate.Findings[0].Message, "no governing-context stamp")
	})

	t.Run("a target written by hand without a stamp is still reported", func(t *testing.T) {
		f := newStalenessFixture(t)
		ctx := context.Background()
		st, err := f.app.OpenProjectState(ctx, f.root)
		require.NoError(t, err)
		require.NoError(t, st.Put(ctx, state.UnitState{
			Unit: f.unitKeys[0], Variant: model.Variant(model.LocaleID(f.units[0].Locale)),
			Scope:  f.app.DocumentScope(ctx, f.root, f.units[0].SourcePath),
			Status: model.TargetStatusEstablished, TargetHash: "h-by-hand",
			Decision: state.Decision{ReviewState: "approved"},
			Origin:   model.Origin{Kind: model.OriginHuman},
		}))

		gate, judged := f.run(t)
		require.True(t, judged)
		assert.True(t, gate.Pass)
		require.Len(t, gate.Findings, 1)
		assert.False(t, gate.Findings[0].Fails)
		assert.Contains(t, gate.Findings[0].Message, "1 targets have no governing-context stamp")
	})

	t.Run("a project with nothing produced is not judged at all", func(t *testing.T) {
		f := newStalenessFixture(t)

		gate, judged := f.run(t)
		assert.False(t, judged, "no produced target means no provenance to report")
		assert.Empty(t, gate.Findings)
	})

	t.Run("a recorded decision that matches no unit still makes a gate row", func(t *testing.T) {
		f := newStalenessFixture(t)
		ctx := context.Background()
		st, err := f.app.OpenProjectState(ctx, f.root)
		require.NoError(t, err)
		require.NoError(t, st.Put(ctx, state.UnitState{
			Unit: "a-unit-the-source-no-longer-has", Variant: model.Variant(model.LocaleID(f.units[0].Locale)),
			Scope:  f.app.DocumentScope(ctx, f.root, f.units[0].SourcePath),
			Status: model.TargetStatusEstablished, TargetHash: "h-gone",
			Decision: state.Decision{ReviewState: "approved"},
			Origin:   model.Origin{Kind: model.OriginAI, ContextFingerprint: f.governing.ContextFP},
		}))

		gate, judged := f.run(t)
		assert.True(t, judged, "the store records produced targets, so the gate ran and reports")
		assert.True(t, gate.Pass)
	})
}

// What a voice sets for a language is part of the context of its translations. A
// target that was made before a version of kapi applied it stays current, and one
// made since is not once the part changes.
func TestStalenessGate_VoicePartOfTheLanguage(t *testing.T) {
	without := ""
	t.Run("a voice without the part", func(t *testing.T) { without = newStalenessFixture(t).governing.ContextFP })
	voice := stalenessVoiceYAML + "locales:\n  fr:\n    formality: casual\n"
	for _, tt := range []struct {
		name, fingerprint string // empty is the context in force
		voice             model.LocaleID
		current           bool
	}{
		{"made without the part, by an earlier version", without, "", true},
		{"made with the part", "", "fr", true},
		{"made before the voice had the part", without, "fr", false},
		{"made under another context, by an earlier version", "another-context", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newStalenessFixtureWith(t, voice)
			require.NotEqual(t, without, f.governing.ContextFP)
			require.Equal(t, model.LocaleID("fr"), f.governing.VoiceLocale)
			fp := tt.fingerprint
			if fp == "" {
				fp = f.governing.ContextFP
			}
			f.recordFor(t, fp, tt.voice)
			gate, judged := f.run(t)
			require.True(t, judged)
			assert.Equal(t, tt.current, gate.Pass, "%+v", gate.Findings)
		})
	}
}

// TestStalenessGate_UngovernedProducerStampMatches: with no voice profile and
// no terms in force, every producer stamps an empty fingerprint
// (coreprofile.GovernanceContext), and the gate reads that stamp as matching
// the ungoverned context. A pass that fills every target from content memory
// leaves the gate with nothing to report.
func TestStalenessGate_UngovernedProducerStampMatches(t *testing.T) {
	t.Setenv("KAPI_NO_PROJECT", "")
	root := writeStalenessProjectWith(t, "")
	t.Chdir(root)

	a := &App{SourceLang: "en"}
	a.InitRegistries()
	cmd := NewEnvCommand(context.Background(), "staleness")
	AddProjectFlag(cmd)
	AddVerifyFlags(cmd)

	proj, err := project.LoadWithOptions(filepath.Join(root, "kapi.yaml"),
		project.LoadOptions{SkipRequiresCheck: true})
	require.NoError(t, err)
	units, err := a.UnitsFromProject(proj, root, "")
	require.NoError(t, err)
	require.NotEmpty(t, units)

	fps, err := newContextFingerprints(a, cmd, proj, root)
	require.NoError(t, err)
	governing, err := fps.at(t.Context(), a.unitGovernancePoint(root, units[0]), units[0].Locale)
	fps.close()
	require.NoError(t, err)
	require.Empty(t, governing.ContextFP, "nothing governs the fixture")

	doc, err := filepath.Rel(root, units[0].SourcePath)
	require.NoError(t, err)
	recordFlowWrite(t, a, filepath.Join(root, project.RecipeFileName), filepath.ToSlash(doc),
		model.LocaleID(units[0].Locale), model.Origin{Kind: model.OriginMemory, Tool: "recycle"})

	gate, judged, err := a.verifyStaleness(cmd, proj, root, units, nil)
	require.NoError(t, err)
	assert.True(t, judged, "the flow's write is a produced target")
	assert.True(t, gate.Pass)
	assert.Empty(t, gate.Findings, "an empty stamp under an ungoverned context matches it")
}

// TestStalenessGate_MovingTheVoiceMovesTheContext is the whole-verb case:
// content produced under one context, the voice profile edited, and the gate
// failing while naming the component that moved.
func TestStalenessGate_MovingTheVoiceMovesTheContext(t *testing.T) {
	f := newStalenessFixture(t)
	f.record(t, f.governing.ContextFP)

	gate, _ := f.run(t)
	require.True(t, gate.Pass, "the fixture starts current")

	// The voice profile gains a rule and a revision, so the governing context
	// has moved, and every target written under the old one is now behind it.
	moved := `name: Staleness Voice
version: 2
tone:
  formality: neutral
style:
  prohibited_patterns:
    - regex: '(?i)\bGlobex\b'
      description: Name no other platform
`
	require.NoError(t, os.WriteFile(layoutVoicePath(t, f.root), []byte(moved), 0o644))
	readProjectContext(t, f.root)

	// A fresh App: the fingerprints are resolved once per run, which is what
	// makes a long convergence self-consistent, and what makes a re-check a
	// new run.
	f.app = &App{SourceLang: "en"}
	f.app.InitRegistries()

	gate, judged := f.run(t)
	require.True(t, judged)
	assert.False(t, gate.Pass, "targets produced under the old voice must fail the gate")
	require.NotEmpty(t, gate.Findings)
	assert.Contains(t, gate.Findings[0].Message, "context moved")
	assert.Contains(t, gate.Findings[0].Message, "revision 2")
	assert.Equal(t, "fr", gate.Findings[0].Locale)
}

// TestStalenessGate_JoinsTheShipGateSet: `kapi check --ship` must carry the
// gate, so superseded governance blocks ship state rather than being reported
// only where someone thought to look.
func TestStalenessGate_JoinsTheShipGateSet(t *testing.T) {
	f := newStalenessFixture(t)
	f.record(t, "a-context-that-no-longer-governs")

	a := &App{}
	cmd := NewEnvCommand(context.Background(), "check")
	AddProjectFlag(cmd)
	AddVerifyFlags(cmd)
	require.NoError(t, cmd.Flags().Set("ship", "true"))

	out, err := a.computeVerify(cmd, nil)
	require.NoError(t, err)

	gate, ok := gateByName(out, gateStaleness)
	require.True(t, ok, "the ship gate set must include the staleness gate")
	assert.False(t, gate.Pass)
	assert.False(t, out.Pass, "a superseded stamp blocks ship state")
}

// TestProducedTargets_KeepsOnlyWhatCarriesProvenance: the gate asks what
// governed a target when it was written, so it reads records that answer that —
// a producer's stamp, or a person's decision. A record carrying only the basis
// the loop wrote for a translation says which source that translation renders,
// which is a different question; reading it here would report the whole project
// as produced under no context at all.
func TestProducedTargets_KeepsOnlyWhatCarriesProvenance(t *testing.T) {
	recorded := []state.UnitState{
		{Scope: "docs/index.md", Unit: "a", Variant: model.Variant("fr")},
		{Scope: "docs/index.md", Unit: "b", Variant: model.Variant("fr"), TargetHash: "h"},
		{Scope: "docs/index.md", Unit: "c", Variant: model.Variant("fr"), Origin: model.Origin{Kind: model.OriginHuman}},
		{Scope: "docs/index.md", Unit: "d", Variant: model.Variant("fr"), TargetHash: "h",
			Decision: state.Decision{ReviewState: "approved"}},
	}
	produced := producedTargets(recorded)

	assert.Len(t, produced, 2)
	assert.NotContains(t, produced, reviewUnitKey("docs/index.md", "a", "fr"),
		"a unit the project has not translated has no provenance to be stale")
	assert.NotContains(t, produced, reviewUnitKey("docs/index.md", "b", "fr"),
		"a basis the loop recorded is not a governance stamp")
	assert.Contains(t, produced, reviewUnitKey("docs/index.md", "c", "fr"))
	assert.Contains(t, produced, reviewUnitKey("docs/index.md", "d", "fr"))
}

// TestMovedComponent_AttributesTheDivergence: the fingerprint folds voice and
// terminology into one hash on purpose, so what separates them is the profile
// stamp beside it.
func TestMovedComponent_AttributesTheDivergence(t *testing.T) {
	tests := []struct {
		name    string
		stamped model.Origin
		want    governingContext
		moved   string
		detail  string
	}{
		{
			name:    "a different profile is the context component",
			stamped: model.Origin{Profile: "old", ProfileVersion: "1"},
			want:    governingContext{coreprofile.Stamp{ProfileID: "new", ProfileVersion: "1"}},
			moved:   "context",
			detail:  "the governing voice profile is now new, was old",
		},
		{
			name:    "a new revision of one profile is the context component",
			stamped: model.Origin{Profile: "brand", ProfileVersion: "1"},
			want:    governingContext{coreprofile.Stamp{ProfileID: "brand", ProfileVersion: "4"}},
			moved:   "context",
			detail:  "voice profile brand is now revision 4, was 1",
		},
		{
			name:    "an unchanged profile stamp leaves terminology as what moved",
			stamped: model.Origin{Profile: "brand", ProfileVersion: "2"},
			want:    governingContext{coreprofile.Stamp{ProfileID: "brand", ProfileVersion: "2"}},
			moved:   "terms",
			detail:  "the terminology in force has changed since they were written",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			moved, detail := movedComponent(tt.stamped, tt.want)
			assert.Equal(t, tt.moved, string(moved))
			assert.Equal(t, tt.detail, detail)
		})
	}
}
