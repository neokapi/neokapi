package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/terms"
)

// This file wraps the ONE terms-aware term-compliance predicate
// (jobs.BlockTermVerdict) the ship / compliant surfaces, the RV-E review
// re-check oracle and convergence share, so they can never
// disagree on whether a target respects the project's terminology governance.
//
// The predicate combines the two complementary directions the review loop already
// checks (review_recheck.go), lifted here so both surfaces import them:

//   - PRESENCE: the target contains a word its language avoids, from the terms
//     store (coretools.AvoidedWords, as `kapi check` finds it) and from the
//     voice profile's own rules (core/profile.Findings). A rule that only
//     reports, as an advisory one or a retired term does, makes no violation.
//   - ABSENCE: the source uses a concept that mandates a rendering for the
//     target locale and the target omits it, or a do-not-translate term is not
//     kept verbatim. coretools.TermCheckRunViolations decides both, as the
//     term-check tool does, so the CLI gate and this predicate agree.

// The checks are deterministic and offline, no DB or LLM call is made per block.
// The terms store is snapshotted in-memory once per (workspace) and the voice profile
// resolved once per (workspace, locale) by the caller (see termGate), then reused
// across every block of the ship/compliant pass.

// blockTermCompliance is the terminology verdict for a block's committed target
// for tgtLoc. The target is a violation when it USES a forbidden or competitor
// term whose rule fails (presence) or OMITS every rendering its source concept accepts
// (absence, determined as term-check determines it), and compliant when it was
// checked and does neither. The ship-state pass, the compliant rate, the review
// queue, bulk approve-passing and the concept re-check all call it.
//
// tb is the terms governing tgtLoc, a snapshot the caller resolves once; nil
// skips the terms half. profile is the voice profile for tgtLoc; nil skips the
// vocabulary half. With neither,
// terminology does not govern the locale and the verdict claims nothing. A
// target in a governed locale with no text has nothing to check, so it is
// unchecked. A caller treats both as states of their own, neither compliant
// nor a violation.
func blockTermCompliance(ctx context.Context, block *model.Block, srcLoc, tgtLoc model.LocaleID, tb terms.Terminology, profile *coreprofile.VoiceProfile) store.TermCompliance {
	c, _, _ := jobs.BlockTermVerdict(ctx, block, srcLoc, tgtLoc, tb, profile, nil)
	return c // unchecked where the terms could not be read
}

// termGate carries the governance context for one ship/compliant pass: an
// in-memory terms snapshot, and the voice in force at each place for the
// languages the pass judges. Both are read when the gate is resolved, so a
// pass reads its rules once and judges each block offline. A nil gate holds no
// governance, so every dimension it is asked about is not governed.
type termGate struct {
	srcLoc  model.LocaleID
	tb      terms.Terminology // in-memory snapshot; nil = the workspace holds no terms
	termsFP string            // digest of the snapshot, for the gate fingerprint
	// concepts is what tb indexes. Other gates read the same ones, so nothing
	// changes them. governs caches per target locale whether any of them answers
	// for it, and mandated the term-check of the rules a translation must render
	// (mandatedCheck), which share indexes.
	concepts []termtypes.Concept
	governs  map[model.LocaleID]bool
	mandated map[model.LocaleID]*coretools.TermCheckConfig
	indexes  coretools.TermRuleIndexes
	// voices are the voices in force, nil where the server keeps none.
	voices *gateVoices
	// declared is the term rules the project's recipe declares, as the last
	// push that applied them left them (store.RecipeTermRulesOf), and
	// declaredFP their encoded form, for the gate fingerprint.
	declared   coreprofile.RecipeTermRules
	declaredFP string
	// dnt are the terms the project's settings keep in every language, and
	// kept caches per target locale every text the project keeps (keptTexts).
	dnt  []string
	kept map[model.LocaleID][]string
}

// errRulesUnread marks a gate that could not be resolved because the terms or
// the voice it judges by could not be read. A surface answers it as
// unavailable, and a pass that meets it stores no verdict.
var errRulesUnread = errors.New("the terms or the voice could not be read")

// withDeclared sets the recipe's term rules on the gate, which then governs
// every locale they answer for. A nil gate is returned as it is.
func (g *termGate) withDeclared(declared coreprofile.RecipeTermRules) *termGate {
	if g == nil || declared.Empty() {
		return g
	}
	g.declared = declared
	g.declaredFP, _ = declared.Encode()
	clear(g.mandated)
	clear(g.kept)
	return g
}

// keptTexts are the texts the project's terms keep unchanged in tgtLoc: the
// protected terms of the rules a translation must render, and the project's
// own do-not-translate terms. A translation that is its source's text passes
// where the text is one of them.
func (g *termGate) keptTexts(tgtLoc model.LocaleID) []string {
	if g == nil {
		return nil
	}
	if kept, ok := g.kept[tgtLoc]; ok {
		return kept
	}
	kept := slices.Concat(coreprofile.ProtectedTerms(g.mandatedCheck(tgtLoc).TermRules), g.dnt)
	g.kept[tgtLoc] = kept
	return kept
}

// declaredFor returns the recipe's term rules for one target locale.
func (g *termGate) declaredFor(loc model.LocaleID) []coreprofile.TermRule {
	if g == nil {
		return nil
	}
	return g.declared.For(string(loc))
}

// newTermGate builds a gate around an already-resolved terms snapshot, which
// may hold nothing. Its digest lets the gate name the governance a stored
// verdict was computed under.
func newTermGate(srcLoc model.LocaleID, snap termSnapshot) *termGate {
	g := &termGate{srcLoc: srcLoc, termsFP: snap.fp,
		governs: map[model.LocaleID]bool{}, mandated: map[model.LocaleID]*coretools.TermCheckConfig{},
		kept: map[model.LocaleID][]string{}}
	if snap.terms != nil {
		g.tb, g.concepts = snap.terms, snap.terms.Shared()
	}
	return g
}

// shipGateAlgorithm names the revision of the per-block ship-gate predicate.
// It rides in every gate fingerprint, so changing what blockFailsChecks or
// blockTermCompliance determine retires every stored verdict rather than leaving
// counters that were computed by code no longer running. Bump it whenever the
// predicate's answer can change for unchanged content. What an unusable voice
// means for the terminology is carried by its marker in the fingerprint
// (gateVoices.fingerprint) and not by this number, so the places without one
// keep their verdicts.
const shipGateAlgorithm = "7"

// fingerprint names the governance in force for one collection's content ("" is
// a collection that binds no voice of its own) in a set of target locales: the
// predicate's own revision, the source language it reads, the terms snapshot,
// and each rated locale's resolved voice. Two passes that agree on this string
// judge identical content identically, which is precisely the condition under
// which a stored verdict may be counted instead of recomputed. An item that
// moves to a collection with another voice is held to another string.
//
// Locales are fingerprinted in the order given, so the caller sorts them; the
// alternative is a gate that changes with map iteration order and a corpus that
// is recomputed on every load.
func (g *termGate) fingerprint(collection string, locales []string) string {
	h := sha256.New()
	fmt.Fprintf(h, "algo=%s\n", shipGateAlgorithm)
	if g != nil {
		fmt.Fprintf(h, "src=%s\nterms=%s\n", g.srcLoc, g.termsFP)
		// Written only when the recipe declares rules, so a project without
		// them keeps the verdicts it has stored.
		if g.declaredFP != "" {
			fmt.Fprintf(h, "term_rules=%s\n", g.declaredFP)
		}
		if len(g.dnt) > 0 {
			fmt.Fprintf(h, "dnt=%q\n", g.dnt)
		}
		g.voices.fingerprint(h, collection, locales)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// collectionFingerprints is the fingerprint of each collection that binds a
// voice of its own.
func (g *termGate) collectionFingerprints(locales []string) map[string]string {
	if g == nil || g.voices == nil {
		return nil
	}
	out := make(map[string]string, len(g.voices.bound))
	for collection := range g.voices.bound {
		out[collection] = g.fingerprint(collection, locales)
	}
	return out
}

// itemsFingerprint names the governance in force for the content of several
// items.
func (g *termGate) itemsFingerprint(items, locales []string) string {
	var each []string
	for _, item := range items {
		if fp := g.fingerprint(g.collectionOf(item), locales); !slices.Contains(each, fp) {
			each = append(each, fp)
		}
	}
	switch len(each) {
	case 0:
		return g.fingerprint("", locales)
	case 1:
		return each[0]
	}
	slices.Sort(each)
	h := sha256.Sum256([]byte(strings.Join(each, "\n")))
	return hex.EncodeToString(h[:])
}

// collectionOf is the collection whose voice governs an item, or "" for the
// stream's.
func (g *termGate) collectionOf(item string) string {
	if g == nil {
		return ""
	}
	return g.voices.collection(item)
}

// voiceFor is the voice in force where an item sits.
func (g *termGate) voiceFor(item string, loc model.LocaleID) gateVoice {
	return g.voiceIn(g.collectionOf(item), loc)
}

// voiceIn is the voice in force for a collection's content.
func (g *termGate) voiceIn(collection string, loc model.LocaleID) gateVoice {
	if g == nil {
		return gateVoice{}
	}
	return g.voices.in(collection, loc)
}

// voice scores a block's present translation against the voice in force where
// its item sits, and says where the score stands against that voice's bar. The
// score holds only for a standing that passes or is below the bar.
func (g *termGate) voice(block *model.Block, item string, loc model.LocaleID) (store.VoiceCompliance, coreprofile.ComplianceScore) {
	at := g.voiceFor(item, loc)
	if !at.governs() {
		return store.VoiceComplianceNotGoverned, coreprofile.ComplianceScore{}
	}
	score, ok := at.scorer.Score(block, loc)
	switch {
	case !ok:
		return store.VoiceComplianceUnchecked, coreprofile.ComplianceScore{}
	case score.Overall < at.profile.ComplianceBar():
		return store.VoiceComplianceBelowBar, score
	default:
		return store.VoiceCompliancePassing, score
	}
}

// voiceShown is a translation's voice score and the bar it is held to, as a
// review surface shows them. Where no voice governs both are nil, and a voice
// that could not score the text shows its bar alone.
func (g *termGate) voiceShown(block *model.Block, item string, loc model.LocaleID) (score, bar *int) {
	standing, got := g.voice(block, item, loc)
	if standing == store.VoiceComplianceNotGoverned {
		return nil, nil
	}
	b := g.voiceFor(item, loc).profile.ComplianceBar()
	if standing != store.VoiceComplianceUnchecked {
		score = &got.Overall
	}
	return score, &b
}

// compliance is block's terminology verdict for tgtLoc under the governance
// where its item sits, from the shared predicate (jobs.BlockTermVerdict). The
// terms snapshot takes part only for a locale it governs, the recipe's term
// rules for the locale always, and a nil gate governs nothing.
func (g *termGate) compliance(ctx context.Context, block *model.Block, item string, tgtLoc model.LocaleID) store.TermCompliance {
	c, _ := g.termVerdict(ctx, block, item, tgtLoc)
	return c
}

// termVerdict is compliance with the rule behind it: the one a violation broke,
// or one that the translation breaks and that only reports. The rule is zero
// where there is none.
func (g *termGate) termVerdict(ctx context.Context, block *model.Block, item string, tgtLoc model.LocaleID) (store.TermCompliance, store.RuleTally) {
	if g == nil {
		return store.TermComplianceNotGoverned, store.RuleTally{}
	}
	var tb terms.Terminology
	if g.snapshotGoverns(tgtLoc) {
		tb = g.tb
	}
	voice := g.voiceFor(item, tgtLoc)
	c, rule, _ := jobs.BlockTermVerdictUnder(ctx, block, tb, voice.profile, g.mandatedCheck(tgtLoc))
	if voice.unusable && c != store.TermComplianceViolation {
		// The voice may hold word rules, and nothing could read them.
		return store.TermComplianceUnchecked, rule
	}
	return c, rule
}

// mandatedCheck is the term-check of the rules a translation into tgtLoc must
// render: those the terms snapshot's concepts impose and those the recipe
// declares, a declared rule standing in for a concept's rule on the same term,
// as kapi's terms gate resolves them. It is made once, because a pass asks for
// each translation. A declared rule marked advisory reports in kapi and never
// makes a violation here.
func (g *termGate) mandatedCheck(tgtLoc model.LocaleID) *coretools.TermCheckConfig {
	if cfg, ok := g.mandated[tgtLoc]; ok {
		return cfg
	}
	var rules []coreprofile.TermRule
	if g.snapshotGoverns(tgtLoc) {
		rules = terms.RulesFromConcepts(g.concepts, g.srcLoc, tgtLoc)
	}
	rules = coreprofile.WithDeclaredTermRules(rules, g.declaredFor(tgtLoc))
	cfg := &coretools.TermCheckConfig{TermRules: rules, SourceLocale: g.srcLoc, TargetLocale: tgtLoc, Indexes: &g.indexes}
	g.mandated[tgtLoc] = cfg
	return cfg
}

// termCheckConfig is the term-check a translation into tgtLoc is held to
// (mandatedCheck). It is nil when nothing governs tgtLoc by terms, and for a nil
// gate.
func (g *termGate) termCheckConfig(tgtLoc model.LocaleID) *coretools.TermCheckConfig {
	if g == nil {
		return nil
	}
	cfg := g.mandatedCheck(tgtLoc)
	if len(cfg.TermRules) == 0 {
		return nil
	}
	return cfg
}

// termOverlays are the term-check's spans over a source and a translation of it
// into tgtLoc, for a surface that marks where the terms are
// (coretools.TermCheckOverlaysBeside). A rendering inside a word to avoid counts
// as missing. There are none where no rule requires a term in tgtLoc.
func (g *termGate) termOverlays(ctx context.Context, source, target []model.Run, tgtLoc model.LocaleID) ([]model.Overlay, error) {
	cfg := g.termCheckConfig(tgtLoc)
	if cfg == nil {
		return nil, nil
	}
	var avoided []check.Finding
	if g.snapshotGoverns(tgtLoc) {
		var err error
		if avoided, err = coretools.AvoidedWordsIn(g.tb, g.srcLoc, tgtLoc).Findings(ctx, source, target); err != nil {
			return nil, fmt.Errorf("look up the words to avoid in a translation: %w", err)
		}
	}
	return coretools.TermCheckOverlaysBeside(cfg, source, target, avoided), nil
}

// conceptsGovern reports whether terms govern translations from source into
// target: whether at least one concept has a rule for them (terms.RuleForConcept,
// the derivation of kapi's term rules), in target or in the language beneath it.
// A word to avoid in fr applies in fr-CA too. Concepts with terms for other
// languages only leave target ungoverned.
func conceptsGovern(concepts []termtypes.Concept, source, target model.LocaleID) bool {
	languages := terms.LookupLocales(target)
	return slices.ContainsFunc(concepts, func(c termtypes.Concept) bool {
		return slices.ContainsFunc(languages, func(l model.LocaleID) bool {
			_, ok := terms.RuleForConcept(c, source, l)
			return ok
		})
	})
}

// snapshotGoverns reports whether the terms snapshot governs translations from
// the project's source language into tgtLoc (conceptsGovern).
func (g *termGate) snapshotGoverns(tgtLoc model.LocaleID) bool {
	if g == nil || g.tb == nil {
		return false
	}
	if governs, ok := g.governs[tgtLoc]; ok {
		return governs
	}
	governs := conceptsGovern(g.concepts, g.srcLoc, tgtLoc)
	g.governs[tgtLoc] = governs
	return governs
}

// termsGoverned reports whether terminology governs a collection's content in
// tgtLoc: the terms snapshot governs the language, the recipe declares term
// rules for it, or the voice in force there holds a rule that applies to a
// block, as one that cannot be used may. It agrees with compliance, which is not governed for every target of a
// place this reports false for, and it drives the compliance basis and the
// not-governed count.
func (g *termGate) termsGoverned(collection string, tgtLoc model.LocaleID) bool {
	if g == nil {
		return false
	}
	voice := g.voiceIn(collection, tgtLoc)
	return g.snapshotGoverns(tgtLoc) || len(g.declaredFor(tgtLoc)) > 0 ||
		voice.unusable || coreprofile.BlockRuleCount(voice.profile) > 0
}

// voiceGoverned reports whether a voice is bound for a collection's content in
// tgtLoc, which is what puts a voice bar on its blocks.
func (g *termGate) voiceGoverned(collection string, tgtLoc model.LocaleID) bool {
	return g.voiceIn(collection, tgtLoc).governs()
}

// resolveTermGate builds the governance gate of a project's ship/compliant pass
// over the given target locales: an in-memory snapshot of the terms that apply
// in the project (termscope.StoreView), the voice in force at each place on the
// stream, and the term rules the project's recipe declares. The gate is
// deterministic and offline, with no per-block DB or LLM call. Returns nil when
// the project has no terms store, no voice store and no recipe term rules, and
// a nil gate governs nothing.
//
// Terms or a voice that cannot be read are errRulesUnread: a gate without them
// would read a rule nobody could read as a rule nobody set.
func (s *Server) resolveTermGate(ctx context.Context, proj *store.Project, stream, wsID string, locales []model.LocaleID) (*termGate, error) {
	if proj == nil {
		return nil, nil
	}
	gate, err := s.projectTermGate(ctx, proj, wsID)
	if err != nil {
		return nil, err
	}
	if gate.tb == nil && s.VoiceStore == nil && gate.declared.Empty() && len(gate.dnt) == 0 {
		return nil, nil
	}
	if s.VoiceStore != nil {
		words := func(loc model.LocaleID) []coreprofile.TermRule { return terms.SourceWordRules(gate.concepts, loc) }
		if gate.voices, err = s.readGateVoices(ctx, proj, stream, wsID, locales, words); err != nil {
			return nil, fmt.Errorf("%w: %w", errRulesUnread, err)
		}
	}
	return gate, nil
}

// projectTermGate is the gate of resolveTermGate without a voice: the terms that
// apply in the project and the term rules its recipe declares, for every language.
// It is never nil without an error.
func (s *Server) projectTermGate(ctx context.Context, proj *store.Project, wsID string) (*termGate, error) {
	// Terms snapshot: read every concept once and index them in memory, so the
	// per-block LookupAll calls never touch the database. A server with no terms
	// store, one that holds none, and a project in no workspace leave the
	// snapshot nil.
	var snap termSnapshot
	if wsID != "" {
		tb, err := s.projectTermsByID(ctx, wsID, proj.ID)
		switch {
		case errors.Is(err, errKnowledgeUnavailable):
		case err != nil:
			return nil, fmt.Errorf("%w: %w", errRulesUnread, err)
		case tb != nil:
			if snap, err = s.termSnapshots.snapshot(ctx, termSnapshotKey(wsID, proj.ID), tb); err != nil {
				return nil, fmt.Errorf("%w: %w", errRulesUnread, err)
			}
		}
	}

	gate := newTermGate(proj.DefaultSourceLanguage, snap)
	gate.dnt = jobs.ProjectDNTTerms(proj)
	// The term rules the recipe declares are in the push that applied them.
	return gate.withDeclared(store.RecipeTermRulesOf(proj)), nil
}

// readTermSnapshot reads every concept from a workspace terms and indexes them
// in a fresh in-memory terms, so the ship/compliant pass can run LookupAll per
// block offline. A store with no terms has no snapshot. Relations are not
// copied: the shared predicate does not follow USE_INSTEAD / REPLACED_BY
// redirection, matching the review loop's primitive check.
//
// The digest is of exactly what was indexed, the concepts as
// the snapshot holds them, not as the store spells them, so a gate fingerprint
// changes if and only if the governance the predicate actually applies changed.
// A concept dropped by AddConcept is therefore absent from both the snapshot and
// the digest, which is the honest pairing: verdicts are counted as computed.
func readTermSnapshot(ctx context.Context, tb terms.Store) (termSnapshot, error) {
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return termSnapshot{}, err
	}
	if len(concepts) == 0 {
		return termSnapshot{}, nil
	}
	mem := terms.NewInMemoryStore()
	h := sha256.New()
	for _, c := range concepts {
		// A concept that does not make it into the snapshot is a term the
		// compliant gate then fails to enforce, silently and for that check
		// only. Nothing here can repair it mid-snapshot, so it is logged and
		// the gate runs on what it has.
		if err := mem.AddConcept(ctx, c); err != nil {
			slog.ErrorContext(ctx, "termcheck: concept omitted from the snapshot; it will not be enforced",
				"concept", c.ID, "error", err)
			continue
		}
		// Every field the predicate reads takes part, because the digest's job
		// is to retire a stored verdict exactly when the governance behind it
		// moved. DoNotTranslate determines whether a target must keep the term at
		// all, and a term's declared forms determine which targets satisfy a rule,
		// so a snapshot differing only in those governs differently.
		fmt.Fprintf(h, "%s|%s|%t|", c.ID, c.Domain, c.DoNotTranslate)
		for _, t := range c.Terms {
			fmt.Fprintf(h, "%s/%s/%s/%t/%s,", t.Locale, t.Text, t.Status, t.CompetitorTerm, strings.Join(t.Forms, "+"))
		}
		// An advisory concept and one that applies in part of a text weigh
		// differently on a voice score. Written only where they hold, so a
		// workspace without them keeps the verdicts it has stored.
		if scope := c.TextScope(); c.Advisory || scope != "" {
			fmt.Fprintf(h, "|%t|%s", c.Advisory, scope)
		}
		h.Write([]byte{'\n'})
	}
	return termSnapshot{terms: mem, fp: hex.EncodeToString(h.Sum(nil))}, nil
}

// revisionedTerms is a terms store that names the revision of what it holds
// (the PostgreSQL store's PostgresStore.Revision): a token every write through
// it replaces, in the write's own transaction.
type revisionedTerms interface {
	Revision(ctx context.Context) (string, error)
}

const (
	// maxKeptTerms is how many bytes of terms a server keeps in all.
	maxKeptTerms = 64 << 20
	// maxKeptTermsOf is how many of them one project may take. The terms of a
	// larger one are read for each check.
	maxKeptTermsOf = maxKeptTerms / 2
	// keptTermsFor is how long the terms of a project nobody checks stay.
	keptTermsFor = 10 * time.Minute
)

// termSnapshot is the terms of one project, read at revision, and their digest.
// Checks share it, so nothing changes it. terms is nil where there are none.
type termSnapshot struct {
	revision string
	terms    *terms.InMemoryStore
	fp       string
}

// size is about how many bytes the snapshot takes.
func (s termSnapshot) size() int {
	if s.terms == nil {
		return 0
	}
	return s.terms.Size()
}

// termSnapshotCache keeps each project's terms snapshot under the revision
// of the terms it was read at, so the checks that resolve the term gate (a
// commit, the ship and review passes) read a project's whole terms once per
// revision rather than once per call. A store that names no revision, or
// names none yet, is read every time.
//
// The revision is read before the terms, so a snapshot is never older than
// the revision it is kept under: a write that lands between the two reads
// leaves a snapshot that already holds it under the revision before it, which
// the next call reads past. Every replica of the server checks the revision
// on every call, so a write through another one is seen at the next call.
// Checks that ask for the same revision at the same time wait for one read.
//
// What it keeps is bounded in bytes (maxKeptTerms), and so is the share of one
// project. A project with more terms than that is read on every call, which the
// log says once. A snapshot whose revision reads empty or fails is dropped.
type termSnapshotCache struct {
	kept  kept[snapshotKey, termSnapshot]
	reads sharedReads[termSnapshot]

	mu sync.Mutex
	// large are the projects whose terms were over their share when they were
	// last read.
	large map[snapshotKey]bool
}

// snapshot returns the snapshot of tb, the terms of project key: the one kept
// for the revision tb holds now, else a fresh read, kept when it read cleanly.
// Terms that cannot be read are an error.
func (c *termSnapshotCache) snapshot(ctx context.Context, key snapshotKey, tb terms.Store) (termSnapshot, error) {
	rt, ok := tb.(revisionedTerms)
	if !ok {
		return readTermSnapshot(ctx, tb)
	}
	rev, err := rt.Revision(ctx)
	if err != nil || rev == "" {
		c.kept.drop(key)
		return readTermSnapshot(ctx, tb)
	}
	if held, ok := c.kept.of(key); ok && held.revision == rev {
		return held, nil
	}
	snap, _, err := c.reads.do(ctx, partjoin.NUL(key.workspace, key.project, rev), func(ctx context.Context) (termSnapshot, error) {
		snap, err := readTermSnapshot(ctx, tb)
		if err != nil {
			c.kept.drop(key)
			return termSnapshot{}, err
		}
		snap.revision = rev
		c.keep(ctx, key, snap)
		return snap, nil
	})
	return snap, err
}

// keep keeps snap as the project's, and says so once when it is too large.
func (c *termSnapshotCache) keep(ctx context.Context, key snapshotKey, snap termSnapshot) {
	size := snap.size()
	fits := c.kept.keepWithin(keptLimits{all: maxKeptTerms, one: maxKeptTermsOf, unused: keptTermsFor}, key, snap, size)
	c.mu.Lock()
	defer c.mu.Unlock()
	if fits {
		delete(c.large, key)
		return
	}
	if !c.large[key] {
		slog.WarnContext(ctx, "termcheck: the terms of a project are too large to keep; each check reads them again",
			"workspace", key.workspace, "project", key.project, "bytes", size, "limit", maxKeptTermsOf)
	}
	if c.large == nil {
		c.large = map[snapshotKey]bool{}
	}
	c.large[key] = true
}

// termSnapshotKey is the key a project's terms snapshot is kept under. The
// projects of a workspace read one store at one revision, but each sees the
// concepts that apply in it, so each keeps a snapshot of its own.
func termSnapshotKey(wsID, projectID string) snapshotKey {
	return snapshotKey{wsID, projectID}
}

// snapshotKey is a terms snapshot's key: the workspace and the project.
type snapshotKey struct{ workspace, project string }
