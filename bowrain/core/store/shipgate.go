package store

import (
	"context"
	"time"
)

// Ship-gate verdicts are persisted per (block, locale). Computing a verdict
// requires source and target runs, so recomputing dashboard totals on every
// request would require a whole-project read.
//
// Each verdict records its basis: the source revision, target revision and
// governance fingerprint. Aggregates exclude verdicts with a changed basis and count them
// as not judged. Unchanged projects need only one aggregate query;
// edited projects require reading the affected blocks.
//
// A verdict holds the translation's standing against the voice bar as well,
// judged on the same words under the same governance, so a score never stands
// for other words or another voice. It counts while the verdict holds and while
// the scoring it was made by is the present one (ShipVoiceScoring).

// ShipVoiceScoring names the revision of the voice scoring a verdict's standing
// was judged by. It is a number of its own, beside the gate's fingerprint, so a
// change to it has every translation scored again and leaves the checks and the
// terminology of each verdict counted meanwhile: what a language ships as does
// not wait for the scores. Raise it when the scoring's answer can change for
// unchanged content. A verdict no scoring took part in holds 0.
const ShipVoiceScoring = 2

// ShipGateRef names one (block, locale) pair.
type ShipGateRef struct {
	BlockID string
	Locale  string
}

// ShipGateStale is one pair that needs judging, paired with the basis the
// store read for it. Basis is opaque to the caller: it travels back unchanged
// on the verdict, and the store refuses to record a verdict whose basis has
// moved since, so a target rewritten while the pass was reading blocks leaves
// no verdict claiming to have judged it.
type ShipGateStale struct {
	ShipGateRef
	Basis string
	// Due is what makes the pair due, for the trace of a pass.
	Due ShipGateDue
	// LastChecks is the revision of the checks that made the pair's last
	// verdict (ShipGateVerdict.Checks), empty where it has none.
	LastChecks string
}

// ShipGateDue is why a pair has no verdict that holds.
type ShipGateDue string

const (
	// ShipGateDueNew is a pair nothing has judged.
	ShipGateDueNew ShipGateDue = "new"
	// ShipGateDueText is a pair whose source or translation was written since. It
	// comes before the rules: such a pair is due whatever they are.
	ShipGateDueText ShipGateDue = "text"
	// ShipGateDueRules is a pair whose last verdict was made under another gate:
	// other terms, another voice, or another revision of the checks.
	ShipGateDueRules ShipGateDue = "rules"
	// ShipGateDueVoice is a pair whose verdict holds and has no voice standing.
	ShipGateDueVoice ShipGateDue = "voice"
)

// ShipGateVerdict is one pair's computed standing against the ship gate, ready
// to be stored: Fails is true when the block's target carries an error-severity
// check finding or breaches terminology governance for the locale.
type ShipGateVerdict struct {
	ShipGateRef
	// Gate fingerprints the governance the verdict was computed under, that of
	// the collection the block sits in (ShipGateQuery.GateFor).
	Gate string
	// Basis is the token that came with the stale pair, returned unchanged.
	Basis string
	Fails bool
	// SameText marks a verdict that fails for one reason: the translation is
	// its source's text.
	SameText bool
	// Checks names the revision of the checks that made the verdict. The store
	// compares it with the pair's last verdict: when a translation passed
	// another revision and neither it nor its source was written since, it fails
	// because the checks changed. The rollup counts it as FoundByNewChecks until
	// it passes, so a new draft that fails as well stays counted.
	Checks string
	// Terms is the pair's terminology verdict. Fails already holds a
	// violation; Terms is what separates a clean pair whose terminology was
	// checked from one whose locale terms govern but which had nothing to
	// check, such as an empty target, and from one no terms govern.
	Terms TermCompliance
	// Voice is the pair's standing against the bar of the voice in force where
	// the block sits.
	Voice VoiceCompliance
	// VoiceScore is the score behind that standing, as the tally of one
	// translation, for the averages (VoiceTallyStore). It holds no text where
	// Voice says that nothing was scored.
	VoiceScore VoiceTally
}

// ShipGateCounts is one scope's tally of verdicts. A scope is a
// (collection, locale) pair; the collection id is empty for items that belong
// to none, matching the dashboard's ungrouped bucket.
type ShipGateCounts struct {
	// Failing counts translated blocks whose verdict fails the gate.
	Failing int
	// SameText counts the failing blocks whose only failure is that the
	// translation is its source's text.
	SameText int
	// FoundByNewChecks counts the failing blocks that began to fail when the
	// checks changed and have not passed since. Nobody's change made them fail,
	// so no event announces them.
	FoundByNewChecks int
	// Clean counts translated blocks whose verdict passes it.
	Clean int
	// CleanBelowBar counts blocks that pass the gate but whose voice score sits
	// under the profile's bar, the ones the compliant count withholds.
	CleanBelowBar int
	// TermsNotChecked counts blocks that pass the gate in a locale terms govern
	// but carry no terminology verdict, such as an empty target.
	TermsNotChecked int
	// NotChecked counts blocks that pass the gate and are not below a voice bar,
	// yet lack a result for a dimension governing them: their terminology was
	// not checked, or a voice governs them that could not score them. The
	// compliant count leaves them out.
	NotChecked int
	// VoicePending counts blocks that pass the gate, whose terminology was
	// checked where it governs, and whose voice standing is still to be judged.
	// Where a voice governs the scope they are not checked; elsewhere they owe
	// no score.
	VoicePending int
	// FailingUnscored counts blocks that fail the gate and have no voice
	// standing yet. It changes nothing they count for, and the averages of the
	// voice wait for their scores.
	FailingUnscored int
	// NotJudged counts translated blocks with no verdict that holds: nothing has
	// judged their present words under the present governance yet.
	NotJudged int
}

// Add tallies o into c.
func (c *ShipGateCounts) Add(o ShipGateCounts) {
	c.Failing += o.Failing
	c.SameText += o.SameText
	c.FoundByNewChecks += o.FoundByNewChecks
	c.Clean += o.Clean
	c.CleanBelowBar += o.CleanBelowBar
	c.TermsNotChecked += o.TermsNotChecked
	c.NotChecked += o.NotChecked
	c.VoicePending += o.VoicePending
	c.FailingUnscored += o.FailingUnscored
	c.NotJudged += o.NotJudged
}

// Pending is how many pairs are left to judge, whole or for their voice
// standing alone.
func (c ShipGateCounts) Pending() int { return c.NotJudged + c.VoicePending + c.FailingUnscored }

// ShipGateQuery scopes a read of stored verdicts.
type ShipGateQuery struct {
	ProjectID string
	Stream    string
	// Gate fingerprints the governance the verdicts must have been computed
	// under. A verdict stored under any other fingerprint is stale.
	Gate string
	// CollectionGates are the fingerprints of the collections held to rules of
	// their own, keyed by collection id. A block's verdict holds under the gate
	// of the collection it sits in, so a file that moves between collections
	// held to different rules is judged again.
	CollectionGates map[string]string
	// Locales are the target locales the pass rates. A translated pair in any
	// other locale is neither counted nor reported stale.
	Locales []string
}

// GateFor is the fingerprint a collection's verdicts must carry.
func (q ShipGateQuery) GateFor(collectionID string) string {
	if gate, ok := q.CollectionGates[collectionID]; ok {
		return gate
	}
	return q.Gate
}

// ShipGateRollup is the per-scope tallies of the pairs a query covers.
type ShipGateRollup struct {
	// Scopes is keyed by collection id, then by locale.
	Scopes map[string]map[string]ShipGateCounts
}

// CountsFor returns one scope's tally, zero when the scope holds no pairs.
func (r ShipGateRollup) CountsFor(collectionID, locale string) ShipGateCounts {
	return r.Scopes[collectionID][locale]
}

// Pending is how many pairs are left to judge.
func (r ShipGateRollup) Pending() int {
	n := 0
	for _, byLocale := range r.Scopes {
		for _, c := range byLocale {
			n += c.Pending()
		}
	}
	return n
}

// Pairs is how many translated pairs the rollup covers.
func (r ShipGateRollup) Pairs() int {
	n := 0
	for _, byLocale := range r.Scopes {
		for _, c := range byLocale {
			n += c.Failing + c.Clean + c.NotJudged
		}
	}
	return n
}

// Count puts one verdict into a scope's tally, for a store that keeps none. The
// SQL rollup counts the verdicts it holds the same way.
func (r *ShipGateRollup) Count(collectionID, locale string, v ShipGateVerdict) {
	var c ShipGateCounts
	switch {
	case v.Fails:
		c.Failing = 1
		if v.SameText {
			c.SameText = 1
		}
	default:
		c.Clean = 1
		if v.Terms == TermComplianceUnchecked {
			c.TermsNotChecked = 1
		}
		switch {
		case v.Voice == VoiceComplianceBelowBar:
			c.CleanBelowBar = 1
		case v.Terms == TermComplianceUnchecked || v.Voice == VoiceComplianceUnchecked:
			c.NotChecked = 1
		}
	}
	r.Put(collectionID, locale, c)
}

// Put adds counts to a scope's tally.
func (r *ShipGateRollup) Put(collectionID, locale string, counts ShipGateCounts) {
	if r.Scopes == nil {
		r.Scopes = map[string]map[string]ShipGateCounts{}
	}
	if r.Scopes[collectionID] == nil {
		r.Scopes[collectionID] = map[string]ShipGateCounts{}
	}
	c := r.Scopes[collectionID][locale]
	c.Add(counts)
	r.Scopes[collectionID][locale] = c
}

// ShipVerdictStore is the persistence half of the ship gate: it counts the
// verdicts a project holds and records the ones a pass has just computed. A
// content store that does not implement it is answered by recomputing every
// pair on every pass, which is what the in-memory doubles do.
type ShipVerdictStore interface {
	// ShipGateRollup tallies the translated pairs: the verdicts that hold, and
	// how many pairs have none.
	ShipGateRollup(ctx context.Context, q ShipGateQuery) (ShipGateRollup, error)
	// StaleShipGate names pairs whose verdict is missing or was computed against
	// content, governance or a scoring the project no longer holds, ordered by
	// block and locale so a block's locales stay together: at most limit of
	// them, after the pair after. Empty is the steady state.
	StaleShipGate(ctx context.Context, q ShipGateQuery, after ShipGateRef, limit int) ([]ShipGateStale, error)
	// PutShipGateVerdicts records verdicts, each under its gate fingerprint and
	// the basis it judged, so a later rollup can tell whether it still holds.
	// It returns how many it recorded: a pair whose content moved since is not.
	PutShipGateVerdicts(ctx context.Context, projectID, stream string, verdicts []ShipGateVerdict) (int, error)
	// RatedLanguages are those of the languages that a text of the stream has a
	// translation in, sorted. sourceOnly are the collections with no language to
	// be translated into. The verdicts are judged for these languages together.
	RatedLanguages(ctx context.Context, projectID, stream string, languages, sourceOnly []string) ([]string, error)
	// ItemCollections names the items that sit in the given collections, each
	// with its collection. Whoever judges a translation needs it for the
	// collections that have rules of their own, a single edit included, so it
	// reads the names alone.
	ItemCollections(ctx context.Context, projectID, stream string, collectionIDs []string) (map[string]string, error)
	// ShipFeed reads what the public manifest of a stream last said of each
	// language, by language, and PutShipFeed records it. They go with the
	// stream when it is deleted.
	ShipFeed(ctx context.Context, projectID, stream string) (map[string]ShipFeedEntry, error)
	PutShipFeed(ctx context.Context, projectID, stream string, entries map[string]ShipFeedEntry) error
}

// ShipFeedEntry is what a project's public ship manifest last said of a
// language once everything in it was judged. A site goes on with it while a
// pass judges the language again.
type ShipFeedEntry struct {
	// State is the language's ship state there (core/convergence.ShipState).
	State string
	// TermsNotGoverned says that no terms applied to the language.
	TermsNotGoverned bool
	// WaitingSince is when a read of the manifest first found translations of
	// the language still to be judged. Zero while none wait.
	WaitingSince time.Time
}

// ShipVerdicts finds a verdict store through decorators that expose their wrapped
// store. A decorator implements ShipVerdictStore over any store, so the store at
// the bottom decides (Capability): an empty rollup from a store that keeps no
// verdicts would report no failures and nothing left to judge.
func ShipVerdicts(cs ContentStore) (ShipVerdictStore, bool) {
	return Capability[ShipVerdictStore](cs)
}
