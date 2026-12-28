package server

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	coretools "github.com/neokapi/neokapi/core/tools"
	"golang.org/x/sync/errgroup"
)

// applyShipStates enriches dashboard stats in place with failing-check counts,
// stale/basis-unknown decision counts, the derived per-locale ship state
// (store.DeriveShipState), and the compliance rate, on both the project-wide
// locale stats and each collection rollup. It is the ONE place the server
// determines what a locale can ship as: the dashboard, the public ship manifest
// and the workspace loop rollup all read the ShipState it stamps.
//
// The per-block judgement is stored, not repeated (deriveShipGate): a load over
// an unchanged project reads no blocks at all, and a load after an edit reads
// what was edited. FailingChecks is attributed only to locales at full coverage
// in at least one scope (checks cannot promote an under-covered locale). The
// compliance rate, by contrast, is meaningful below full coverage — it rates the
// blocks that ARE translated — so it is derived for every locale with translated
// blocks.
//
// On-brand definition: a translated block is compliant when it holds a passing
// result for every dimension governing its place. The rule-based checks always
// govern and must report no error-severity finding. Terminology governs where
// terms or voice profile rules apply (termGate.termsGoverned),
// and the target must be term-compliant: it uses no forbidden/competitor term
// and omits no mandated preferred/approved rendering (see blockTermCompliance).
// The voice bar governs where a voice is bound, a collection's own voice before
// the stream's, and the present translation's score must meet that voice's bar
// (VoiceProfile.ComplianceBar).
// A term-non-compliant block is treated exactly like a failing check: it counts
// against the compliance rate AND, at full coverage, against FailingChecks, so
// it can never be established or translated. A block below its voice bar
// counts against the rate only.
// A block with no terminology result in a locale terms govern withholds the
// scope's ship state as a failing check does (store.DeriveShipState).
// A block no bar fails that lacks a result for a governing dimension is counted
// in NotCheckedBlocks, and one at a place neither terms nor a voice
// govern in NotGovernedBlocks. Both are left out of the rate.
// ComplianceBasis names the dimensions governing each locale so consumers can
// present the number honestly. The gate is resolved once by the caller for the
// locales the stats hold; a nil gate governs nothing.
//
// It judges at most budget pairs, and none when more than that wait. The pairs
// left are counted in CheckPendingBlocks: a scope that holds one is pending,
// never shippable, until a pass has judged them (shipJudge). It returns how many
// it judged and how many it left.
//
// Staleness is graded by the ledger, not by this pass: TallyDecisionBasis joins
// each decision's recorded basis to the revision of the block's current source.
// It runs unbounded by the coverage gate because a stale unit withholds a scope
// at any coverage, and it is one grouped query rather than a per-block read.
func applyShipStates(ctx context.Context, cs store.ContentStore, projectID, stream string, gate *termGate, stats *store.TranslationDashboardStats, budget int) (pass shipPass, err error) {
	fullyCovered := func(ls store.LocaleTranslationStats) bool {
		return ls.TotalBlocks > 0 && ls.TranslatedBlocks >= ls.TotalBlocks
	}
	// shipCandidates: locales whose FailingChecks/ShipState need the check pass
	// (full coverage in some scope). ratedLocales: locales with anything
	// translated anywhere — the compliant denominator. Ship candidates are a
	// subset of the rated ones (full coverage implies translated blocks).
	shipCandidates := map[string]bool{}
	noteLocale := func(ls store.LocaleTranslationStats) {
		if fullyCovered(ls) {
			shipCandidates[ls.Locale] = true
		}
	}
	for _, ls := range stats.LocaleStats {
		noteLocale(ls)
	}
	for _, coll := range stats.CollectionStats {
		for _, ls := range coll.Locales {
			noteLocale(ls)
		}
	}

	// The item → collection map both passes attribute through. Built from the
	// full item list (the dashboard pages its response only after this pass).
	collByItem := make(map[string]string, len(stats.ItemStats))
	for _, it := range stats.ItemStats {
		collByItem[it.ItemName] = it.CollectionID
	}

	// The decision ledger's grading and the ship-gate tallies read different
	// tables and share nothing but collByItem, which neither writes, so they
	// run side by side: a dashboard load waits for the slower of the two.
	var basis basisRollup
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		ctx, span := shipSpan(gctx, "grade decisions")
		var err error
		basis, err = tallyDecisionBasis(ctx, cs, projectID, stream, collByItem)
		span.End(err)
		return err
	})

	// The per-(collection, locale) tallies, counted by the store where it holds
	// verdicts and folded in here for the pairs it could not.
	var rollup store.ShipGateRollup
	if locales := ratedLocales(stats); len(locales) > 0 {
		g.Go(func() error {
			var err error
			rollup, pass.judged, err = deriveShipGate(gctx, cs, projectID, stream, gate, locales, collByItem, budget)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return shipPass{}, err
	}
	pass.waiting = rollup.Pending()

	// Each collection's tallies are read against the governance of that
	// collection, and the project's are their sum: every block belongs to
	// exactly one of them. A failing count is reported only for a locale some
	// scope covers fully.
	project := map[string]shipTally{}
	collections := map[string]map[string]shipTally{}
	for cid, byLocale := range rollup.Scopes {
		collections[cid] = make(map[string]shipTally, len(byLocale))
		for loc, c := range byLocale {
			t := shipTallyOf(c, gate, cid, model.LocaleID(loc))
			collections[cid][loc] = t
			p := project[loc]
			p.add(t)
			project[loc] = p
		}
	}

	stamp := func(ls *store.LocaleTranslationStats, t shipTally, b basisCounts) {
		notJudged := 0
		if shipCandidates[ls.Locale] {
			ls.FailingChecks = t.failing
			ls.SameTextBlocks = t.sameText
			ls.FoundByNewChecks = t.byNewChecks
			ls.TermsNotCheckedBlocks = t.termsNotChecked
			notJudged = t.notJudged
		}
		ls.StaleBlocks = b.Stale
		ls.StaleAwaitingDraftBlocks = b.Owed
		ls.StaleAwaitingReviewBlocks = b.Stale - b.Owed
		ls.RejectedAwaitingDraftBlocks = b.RejectedOwed
		ls.RejectedAwaitingPersonBlocks = b.RejectedForPerson
		ls.BasisUnknownBlocks = b.BasisUnknown
		ls.ShipState, ls.ShipGates = store.EvaluateShipState(store.ShipStateInputs{
			TranslatedBlocks:      ls.TranslatedBlocks,
			TotalBlocks:           ls.TotalBlocks,
			ApprovedBlocks:        ls.ApprovedBlocks,
			FailingChecks:         ls.FailingChecks,
			StaleBlocks:           ls.StaleBlocks,
			RejectedBlocks:        b.Rejected,
			TermsNotCheckedBlocks: ls.TermsNotCheckedBlocks,
			NotJudgedBlocks:       notJudged,
			TermsGoverned:         t.terms,
		})
		applyCompliance(ls, t)
	}

	for i := range stats.LocaleStats {
		ls := &stats.LocaleStats[i]
		stamp(ls, project[ls.Locale], basis.forLocale(ls.Locale))
	}
	for i := range stats.CollectionStats {
		coll := &stats.CollectionStats[i]
		for j := range coll.Locales {
			ls := &coll.Locales[j]
			stamp(ls, collections[coll.CollectionID][ls.Locale], basis.forCollection(coll.CollectionID, ls.Locale))
		}
	}
	return pass, nil
}

// shipTally is one scope's ship-gate counts read against the governance in
// force there.
type shipTally struct {
	failing, termsNotChecked, notJudged int
	// sameText counts the failing translations whose only failure is that they
	// are their source's text, and byNewChecks the ones that fail because the
	// checks changed (store.ShipGateCounts.FoundByNewChecks).
	sameText, byNewChecks int
	// compliant passes every dimension that governs it, notGoverned the checks
	// where nothing else governs, and notChecked lacks a result it owes. pending
	// counts the notChecked blocks a pass has yet to judge.
	compliant, notGoverned, notChecked, pending int
	// terms and voice say which dimensions govern the scope.
	terms, voice bool
}

// add folds another scope into the tally. A dimension that governs one of them
// governs the whole.
func (t *shipTally) add(o shipTally) {
	t.failing += o.failing
	t.sameText += o.sameText
	t.byNewChecks += o.byNewChecks
	t.termsNotChecked += o.termsNotChecked
	t.notJudged += o.notJudged
	t.compliant += o.compliant
	t.notGoverned += o.notGoverned
	t.notChecked += o.notChecked
	t.pending += o.pending
	t.terms = t.terms || o.terms
	t.voice = t.voice || o.voice
}

func shipTallyOf(c store.ShipGateCounts, gate *termGate, collectionID string, loc model.LocaleID) shipTally {
	t := shipTally{
		failing: c.Failing, sameText: c.SameText, byNewChecks: c.FoundByNewChecks,
		termsNotChecked: c.TermsNotChecked, notJudged: c.NotJudged,
		terms: gate.termsGoverned(collectionID, loc), voice: gate.voiceGoverned(collectionID, loc),
		pending: c.NotJudged,
	}
	clean := c.Clean - c.CleanBelowBar - c.NotChecked
	if t.voice {
		// Where no voice governs, a pair whose standing is still to be judged
		// owes no score.
		t.pending += c.VoicePending
		clean -= c.VoicePending
	}
	t.notChecked = c.NotChecked + t.pending
	if t.terms || t.voice {
		t.compliant = clean
	} else {
		t.notGoverned = clean
	}
	return t
}

// basisCounts is one scope's stale / unknown-basis decision counts, the part of
// the stale count the convergence loop still owes a draft for, the rejections
// it owes a draft for outside that count, and the translations that still have
// a rejected wording, with those of them only a person settles. Each is a
// count of store.DecisionBasisTally.
type basisCounts struct {
	Stale             int
	BasisUnknown      int
	Owed              int
	RejectedOwed      int
	Rejected          int
	RejectedForPerson int
}

func (c basisCounts) with(t store.DecisionBasisTally) basisCounts {
	c.Stale += t.Stale
	c.BasisUnknown += t.BasisUnknown
	c.Owed += t.Owed
	c.RejectedOwed += t.RejectedOwed
	c.Rejected += t.Rejected
	c.RejectedForPerson += t.RejectedForPerson
	return c
}

// less returns the counts without those of o.
func (c basisCounts) less(o basisCounts) basisCounts {
	c.Stale -= o.Stale
	c.BasisUnknown -= o.BasisUnknown
	c.Owed -= o.Owed
	c.RejectedOwed -= o.RejectedOwed
	c.Rejected -= o.Rejected
	c.RejectedForPerson -= o.RejectedForPerson
	return c
}

// owed is every unit the convergence loop still owes a draft for. Owed is a
// subset of Stale and RejectedOwed holds only the rejections Stale does not, so
// the two are disjoint and each unit is counted once.
func (c basisCounts) owed() int { return c.Owed + c.RejectedOwed }

// basisRollup carries the graded decision basis at both aggregation levels the
// dashboard reports: project-wide per locale, and per (collection, locale).
// Locale keys are normalized on both sides (locale.Normalize), so a ledger
// variant and a project's declared target language cannot miss each other over
// a difference in spelling.
//
// byItem keeps each item's counts per locale, for the convergence derive,
// which leaves the items that need a person out of what a run owes.
type basisRollup struct {
	project map[string]basisCounts
	byColl  map[string]map[string]basisCounts
	byItem  map[string]map[string]basisCounts
}

// forItem returns one item's counts for one locale.
func (r basisRollup) forItem(item, loc string) basisCounts {
	return r.byItem[item][basisLocaleKey(loc)]
}

// forLocale returns the project-wide counts for one locale as the dashboard
// spells it.
func (r basisRollup) forLocale(loc string) basisCounts {
	return r.project[basisLocaleKey(loc)]
}

// forCollection returns one collection's counts for one locale.
func (r basisRollup) forCollection(collectionID, loc string) basisCounts {
	return r.byColl[collectionID][basisLocaleKey(loc)]
}

func basisLocaleKey(loc string) string {
	return string(locale.Normalize(model.LocaleID(loc)))
}

// tallyDecisionBasis grades the stream's decisions against the source the
// project holds now and folds the per-(item, variant) counts the ledger returns
// into the two scopes the dashboard reports. The ledger keys on variants (locale
// plus optional tone/channel); the dashboard reports locales, so every variant
// of a locale folds into that locale's counts.
//
// A content store with no decision ledger grades nothing, which reads as no
// stale units — the same answer a project that has never recorded a decision
// gives, and the honest one: a store that keeps no decisions holds no basis to
// contradict.
func tallyDecisionBasis(ctx context.Context, cs store.ContentStore, projectID, stream string, collByItem map[string]string) (basisRollup, error) {
	out := basisRollup{project: map[string]basisCounts{}, byColl: map[string]map[string]basisCounts{},
		byItem: map[string]map[string]basisCounts{}}
	ds, ok := cs.(store.DecisionStore)
	if !ok {
		return out, nil
	}
	tallies, err := ds.TallyDecisionBasis(ctx, projectID, stream)
	if err != nil {
		return out, fmt.Errorf("grade decision basis: %w", err)
	}
	for _, t := range tallies {
		if (basisCounts{}).with(t) == (basisCounts{}) {
			continue
		}
		var variant model.EditionKey
		if err := variant.UnmarshalText([]byte(t.Variant)); err != nil || variant.Locale == "" {
			continue // a variant that names no locale belongs to no locale scope
		}
		loc := basisLocaleKey(string(variant.Locale))

		out.project[loc] = out.project[loc].with(t)

		cid := collByItem[t.ItemName]
		if out.byColl[cid] == nil {
			out.byColl[cid] = map[string]basisCounts{}
		}
		out.byColl[cid][loc] = out.byColl[cid][loc].with(t)

		if out.byItem[t.ItemName] == nil {
			out.byItem[t.ItemName] = map[string]basisCounts{}
		}
		out.byItem[t.ItemName][loc] = out.byItem[t.ItemName][loc].with(t)
	}
	return out, nil
}

// applyCompliance stamps the derived compliance fields onto one locale scope. A
// scope with nothing translated gets no rate (nothing to rate, and the additive
// fields stay omitted). The blocks not checked and not governed are reported and
// count toward neither side of the rate, which is compliant over the blocks with
// a verdict and is absent when none has one. The counts are clamped to the
// translated denominator so a stats/block-read skew can never report a rate
// above 1. The basis names the dimensions governing the scope: rule-based checks
// always, plus terms and voice where they govern it.
func applyCompliance(ls *store.LocaleTranslationStats, t shipTally) {
	if ls.TranslatedBlocks <= 0 {
		return
	}
	ls.NotCheckedBlocks = min(max(t.notChecked, 0), ls.TranslatedBlocks)
	ls.CheckPendingBlocks = min(t.pending, ls.NotCheckedBlocks)
	ls.NotGovernedBlocks = min(max(t.notGoverned, 0), ls.TranslatedBlocks-ls.NotCheckedBlocks)
	withVerdict := ls.TranslatedBlocks - ls.NotCheckedBlocks - ls.NotGovernedBlocks
	ls.CompliantBlocks = min(max(t.compliant, 0), withVerdict)
	ls.ComplianceBasis = store.ComplianceBasisFor(t.voice, t.terms)
	if withVerdict > 0 {
		rate := float64(ls.CompliantBlocks) / float64(withVerdict)
		ls.ComplianceRate = &rate
	}
}

// blockFailsChecks reports whether a block's target for a locale carries an
// error-severity finding — the "fails the ship gate" predicate shared by the
// dashboard ship-state pass (applyShipStates), the convergence derive
// (countFailingBlocks), and the bulk approve-passing endpoint.
//
// The standard per-locale set only. These callers sweep a whole project a block
// at a time and hold no item, so they resolve no point; the editor's check
// endpoints, which do hold one, add what the governance there declares. kept
// are the texts the project's terms keep unchanged in the locale
// (termGate.keptTexts).
func blockFailsChecks(ctx context.Context, block *model.Block, loc model.LocaleID, kept []string) bool {
	fails, _ := blockFailure(ctx, block, loc, kept)
	return fails
}

// blockFailure is blockFailsChecks, and sameText says that the translation
// fails for one reason: it is its source's text.
func blockFailure(ctx context.Context, block *model.Block, loc model.LocaleID, kept []string) (fails, sameText bool) {
	issues, err := runChecksOnBlock(ctx, block, pointChecks{TargetLocale: loc, Kept: kept})
	if err != nil {
		return true, false
	}
	for _, issue := range issues {
		if issue.Severity != "error" {
			continue
		}
		if issue.Type != coretools.TargetSameAsSourceCategory {
			return true, false
		}
		fails, sameText = true, true
	}
	return fails, sameText
}

// approveBlocker names the first bar a pending target misses. It exists so a
// caller can report WHY a block was left for a person in the same vocabulary
// the review queue's entries carry, rather than in one undifferentiated
// "skipped" count.
type approveBlocker string

const (
	approveBlockerNone   approveBlocker = ""
	approveBlockerChecks approveBlocker = "checks"
	approveBlockerTerms  approveBlocker = "terms"
	// approveBlockerTermsNotChecked is the terminology bar with no verdict: terms
	// or voice profile rules govern the locale and the target holds no text.
	// Approving it would claim evidence nobody gathered.
	approveBlockerTermsNotChecked approveBlocker = "terms_not_checked"
	approveBlockerVoice           approveBlocker = "voice"
	// approveBlockerVoiceNotChecked is the voice bar with no verdict: a voice
	// governs the block and could not score it.
	approveBlockerVoiceNotChecked approveBlocker = "voice_not_checked"
	// approveBlockerOriginal is a translation whose original has changed since
	// it was made (outdatedTranslations). Only a person who reads both texts
	// can approve it. It is no check, so blockApproveBlocker does not return it.
	approveBlockerOriginal approveBlocker = "original_changed"
)

// blockApproveBlocker says whether a translation is clean enough to ship
// without a person's review: it passes the rule-based checks with no
// error-severity finding and holds a passing result for every other dimension
// governing the place its item sits at, terminology and the voice bar. It is
// exactly the per-block compliant predicate applyShipStates aggregates into the
// compliance rate (#1365), judged on the translation's present words.
//
// It applies the bars in gate order and names the first one the target misses or
// has no verdict for, or approveBlockerNone when it clears them all. A bar that
// does not govern the place is skipped. Order is significant only for
// attribution: a target missing two bars is reported against the first, so the
// reported reasons sum to the skipped count.
func blockApproveBlocker(ctx context.Context, block *model.Block, item string, loc model.LocaleID, gate *termGate) approveBlocker {
	if blockFailsChecks(ctx, block, loc, gate.keptTexts(loc)) {
		return approveBlockerChecks
	}
	switch gate.compliance(ctx, block, item, loc) {
	case store.TermComplianceViolation:
		return approveBlockerTerms
	case store.TermComplianceUnchecked:
		return approveBlockerTermsNotChecked
	}
	standing, _ := gate.voice(block, item, loc)
	switch standing {
	case store.VoiceComplianceBelowBar:
		return approveBlockerVoice
	case store.VoiceComplianceUnchecked:
		return approveBlockerVoiceNotChecked
	}
	return approveBlockerNone
}
