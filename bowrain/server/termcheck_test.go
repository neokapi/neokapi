package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mkFrBlock builds a translatable block with an en source and an fr target.
func mkFrBlock(source, frTarget string) *model.Block {
	b := &model.Block{Translatable: true}
	b.SetSourceText(source)
	if frTarget != "" {
		b.SetTargetText("fr", frTarget)
	}
	return b
}

// TestBlockTermCompliance_Directions unit-tests the shared predicate directly:
// both violation directions (forbidden/competitor PRESENCE from the terms store and
// from the brand vocabulary; mandated-rendering ABSENCE), the compliant case, a
// governed target with no text, which is unchecked, and the two ways terminology
// governs nothing: no terms and no profile, and a profile with no block rule.
func TestBlockTermCompliance_Directions(t *testing.T) {
	ctx := context.Background()
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID:     "c-use",
		Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "utiliser", Locale: "fr", Status: model.TermForbidden},
			{Text: "employer", Locale: "fr", Status: model.TermPreferred},
		},
	}))
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID:     "c-app",
		Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "app", Locale: "en", Status: model.TermApproved},
			{Text: "application", Locale: "fr", Status: model.TermPreferred},
		},
	}))

	violation := platstore.TermComplianceViolation
	compliant := platstore.TermComplianceCompliant
	unchecked := platstore.TermComplianceUnchecked
	notGoverned := platstore.TermComplianceNotGoverned

	// PRESENCE (terms): the target uses the forbidden "utiliser".
	assert.Equal(t, violation, blockTermCompliance(ctx, mkFrBlock("Use it", "Il faut utiliser ceci"), "en", "fr", tb, nil),
		"a forbidden terms term in the target is a violation")
	// ABSENCE (terms): the source uses "app" but the target omits "application".
	assert.Equal(t, violation, blockTermCompliance(ctx, mkFrBlock("Open the app", "Ouvrir le truc"), "en", "fr", tb, nil),
		"a missing mandated rendering is a violation")
	// Compliant: uses the mandated rendering, no forbidden term.
	assert.Equal(t, compliant, blockTermCompliance(ctx, mkFrBlock("Close the app", "Fermer l'application"), "en", "fr", tb, nil),
		"a target that uses the mandated rendering and no forbidden term is compliant")
	// An untranslated target holds nothing to check.
	assert.Equal(t, unchecked, blockTermCompliance(ctx, mkFrBlock("Open the app", ""), "en", "fr", tb, nil),
		"an empty target is not checked, so it is not compliant either")
	// No terms and no profile: terminology does not govern the locale, even over
	// a would-be violation.
	assert.Equal(t, notGoverned, blockTermCompliance(ctx, mkFrBlock("Use it", "Il faut utiliser ceci"), "en", "fr", nil, nil),
		"with no terms and no profile the locale is not governed")
	// A profile holding only a document-scope rule has nothing to hold a block to.
	docOnly := &coreprofile.VoiceProfile{ID: "d", Style: coreprofile.StyleRules{
		RequiredPatterns: []coreprofile.Pattern{{Regex: `©`}},
	}}
	assert.Equal(t, notGoverned, blockTermCompliance(ctx, mkFrBlock("Affordable", "cheap stuff"), "en", "fr", nil, docOnly),
		"a profile with no block rule governs nothing")

	// PRESENCE (brand vocabulary): a forbidden brand rule matched in the target.
	profile := (&coreprofile.VoiceProfile{ID: "p"}).Carry("voice file", []coreprofile.TermRule{{Term: "cheap"}})
	assert.Equal(t, violation, blockTermCompliance(ctx, mkFrBlock("Affordable", "cheap stuff"), "en", "fr", nil, profile),
		"a forbidden brand-vocabulary term in the target is a violation")
	assert.Equal(t, compliant, blockTermCompliance(ctx, mkFrBlock("Affordable", "budget-friendly"), "en", "fr", nil, profile),
		"a target checked against the profile with no forbidden brand term is compliant")
}

// seedTermUnificationConcepts adds the two concepts the unification tests share:
// c-use marks fr "utiliser" forbidden (PRESENCE) and c-app mandates fr
// "application" for source "app" (ABSENCE).
func seedTermUnificationConcepts(t *testing.T, tb terms.Store) (useID, appID string) {
	t.Helper()
	ctx := context.Background()
	useID, appID = id.New(), id.New()
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID:     useID,
		Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "utiliser", Locale: "fr", Status: model.TermForbidden},
			{Text: "employer", Locale: "fr", Status: model.TermPreferred},
		},
	}))
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID:     appID,
		Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "app", Locale: "en", Status: model.TermApproved},
			{Text: "application", Locale: "fr", Status: model.TermPreferred},
		},
	}))
	return useID, appID
}

// TestTermAwareShipPredicateUnification is the unification-agreement proof: over
// ONE set of governed (reviewed) fr targets — one using a forbidden term
// (PRESENCE), one missing a mandated rendering (ABSENCE), one clean — the shared
// term predicate, the dashboard ship-state pass, the compliant-rate derivation,
// the bulk approve-passing predicate, and the RV-E concept re-check oracle all
// AGREE on which blocks are non-compliant. They can no longer disagree because
// they all call blockTermCompliant.
func TestTermAwareShipPredicateUnification(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	ctx := context.Background()

	bBad := reviewedBlock("bad", "Use the app", "Il faut utiliser l'application") // forbidden "utiliser"
	bMiss := reviewedBlock("miss", "Open the app", "Ouvrir le truc")              // missing mandated "application"
	bOK := reviewedBlock("ok", "Close the app", "Fermer l'application")           // clean
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{bBad, bMiss, bOK})

	tb, err := s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, err)
	useID, appID := seedTermUnificationConcepts(t, tb)

	proj, err := s.ContentStore.GetProject(ctx, projID)
	require.NoError(t, err)
	gate := testGate(t, s, proj, wsID, "fr")
	require.NotNil(t, gate, "a workspace terms with concepts yields a live gate")

	badID, missID, okID := ids["Use the app"], ids["Open the app"], ids["Close the app"]
	badBlock := storedBlockByID(t, s, projID, badID)
	missBlock := storedBlockByID(t, s, projID, missID)
	okBlock := storedBlockByID(t, s, projID, okID)

	// (1) Shared predicate.
	assert.Equal(t, platstore.TermComplianceViolation, gate.compliance(ctx, badBlock, "", "fr"),
		"predicate: forbidden-term target is a violation")
	assert.Equal(t, platstore.TermComplianceViolation, gate.compliance(ctx, missBlock, "", "fr"),
		"predicate: missing-mandated-term target is a violation")
	assert.Equal(t, platstore.TermComplianceCompliant, gate.compliance(ctx, okBlock, "", "fr"),
		"predicate: clean target is compliant")

	// (2) Dashboard ship-state + compliant pass agrees: both violators fail the
	// ship gate (pending, not established/translated) and count against compliant.
	stats, err := editorGetDashboardStats(ctx, s.ContentStore, proj, "main")
	require.NoError(t, err)
	require.NoError(t, deriveShipStates(ctx, s.ContentStore, projID, "main", gate, stats))
	fr := localeByCode(t, stats.LocaleStats, "fr")
	assert.Equal(t, platstore.ShipStatePending, fr.ShipState, "ship: term violations block the ship gate")
	assert.Equal(t, 2, fr.FailingChecks, "ship: exactly the two term-violating blocks fail")
	assertCompliant(t, fr, 1, 0, 0, 1.0/3.0, platstore.ComplianceBasisChecksTerms)

	// (3) Bulk approve-passing predicate agrees.
	assert.NotEmpty(t, blockApproveBlocker(ctx, badBlock, "", "fr", gate), "bulk: forbidden-term block excluded")
	assert.NotEmpty(t, blockApproveBlocker(ctx, missBlock, "", "fr", gate), "bulk: missing-mandated block excluded")
	assert.Empty(t, blockApproveBlocker(ctx, okBlock, "", "fr", gate), "bulk: clean block kept")

	// (4) RV-E oracle agrees: the concept events demote exactly the same two
	// blocks (PRESENCE via c-use, ABSENCE via c-app) and leave the clean one.
	publishConcept := func(cid string) {
		s.EventBus.Publish(platev.Event{
			ID:          id.New(),
			Type:        knowledge.EventConceptTermStatusChanged,
			Source:      "knowledge",
			WorkspaceID: wsID,
			Data:        map[string]string{"concept_id": cid},
			Timestamp:   time.Now().UTC(),
		})
	}
	publishConcept(useID)
	require.Eventually(t, func() bool {
		return frStatus(t, s, projID, badID) == model.TargetStatusDraft
	}, 20*time.Second, 50*time.Millisecond, "RV-E demotes the forbidden-term target")
	publishConcept(appID)
	require.Eventually(t, func() bool {
		return frStatus(t, s, projID, missID) == model.TargetStatusDraft
	}, 20*time.Second, 50*time.Millisecond, "RV-E demotes the missing-mandated target")

	assert.Equal(t, model.TargetStatusEstablished, frStatus(t, s, projID, okID),
		"RV-E leaves the clean target alone — the same block ship/compliant/bulk kept")
}

// TestApprovePassingExcludesTermViolations drives the real bulk approve-passing
// endpoint: over three pending fr drafts — one forbidden-term, one
// missing-mandated, one clean — it approves ONLY the term-compliant draft and
// leaves both violators pending for a person.
func TestApprovePassingExcludesTermViolations(t *testing.T) {
	s, wsID, ownerID := newRecheckHarness(t)

	bBad := translatedFrBlock("bad", "Use the app", "Il faut utiliser l'application")
	bMiss := translatedFrBlock("miss", "Open the app", "Ouvrir le truc")
	bOK := translatedFrBlock("ok", "Close the app", "Fermer l'application")
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{bBad, bMiss, bOK})

	tb, err := s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, err)
	seedTermUnificationConcepts(t, tb)

	_, resp := callApprovePassing(t, s, wsID, projID, ownerID, `{"locales":["fr"]}`)
	assert.Equal(t, 1, resp.Approved, "only the term-compliant draft is auto-approved")
	assert.Equal(t, 2, resp.Skipped, "both term-violating drafts are excluded")
	assert.Equal(t, 2, resp.RemainingPending, "the two excluded drafts stay pending")

	assert.Equal(t, model.TargetStatusEstablished, frStatus(t, s, projID, ids["Close the app"]),
		"the clean draft is promoted to reviewed")
	assert.Less(t, frStatus(t, s, projID, ids["Use the app"]).Rank(), model.TargetStatusEstablished.Rank(),
		"the forbidden-term draft stays below reviewed")
	assert.Less(t, frStatus(t, s, projID, ids["Open the app"]).Rank(), model.TargetStatusEstablished.Rank(),
		"the missing-mandated draft stays below reviewed")
}

// TestResolveTermGateNoTerms_NotGoverned: a project with no terms concepts and
// no bound voice profile has nothing governing its language beyond the checks.
// Its gate reports every target not governed, the locale counts its clean block
// as not governed and derives no rate, and deriving with that gate matches
// deriving with a nil gate.
func TestResolveTermGateNoTerms_NotGoverned(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	ctx := context.Background()

	b := reviewedBlock("b", "Hello", "Bonjour")
	projID, _ := seedGovernedProject(t, s, wsID, []*model.Block{b})

	proj, err := s.ContentStore.GetProject(ctx, projID)
	require.NoError(t, err)

	// The gate resolves with no terms concepts and no bound profile, so nothing
	// governs a target beyond the checks.
	gate := testGate(t, s, proj, wsID, "fr")
	assert.Equal(t, platstore.TermComplianceNotGoverned, gate.compliance(ctx, b, "", "fr"),
		"no terms → not governed, never compliant")
	assert.False(t, gate.termsGoverned("", "fr"), "no terms → terminology is not in the basis")
	assert.False(t, gate.voiceGoverned("", "fr"), "no bound profile → voice is not in the basis")

	// Deriving with the gate matches deriving with a nil gate exactly.
	withGate, err := editorGetDashboardStats(ctx, s.ContentStore, proj, "main")
	require.NoError(t, err)
	require.NoError(t, deriveShipStates(ctx, s.ContentStore, projID, "main", gate, withGate))

	withoutGate, err := editorGetDashboardStats(ctx, s.ContentStore, proj, "main")
	require.NoError(t, err)
	require.NoError(t, deriveShipStates(ctx, s.ContentStore, projID, "main", nil, withoutGate))

	fr := localeByCode(t, withGate.LocaleStats, "fr")
	assert.Equal(t, platstore.ShipStateEstablished, fr.ShipState, "a clean approved locale nothing governs is approved, not governed")
	assert.Equal(t, 0, fr.FailingChecks)
	assertNotGoverned(t, fr, 1, platstore.ComplianceBasisChecks)
	assert.Equal(t, localeByCode(t, withoutGate.LocaleStats, "fr"), fr, "gate vs nil-gate derive identically")
}

// TestTermGate_GovernsPerLocale pins terminology governance to the locale. The terms
// of a workspace govern only the languages that a concept has a rule for: a term to
// use, or a word to avoid. A target in any other language is not governed, however
// many terms there are. A do-not-translate concept is a rule for every language.
func TestTermGate_GovernsPerLocale(t *testing.T) {
	ctx := context.Background()
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID:     "c-use",
		Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "use", Locale: "en", Status: model.TermApproved},
			{Text: "utiliser", Locale: "ja", Status: model.TermForbidden},
		},
	}))
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID:     "c-app",
		Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "app", Locale: "en", Status: model.TermApproved},
			{Text: "application", Locale: "fr", Status: model.TermPreferred},
		},
	}))
	gate := testTermGate(t, tb, "per-locale")

	assert.True(t, gate.termsGoverned("", "fr"), "a concept with a fr rendering governs fr")
	assert.True(t, gate.termsGoverned("", "ja"), "a word to avoid governs ja without a term to use")
	assert.False(t, gate.termsGoverned("", "de"), "no concept has a rule for de")
	assert.Equal(t, platstore.TermComplianceViolation,
		gate.compliance(ctx, mkFrBlock("Open the app", "Ouvrir le truc"), "", "fr"),
		"the fr target omits the mandated rendering")
	jaBlock := &model.Block{Translatable: true}
	jaBlock.SetSourceText("Use it")
	jaBlock.SetTargetText("ja", "utiliser")
	jaBlock.SetTargetText("de", "utiliser")
	assert.Equal(t, platstore.TermComplianceViolation, gate.compliance(ctx, jaBlock, "", "ja"),
		"the ja target has a word to avoid")
	assert.Equal(t, platstore.TermComplianceNotGoverned, gate.compliance(ctx, jaBlock, "", "de"),
		"the word is forbidden in ja only")

	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID:             "c-kapi",
		Source:         termtypes.TermSourceTerminology,
		DoNotTranslate: true,
		Terms:          []termtypes.Term{{Text: "kapi", Locale: "en", Status: model.TermPreferred}},
	}))
	gate = testTermGate(t, tb, "per-locale-dnt")
	assert.True(t, gate.termsGoverned("", "de"), "a do-not-translate concept governs every language")

	kept := &model.Block{Translatable: true}
	kept.SetSourceText("Open kapi")
	kept.SetTargetText("ja", "kapi を開く")
	assert.Equal(t, platstore.TermComplianceCompliant, gate.compliance(ctx, kept, "", "ja"),
		"a target that keeps the do-not-translate term verbatim is compliant")
	translated := &model.Block{Translatable: true}
	translated.SetSourceText("Open kapi")
	translated.SetTargetText("ja", "カピを開く")
	assert.Equal(t, platstore.TermComplianceViolation, gate.compliance(ctx, translated, "", "ja"),
		"a target that translated the do-not-translate term is a violation")
}

// storedBlockByID reads one stored block back from the content store.
func storedBlockByID(t *testing.T, s *Server, projID, blockID string) *model.Block {
	t.Helper()
	sb, err := s.ContentStore.GetBlock(context.Background(), projID, "main", blockID)
	require.NoError(t, err)
	return sb.Block
}

// translatedFrBlock builds a translatable block whose fr target is at translated
// status — a pending-review draft the bulk approve-passing pass considers. Each
// block carries a distinct id so the three fixtures do not collide on store.
func translatedFrBlock(id, source, frTarget string) *model.Block {
	b := &model.Block{ID: id, Translatable: true}
	b.SetSourceText(source)
	b.SetTargetText("fr", frTarget)
	b.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusTranslated))
	return b
}

// useInMemoryTerms gives a test server in-memory workspace terms stores, one per
// slug, for a harness with no database behind its workspace stores.
func useInMemoryTerms(s *Server) {
	s.wsStores.termsFactory = func() terms.Store {
		return &testTermStore{terms.NewInMemoryStore()}
	}
}

// governingConcept governs fr and de and no other language, with renderings no
// fixture's source uses, so a target it governs is checked and found compliant.
func governingConcept() termtypes.Concept {
	return termtypes.Concept{
		ID:     "c-synergy",
		Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "synergy", Locale: "en", Status: model.TermApproved},
			{Text: "synergie", Locale: "fr", Status: model.TermPreferred},
			{Text: "Synergie", Locale: "de", Status: model.TermPreferred},
		},
	}
}

// seedCheckedTerminology binds terms governing fr to a workspace, so every
// pending fr target's terminology is checked and found compliant. A test about
// another bar calls it, so that bar is the one its result turns on.
func seedCheckedTerminology(t *testing.T, s *Server, slug string) {
	t.Helper()
	tb, err := s.wsStores.getTerms(t.Context(), slug)
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(context.Background(), governingConcept()))
}

// checkedTermsGate is a term gate over a snapshot of governingConcept, so
// terminology governs fr and de and no target violates it, and of any more
// concepts. profile, when given, is the voice in force for the languages.
func checkedTermsGate(t *testing.T, profile *coreprofile.VoiceProfile, locales []model.LocaleID, more ...termtypes.Concept) *termGate {
	t.Helper()
	tb := terms.NewInMemoryStore()
	var ids []string
	for _, c := range append(more, governingConcept()) {
		require.NoError(t, tb.AddConcept(context.Background(), c))
		ids = append(ids, c.ID)
	}
	gate := testTermGate(t, tb, strings.Join(ids, " "))
	if profile != nil {
		gate = gate.withVoice(profile, locales...)
	}
	return gate
}

// TestResolveTermGate_RecipeTermRules: the term rules a push carried from the
// recipe govern the locales they answer for, beside the workspace terms. A
// target that misses a failing rule is a violation and holds the locale; one
// that misses only an advisory rule is compliant, as kapi's gate reports it
// without failing.
func TestResolveTermGate_RecipeTermRules(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	ctx := context.Background()

	missed := reviewedBlock("b", "Your billing period ends today.", "Votre période de paiement se termine aujourd'hui.")
	projID, _ := seedGovernedProject(t, s, wsID, []*model.Block{missed})
	proj, err := s.ContentStore.GetProject(ctx, projID)
	require.NoError(t, err)
	before := testGate(t, s, proj, wsID, "fr").fingerprint("", []string{"fr"})

	declared, err := coreprofile.RecipeTermRules{All: []coreprofile.TermRule{
		{Term: "billing period", Replacement: "période de facturation"},
		{Term: "reading", Replacement: "relevé", Advisory: true},
	}}.Encode()
	require.NoError(t, err)
	platstore.ApplyRecipeSettings(proj, venue.ProjectSettings{venue.SettingTermRules: declared})
	require.NoError(t, s.ContentStore.UpdateProject(ctx, proj))
	proj, err = s.ContentStore.GetProject(ctx, projID)
	require.NoError(t, err)

	gate := testGate(t, s, proj, wsID, "fr")
	require.NotNil(t, gate, "the recipe's rules alone make a gate")
	assert.True(t, gate.termsGoverned("", "fr"), "the recipe's rules govern fr")
	assert.NotEqual(t, before, gate.fingerprint("", []string{"fr"}), "the rules take part in the fingerprint")
	assert.Equal(t, platstore.TermComplianceViolation, gate.compliance(ctx, missed, "", "fr"))
	assert.Equal(t, platstore.TermComplianceCompliant,
		gate.compliance(ctx, mkFrBlock("Meter reading", "Lecture du compteur"), "", "fr"),
		"an advisory rule reports in kapi and never makes a violation")
	assert.Equal(t, platstore.TermComplianceCompliant,
		gate.compliance(ctx, mkFrBlock("Your billing period ends.", "Votre période de facturation se termine."), "", "fr"))

	stats, err := editorGetDashboardStats(ctx, s.ContentStore, proj, "main")
	require.NoError(t, err)
	require.NoError(t, deriveShipStates(ctx, s.ContentStore, projID, "main", gate, stats))
	fr := localeByCode(t, stats.LocaleStats, "fr")
	assert.Equal(t, platstore.ShipStatePending, fr.ShipState, "a missed failing rule holds the locale")
	assert.Equal(t, 1, fr.FailingChecks)
	assert.Zero(t, fr.NotGovernedBlocks)
}

// Terms govern a language in Bowrain exactly where they do in kapi: where a rule
// requires a term, or where a word to avoid is recorded in the language or in the one
// beneath it. `kapi check` and the ship state then agree on what was checked.
func TestConceptsGovern_AgreesWithKapi(t *testing.T) {
	term := func(text string, loc model.LocaleID, status model.TermStatus) termtypes.Term {
		return termtypes.Term{Text: text, Locale: loc, Status: status}
	}
	cart, panier := term("cart", "en", model.TermPreferred), term("panier", "fr", model.TermPreferred)
	for name, x := range map[string]struct {
		concept termtypes.Concept
		target  model.LocaleID
		governs bool
	}{
		"a term to use":                      {termtypes.Concept{Terms: []termtypes.Term{cart, panier}}, "fr", true},
		"a term to use, another language":    {termtypes.Concept{Terms: []termtypes.Term{cart, panier}}, "de", false},
		"a term to use, in a region":         {termtypes.Concept{Terms: []termtypes.Term{cart, panier}}, "fr-CA", false},
		"only a forbidden term":              {termtypes.Concept{Terms: []termtypes.Term{cart, term("chariot", "fr", model.TermForbidden)}}, "fr", true},
		"only a forbidden term, in a region": {termtypes.Concept{Terms: []termtypes.Term{cart, term("chariot", "fr", model.TermForbidden)}}, "fr-CA", true},
		"only a retired term":                {termtypes.Concept{Terms: []termtypes.Term{cart, term("chariot", "fr", model.TermDeprecated)}}, "fr", true},
		"only a competitor's name":           {termtypes.Concept{Terms: []termtypes.Term{cart, {Text: "Panio", Locale: "fr", Status: model.TermApproved, CompetitorTerm: true}}}, "fr", true},
		"a forbidden term, no original":      {termtypes.Concept{Terms: []termtypes.Term{term("chariot", "fr", model.TermForbidden)}}, "fr", true},
		"a word to avoid in the original":    {termtypes.Concept{Terms: []termtypes.Term{term("basket", "en", model.TermForbidden)}}, "fr", false},
		"a term nobody confirmed":            {termtypes.Concept{Terms: []termtypes.Term{cart, term("panier", "fr", model.TermProposed)}}, "fr", false},
	} {
		t.Run(name, func(t *testing.T) {
			x.concept.ID, x.concept.Source = "cart", termtypes.TermSourceTerminology
			concepts := []termtypes.Concept{x.concept}
			tb := terms.NewInMemoryStore()
			require.NoError(t, tb.AddConcept(t.Context(), x.concept))
			words, err := coretools.NewAvoidedWords(t.Context(), tb, "en", x.target)
			require.NoError(t, err)
			kapi := len(terms.RulesFromConcepts(concepts, "en", x.target)) > 0 || words != nil

			assert.Equal(t, x.governs, kapi, "kapi")
			assert.Equal(t, x.governs, conceptsGovern(concepts, "en", x.target), "Bowrain")
		})
	}
}

// A word to avoid in a language governs the regions of that language, so one in fr
// applies to a translation into fr-CA.
func TestTermGate_GovernsTheRegionsOfALanguage(t *testing.T) {
	ctx := t.Context()
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID: "cart", Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "cart", Locale: "en", Status: model.TermPreferred},
			{Text: "panier", Locale: "fr", Status: model.TermPreferred},
			{Text: "panier d'achat", Locale: "fr", Status: model.TermForbidden},
		},
	}))
	gate := testTermGate(t, tb, "regions")
	for loc, governed := range map[model.LocaleID]bool{"fr": true, "fr-CA": true, "de": false} {
		assert.Equal(t, governed, gate.termsGoverned("", loc), loc)
	}

	for target, want := range map[string]platstore.TermCompliance{
		"Votre panier d'achat est vide": platstore.TermComplianceViolation,
		"Votre panier est vide":         platstore.TermComplianceCompliant,
	} {
		b := &model.Block{Translatable: true}
		b.SetSourceText("Your cart is empty")
		b.SetTargetText("fr-CA", target)
		assert.Equal(t, want, gate.compliance(ctx, b, "", "fr-CA"), target)
	}
}

// A rendering inside a word to avoid is no use of the rendering, so a page marks
// the term as missing there.
func TestTermGate_OverlaysInsideAWordToAvoid(t *testing.T) {
	tb := terms.NewInMemoryStore()
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
		ID: "cart", Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "cart", Locale: "en", Status: model.TermPreferred},
			{Text: "panier", Locale: "fr", Status: model.TermPreferred},
			{Text: "panier d'achat", Locale: "fr", Status: model.TermForbidden},
		},
	}))
	gate := testTermGate(t, tb, "overlays")
	source := []model.Run{model.TextR("Your cart is empty")}
	for target, used := range map[string]string{
		"Votre panier d'achat est vide":          "false",
		"Votre panier est vide":                  "true",
		"Votre panier (panier d'achat) est vide": "true",
	} {
		overlays, err := gate.termOverlays(t.Context(), source, []model.Run{model.TextR(target)}, "fr")
		require.NoError(t, err)
		require.NotEmpty(t, overlays, target)
		assert.Equal(t, used, overlays[0].Spans[0].Props["satisfied"], target)
		if used == "false" {
			assert.Len(t, overlays, 1, "no span over the translation: %s", target)
		}
	}
	overlays, err := gate.termOverlays(t.Context(), source, source, "de")
	require.NoError(t, err)
	assert.Nil(t, overlays, "no rule requires a term in de")
}
