package host

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/tool"
)

// computeSourceReadiness rolls up source-authoring readiness over the project's
// distinct source files and evaluates it against the optional source gate. It is
// the source-side counterpart of ComputeShipCoverage; source content is shared
// across locales, so files are deduped by path.
func (a *App) computeSourceReadiness(ctx context.Context, proj *project.KapiProject, root string, units []VerifyUnit) (SourceCoverage, error) {
	g, err := proj.BuildSourceGate()
	if err != nil {
		return SourceCoverage{}, err
	}

	states, unreadable, err := a.settleSourceStates(ctx, root, string(proj.Defaults.SourceLanguage), units)
	if err != nil {
		return SourceCoverage{}, err
	}

	ladder := gate.SourceLadder()
	cov := gate.NewCoverage(states)
	sc := SourceCoverage{Total: cov.Total, Pct: map[string]int{}, Unreadable: unreadable}
	for _, st := range ladder {
		sc.Pct[st] = int(math.Round(cov.AtLeastPct(ladder, st)))
	}
	if len(g) > 0 {
		sc.Gated = true
		res := gate.Evaluate(g, cov, ladder)
		sc.Shippable = res.Pass
		sc.Pending = res.Shortfalls
	} else {
		sc.Shippable = true
	}
	return sc, nil
}

// convergeTranslateAfter resolves the project's defaults.translate_after level,
// which holds each block's convergence fan-out (`kapi up`) until its source
// reaches it. The coverage bar SourceGate that `kapi check --ship` evaluates is a
// separate setting. An unset/unknown value resolves to the default
// (written), so the local venue holds identically to the Bowrain server
// (bowrain/core/store.TranslateAfterFor). The second result reports whether the raw
// value named a recognized level (false = a typo fell back to the default).
func convergeTranslateAfter(proj *project.KapiProject) (model.TranslateAfterLevel, bool) {
	return model.ResolveTranslateAfter(proj.Defaults.TranslateAfter)
}

// settleSourceStates settles the project's source-locale blocks and returns each
// translatable unit's rung on the source ladder, written or established. It holds
// nothing: the report is owed whatever level the project waits for.
//
// It is the one source-axis derivation. Settling runs the provider-free source
// checks (check.SettleSourceStatus), so the source line agrees with a run on every
// format, including the many with nowhere to write a per-block status.
//
// A format with no registered reader is the one survivable outcome here: the
// file was never opened, and a format can come from a plugin that is missing on
// this machine. The names are returned so a report can say what it did not
// measure. Every other error propagates.
func (a *App) settleSourceStates(ctx context.Context, root, sourceLang string, units []VerifyUnit) (states, unreadable []string, err error) {
	s, err := a.settleSource(ctx, root, "", sourceLang, model.TranslateAfterNone, units, nil)
	if err != nil {
		return nil, nil, err
	}
	return s.states, s.unreadable, nil
}

// settledSource is one settle over the source: each translatable unit's rung,
// and the translate_after hold over the files that feed a target language.
type settledSource struct {
	states []string
	// held counts the blocks the level holds, and heldOf the translatable
	// blocks it was measured against, both over the files that feed a target.
	held, heldOf int
	// words names the first texts held for their words: the file, the text's key
	// and what was found.
	words      []string
	unreadable []string
}

// maxHeldWords is how many held texts the settle line names.
const maxHeldWords = 5

// settleSource settles every source file in units. recipe is the project's, whose
// word rules it reads at every level but `none`. feeds names the source files whose
// translations the level can hold; nil counts every file.
func (a *App) settleSource(ctx context.Context, root, recipe, sourceLang string, level model.TranslateAfterLevel, units []VerifyUnit, feeds map[string]bool) (settledSource, error) {
	var states, words []string
	held, heldOf := 0, 0
	// Committed establishments, seeded onto each block before it settles, so
	// the settle keeps a person's decision and an `established` level can admit
	// the unit. Without them a project asking for `translate_after: established`
	// would hold its fan-out forever.
	approvals, aerr := a.loadSourceApprovals(ctx, root, sourceLang)
	if aerr != nil {
		return settledSource{}, aerr
	}
	docs := a.documentIndexOrEmpty(ctx, root)
	var wording *wordingRules
	if level != model.TranslateAfterNone {
		var werr error
		if wording, werr = a.newWordingRules(ctx, recipe, sourceLang); werr != nil {
			return settledSource{}, werr
		}
		defer wording.close()
	}

	seen := map[string]bool{}
	noReader := map[string]bool{}
	for _, u := range units {
		if seen[u.SourcePath] {
			continue
		}
		seen[u.SourcePath] = true
		blocks, berr := a.readSource(ctx, u)
		if berr != nil {
			if errors.Is(berr, registry.ErrUnknownFormat) {
				noReader[u.SourceFormat] = true
				continue
			}
			return settledSource{}, berr
		}
		approved := approvals.document(docs.Scope(root, u.SourcePath), blocks)
		feedsTarget := feeds == nil || feeds[u.SourcePath]
		for _, b := range blocks {
			if !b.Translatable {
				continue
			}
			if approved.approves(b) {
				establishSource(b)
			}
			found, werr := wording.findings(ctx, u.SourcePath, b)
			if werr != nil {
				return settledSource{}, werr
			}
			check.SettleSourceStatus(ctx, b, found...)
			if feedsTarget {
				heldOf++
				if level != model.TranslateAfterNone && !level.AdmitsBlock(b) {
					held++
					if i := slices.IndexFunc(found, check.Holds); i >= 0 && len(words) < maxHeldWords {
						words = append(words, fmt.Sprintf("%s %s (%s)", projectRel(root, u.SourcePath), blockKey(b), found[i].Message))
					}
				}
			}
			states = append(states, sourceUnitState(b))
		}
	}
	return settledSource{states: states, held: held, heldOf: heldOf, words: words, unreadable: sortedFormatSet(noReader)}, nil
}

// settleAndCountHeldSource settles the project's whole source (srcUnits and
// targetUnits, deduped by path) and counts how many translatable blocks in the
// files that feed a target language (targetUnits) rank below the given
// translate_after level, the blocked-on-source count `kapi up` surfaces. It is
// the local, file-scan counterpart of the server's settleSource + gate rollup,
// sharing the same core.check settle derivation. Level `none`
// (TranslateAfterNone) settles nothing and holds nothing (the opt-out never pays
// the settlement cost).
//
// len(states) counts every translatable source block, so a project with no
// target language reports the source it has; heldOf counts the translatable
// blocks in the files that feed a target, which is what the hold is measured
// against.
func (a *App) settleAndCountHeldSource(ctx context.Context, recipe, sourceLang string, level model.TranslateAfterLevel, srcUnits, targetUnits []VerifyUnit) (settledSource, error) {
	if level == model.TranslateAfterNone {
		return settledSource{}, nil
	}
	feeds := make(map[string]bool, len(targetUnits))
	for _, u := range targetUnits {
		feeds[u.SourcePath] = true
	}
	// The target units come first, so a source file both lists name is read
	// under the binding the fan-out reads it under.
	units := append(append([]VerifyUnit{}, targetUnits...), srcUnits...)
	return a.settleSource(ctx, filepath.Dir(recipe), recipe, sourceLang, level, units, feeds)
}

// reviewedIndex maps each unit (document + block identity + locale) to its
// committed review decision, loaded from the project state store (core/state).
// A reader asks through the document it holds (document), which finds the
// record made about each text whatever name the text has now. A unit reads at
// its decided rung (established for an approval, draft for a
// rejection) only while the recorded decision still judges the CURRENT
// translation. The decision carries the targetHash it applied to. An edit since
// the decision invalidates it, and the unit drops back to the `translated`
// presence baseline; a rejected unit re-enters review once retranslated. This
// is the authoritative carrier for review state, since a plain target file
// holds no status. The content memory is the recycle corpus only.
type reviewedIndex struct {
	byUnit map[reviewUnit]reviewedEntry
	// records holds the same records by document and language, as a reader
	// matches them with the document it holds (document).
	records map[reviewDocument][]state.UnitState
	// aiReviews carries advisory AI pre-review annotations (score + model),
	// independent of any decision, so the review queue can display them.
	aiReviews map[reviewUnit]aiReviewEntry
	// loop is the block history, which holds the basis of each translation a
	// flow wrote (host/loopbasis.go). A unit with no record in byUnit is
	// graded by the flow's last write to it.
	loop *loopWrites
	// source is the project's source language, the key a project read files
	// a block's source under, which a recorded basis may have been taken under
	// (state.ReadSource).
	source model.LocaleID
}

type reviewedEntry struct {
	status     model.TargetStatus
	targetHash string
	// contentHash is the record's BASIS by hash: the source wording it was
	// recorded against (state.SourceHash), what a decider blessed or what the
	// loop translated. basis names the same source by revision, and a record
	// that carries it is graded by it. Both empty on a record written before
	// the basis was tracked: unknown, not stale.
	contentHash string
	basis       string
	// by is the recorded decider identity ("" for a plain human decision,
	// "ai/<model>" for an autonomous AI approval, "agent/<client>" for an MCP
	// agent). Gate evaluation distinguishes only the "ai/" prefix.
	by string
	// decided separates the two kinds of record that share this index. A
	// decision moves a unit up or down the ladder and is a person's; a basis the
	// loop recorded for a target it wrote moves nothing and belongs to no one.
	// Both carry the same two hashes, which is the point: source drift is
	// derived on read from the basis, whoever wrote it. Only a decision may
	// promote a unit, so an undecided record that reached the ladder would read
	// as a rejection and demote every translation the loop produced.
	decided bool
	// governing is the context the record's answer stands under
	// (state.UnitState.GoverningContext): what the decider approved it under,
	// or what the producer stamped. Empty for an ungoverned answer.
	governing string
	// revision is the revision of the translation the record is about: the
	// one a decision blessed, or the one a flow's write left (read from the
	// block history). A record that carries it is graded by it rather than by
	// targetHash.
	revision string
	// at is when the decision was made (state.UnitState.DecidedAt).
	at string
	// producerKind is how a tool made the translation, as the
	// producer's origin in the block history records it (model.Origin.Kind).
	// Empty for a decision, which records who judged it, not how it was made.
	producerKind string
	// unmade says that a flow wrote the text and no step of the flow put a stamp
	// on it, as it does for a text it has no translation for (unmadeByFlow).
	unmade bool
	// byHand says that somebody made the translation outside kapi, and that the
	// original has changed since (madeByHand).
	byHand bool
}

// governingFingerprint reports what the record says governed the translation a
// block holds for the locale, or "" when the record holds nothing for the unit
// or describes a different translation than the one on disk. A record's
// fingerprint is a statement about the answer it recorded, so it says nothing
// about wording somebody has since put in its place.
func (d *reviewedDocument) governingFingerprint(b *model.Block) string {
	e, ok := d.lookup(b)
	if !ok || e.approvesUnknown() || !e.blessesTarget(d.reading(b)) {
		return ""
	}
	return e.governing
}

// approvesUnknown reports whether the entry approves a translation without
// saying which one, and so approves none (state.UnitState.ApprovesUnknown).
func (e reviewedEntry) approvesUnknown() bool {
	return e.status == model.TargetStatusEstablished && e.revision == "" && e.targetHash == ""
}

// blessesTarget reports whether nothing contradicts the decision's target half:
// the translation on disk is the one it judged, or the record names none. An
// approval that names none applies to no translation all the same
// (approvesUnknown), and a rejection that names none holds until somebody
// writes another (loopWrites.replacedSince).
//
// It tells apart the two ways a decision stops applying. A decision whose
// target half still holds but whose source moved is a blessing beside a
// sentence it never judged. One whose target has moved too says nothing at all
// about what is on disk.
func (e reviewedEntry) blessesTarget(r state.Reading) bool {
	if e.revision != "" {
		return r.Revision == e.revision
	}
	return e.targetHash == "" || r.TargetHash == e.targetHash
}

// lookup returns the record a block's text is graded by. That is the text's
// recorded decision when it has one, unless the translation was changed after
// it and its source after that. Otherwise it is whichever of the unit's
// undecided record and the last write to the translation (its basis, from the
// block history) describes the translation on disk, the write when both do.
// Failing that, it is the undecided record, then the write, then nothing. An
// approval that names no translation counts as undecided here.
//
// An undecided record in the ledger is a basis an earlier release recorded
// beside a translation, for a Kapi Desktop edit or a loop pass; a project's
// ledger keeps the records it was given. Nothing updates it when the
// translation is written again, so a record that no longer describes the file
// says nothing about the newer write, which does.
func (d *reviewedDocument) lookup(b *model.Block) (reviewedEntry, bool) {
	e, recorded := d.decision(b)
	if recorded && e.decided && !e.approvesUnknown() {
		read := d.reading(b)
		if !e.blessesTarget(read) {
			// The wording was changed since the decision, and the source since
			// the wording.
			if w, wrote := d.recordedWrite(b); wrote && w.blessesTarget(read) && w.gradeBasis(read) == basisStale {
				return w, true
			}
		}
		return e, true
	}
	w, wrote := d.recordedWrite(b)
	switch {
	case wrote && (!recorded || w.blessesTarget(d.reading(b))):
		return w, true
	case recorded:
		return e, true
	}
	return reviewedEntry{}, false
}

// decision is the ledger's record of the block. A rejection that names no
// translation gets the one that was there when it was made, once somebody has
// written another (loopWrites.replacedSince).
func (d *reviewedDocument) decision(b *model.Block) (reviewedEntry, bool) {
	unit, recorded := d.decisions.Recorded(blockKey(b))
	if !recorded {
		return reviewedEntry{}, false
	}
	e, recorded := d.index.byUnit[reviewUnitKey(d.scope, unit, d.locale)]
	if recorded && e.decided && e.status == model.TargetStatusDraft && e.revision == "" && e.targetHash == "" {
		e.revision, _ = d.index.loop.replacedSince(d.scope, blockKey(b), d.locale, d.reading(b), e.at)
	}
	return e, recorded
}

// recordedWrite is the write that names the source of the block's translation,
// as the record lookup grades it: the one that left the translation the block
// holds, else the latest, which then describes another translation. An edit that
// names no source is one where it was beside an earlier source (besideEarlier). A
// translation that somebody made by hand has one where it was beside an earlier
// source (madeByHand).
func (d *reviewedDocument) recordedWrite(b *model.Block) (reviewedEntry, bool) {
	if e, ok := d.madeByHand(b); ok {
		return e, true
	}
	row, ok := d.write(b)
	if !ok {
		return reviewedEntry{}, false
	}
	if row.After == model.AbsentRevision || (!madeFromSource(row) && !d.besideEarlier(b, row)) {
		return reviewedEntry{}, false
	}
	return writtenEntry(row), true
}

// besideEarlier reports whether the block's translation is an edit that names no
// source and was beside another source than the one the block has now. The
// translation is outdated then.
//
// An edit found beside the present source is not on record as made from it: the
// source may have changed before a read found the edit. A copy of the source is
// no translation of it, because a file can have one where a translation is
// missing. Where the latest change left another translation beside the present
// source, somebody put the edit back beside that source. A text named by its
// place can have taken the name of the edit, so the edit is of this block only
// where no other text has the translation or the source that was beside it.
func (d *reviewedDocument) besideEarlier(b *model.Block, row history.Row) bool {
	read := d.reading(b)
	if !editWithoutSource(row) || row.After != read.Revision || hadOriginal(row, read) ||
		row.ContentHash == state.SourceHash(b.TargetText(model.LocaleID(d.locale))) {
		return false
	}
	if d.index.loop.takesNames(d.scope, blockKey(b)) && len(d.texts().byRev[read.Revision]) > 1 || d.ofAnotherText(b, row) {
		return false
	}
	last, ok := d.index.loop.last(d.scope, blockKey(b), localeEdition(d.locale))
	return !ok || last.After == read.Revision || !hadOriginal(last, read)
}

// writtenEntry is the record a write of a translation stands for.
func writtenEntry(row history.Row) reviewedEntry {
	return reviewedEntry{
		status: model.TargetStatusTranslated, contentHash: row.ContentHash, basis: row.Basis,
		revision: row.After, governing: row.Producer.ContextFingerprint,
		producerKind: row.Producer.Kind,
		unmade:       unmadeByFlow(row),
	}
}

// producerKind reports how the tool that wrote the block's translation made it
// (model.Origin.Kind), or "" when no tool's write describes the translation on
// disk.
func (d *reviewedDocument) producerKind(b *model.Block) string {
	w, ok := d.recordedWrite(b)
	if !ok || !w.blessesTarget(d.reading(b)) {
		return ""
	}
	return w.producerKind
}

// basisVerdict grades a recorded basis against the source in front of the
// reader. This is the derived half of the basis: a record is a fact and is
// never rewritten, so a source edit changes whether the record still describes
// the project.
type basisVerdict int

const (
	// basisNone: nothing is recorded for this unit and locale. A target here is
	// one the project has no record of: written by hand, or present before
	// kapi ever ran. Nothing can call it stale, and the loop leaves it alone.
	basisNone basisVerdict = iota
	// basisUnknown: a record whose basis says nothing about the source in front
	// of the reader: a decision written before the basis was tracked, or a basis
	// the loop recorded for a translation somebody has since rewritten. It keeps
	// its rung; only the count of such records is reported.
	basisUnknown
	// basisCurrent: the record was made against the source the project holds now.
	basisCurrent
	// basisStale: the source moved since the record was made.
	basisStale
)

type aiReviewEntry struct {
	score int
	model string
	// review is the pre-review as recorded, which says which translation it
	// judged (state.AIReview.Fresh).
	review *state.AIReview
}

// reviewUnitKey is the index's identity: the document a decision was made in,
// the unit it was made about, and the locale it was made for. The document
// belongs in it because a unit id is unique inside its document and nowhere
// wider. Without it, one page's decision would answer for every page in the
// collection with the same id.
func reviewUnitKey(scope, unit, locale string) reviewUnit {
	return reviewUnit{scope, unit, locale}
}

// reviewUnit is the key reviewUnitKey returns.
type reviewUnit struct{ scope, unit, locale string }

// reviewDocument is a document in one language.
type reviewDocument struct{ scope, locale string }

// grade looks a block's record up once and reports the entry, how its basis
// stands against the CURRENT source, and whether a decision on it still
// applies.
//
// A decision applies only while both halves of the pairing it blessed hold: the
// translation it judged and the source it judged it for. Either moving retires
// it. An approval that names no translation applies to none.
// The basis is reported separately because a moved translation puts the unit
// back at its presence baseline, while a moved source says the target no longer
// translates anything the project has.
//
// The basis of a write decides nothing, so `applies` is false for it. Its
// target half is read more strictly than a decision's. Where the translation
// was rewritten outside kapi since, nothing says what the new wording was made
// from, so the pairing grades unknown and the loop leaves that edit where it is.
func (d *reviewedDocument) grade(b *model.Block) (e reviewedEntry, basis basisVerdict, applies bool) {
	e, ok := d.lookup(b)
	if !ok {
		return reviewedEntry{}, basisNone, false
	}
	blesses := e.blessesTarget(d.reading(b))
	if !e.decided && !blesses {
		return reviewedEntry{}, basisUnknown, false
	}
	basis = e.gradeBasis(d.reading(b))
	if !blesses || e.approvesUnknown() {
		return e, basis, false // the decision is not known to be about this translation
	}
	return e, basis, e.decided && basis != basisStale
}

// gradeBasis grades the source the record was made against with the block's
// source as it stands. Where the record names a revision (the one a
// translation's derivation names), it compares under any key a read of the
// document gives the source (state.Reading.HoldsBasis). A record made before
// revisions is compared by hash.
func (e reviewedEntry) gradeBasis(r state.Reading) basisVerdict {
	if e.basis != "" {
		if r.HoldsBasis(e.basis) {
			return basisCurrent
		}
		return basisStale
	}
	switch {
	case e.contentHash == "":
		return basisUnknown
	case e.contentHash != r.ContentHash:
		return basisStale
	default:
		return basisCurrent
	}
}

// entryFor returns a block's applicable review DECISION, or ok=false when none
// applies. A basis the loop recorded is not one.
func (d *reviewedDocument) entryFor(b *model.Block) (reviewedEntry, bool) {
	e, _, applies := d.grade(b)
	if !applies {
		return reviewedEntry{}, false
	}
	return e, true
}

// basisFor grades the basis recorded for the block's translation, a decision's
// or the loop's own, against the block's current source.
func (d *reviewedDocument) basisFor(b *model.Block) basisVerdict {
	_, basis, _ := d.grade(b)
	return basis
}

// outdated reports whether the block's translation, as it reads, was made or
// decided on for a source that has changed since. A translation written after
// the change is not outdated, although the unit's decision still is: the unit
// then waits for a person to look at the new one. The write is compared as well,
// because a rejection keeps the basis of the approval before it, which was of
// another translation.
func (d *reviewedDocument) outdated(b *model.Block) bool {
	read := d.reading(b)
	e, basis, _ := d.grade(b)
	if basis != basisStale || !e.blessesTarget(read) {
		return false
	}
	return !d.translatedAgain(b)
}

// translatedAgain reports whether the block's translation, as it reads, is on
// record as made from the source the block has now.
func (d *reviewedDocument) translatedAgain(b *model.Block) bool {
	read := d.reading(b)
	w, wrote := d.recordedWrite(b)
	return wrote && w.blessesTarget(read) && w.gradeBasis(read) == basisCurrent
}

// leftForPerson reports whether the block's translation is outdated and somebody
// wrote it: a person, an agent, or an edit outside kapi (isEdit). A run and a
// merge keep the wording, and a person brings it up to date or asks for a new
// draft. An approval of the wording makes no difference. A rejection does: the
// reviewer asked for another wording. An approved wording that no change on
// record left was typed into the file, and the next read records it.
func (d *reviewedDocument) leftForPerson(b *model.Block) bool {
	if !d.outdated(b) {
		return false
	}
	e, _, _ := d.grade(b)
	if e.decided && e.status == model.TargetStatusDraft {
		return false
	}
	if e.byHand {
		return true
	}
	edited, recorded := d.somebodyWrote(b)
	return edited || !recorded
}

// owed reports whether a run makes a new translation for the block in place of
// the one it has: a reviewer rejected that one, or it is outdated and nobody
// wrote it (leftForPerson).
func (d *reviewedDocument) owed(b *model.Block) bool {
	if d.outdated(b) {
		return !d.leftForPerson(b)
	}
	e, _, applies := d.grade(b)
	return applies && e.status == model.TargetStatusDraft
}

// statusFor returns a block's recorded review state, or ok=false when none
// applies (no decision, or a stale one).
func (d *reviewedDocument) statusFor(b *model.Block) (model.TargetStatus, bool) {
	e, ok := d.entryFor(b)
	return e.status, ok
}

// decided reports whether a block carries an applicable review decision:
// approved or rejected. The review queue drops decided units: an approved unit
// is done, a rejected one is back in the work queue, and a unit whose pairing
// has moved is back in the queue too.
func (d *reviewedDocument) decided(b *model.Block) bool {
	_, ok := d.statusFor(b)
	return ok
}

// approvesTarget reports whether a graded decision is an APPROVAL that still
// holds: established, with both halves of the pairing it blessed
// still on disk (which is what `applies` from grade already says).
//
// A rejection is a decision too, and `decided` counts it; it is not an
// endorsement of the translation on disk, so a reader asking "did a person say
// this wording is right?" has to ask separately. It takes the graded entry
// rather than the block so a caller that already graded it does not look the
// same unit up twice.
func approvesTarget(e reviewedEntry, applies bool) bool {
	return applies && (e.status == model.TargetStatusEstablished)
}

// unitReading is everything one unit's record says to the coverage tally: the
// rung it counts at, how it reached that rung, how its basis grades against the
// source in front of the reader, and what it is waiting for.
type unitReading struct {
	// state is the ladder rung the unit is tallied at.
	state string
	// basis is how the recorded basis grades against the current source.
	basis basisVerdict
	// forPerson answers what a stale unit is waiting on. It is false while the
	// record still describes the translation on disk, so the loop owes it a
	// draft. It is true once something has replaced that translation, so a person
	// has to look at what replaced it, and where somebody wrote the translation
	// (leftForPerson). Meaningful only alongside basisStale.
	forPerson bool
	// redrafted marks a stale unit whose translation was made from the source the
	// project holds now (translatedAgain). Only the decision is of an earlier
	// source, and a review is all the unit waits for.
	redrafted bool
	// byHand marks a stale unit with a translation that somebody made outside kapi
	// (reviewedDocument.madeByHand).
	byHand bool
	// decision is the decision recorded on the unit, applicable or not. It is not
	// set where the record is a write nobody decided on.
	decision model.TargetStatus
	// rejectedOwed marks a unit a reviewer turned down whose translation is
	// still the one they turned down. The loop owes it a draft, and no grading
	// of the basis can say so: rejecting a translation of the source the
	// project holds moves neither hash, so the record reads exactly like a
	// settled one (#2564).
	rejectedOwed bool
}

// apply moves a `translated` unit to its recorded decision rung (up to
// established for an approval, down to draft for a rejection) when the block
// has an applicable decision; otherwise the base state stands.
//
// A unit with no target at all grades basisNone whatever the store holds: there
// is no pairing for a record to have been made against, so there is nothing a
// source edit could invalidate, and reading one would promote an untranslated
// unit.
func (d *reviewedDocument) apply(base string, b *model.Block) unitReading {
	if base == "" {
		return unitReading{state: base, basis: basisNone}
	}
	e, basis, applies := d.grade(b)
	out := unitReading{
		state:     base,
		basis:     basis,
		forPerson: basis == basisStale && (!e.blessesTarget(d.reading(b)) || d.leftForPerson(b)),
	}
	if basis == basisStale && d.translatedAgain(b) {
		out.forPerson, out.redrafted = true, true
	}
	out.byHand = basis == basisStale && e.byHand
	if e.decided {
		out.decision = e.status
	}
	if !applies {
		return out
	}
	// An applicable decision judges the translation on disk against the source
	// the project holds, so a rejection among them is a person refusing wording
	// that is still there.
	out.rejectedOwed = e.status == model.TargetStatusDraft
	if base == string(model.TargetStatusTranslated) {
		out.state = string(e.status)
	}
	return out
}

// aiReviewFor returns a block's fresh AI pre-review annotation, or ok=false
// when none was recorded or the translation changed since.
func (d *reviewedDocument) aiReviewFor(b *model.Block) (aiReviewEntry, bool) {
	unit, recorded := d.decisions.Recorded(blockKey(b))
	if !recorded {
		return aiReviewEntry{}, false
	}
	e, ok := d.index.aiReviews[reviewUnitKey(d.scope, unit, d.locale)]
	if !ok {
		return aiReviewEntry{}, false
	}
	if !e.review.Fresh(d.reading(b)) {
		return aiReviewEntry{}, false
	}
	return e, true
}

// loadReviewedCorrections builds the reviewedIndex from the project state store.
// An absent store yields an empty index (nothing decided yet) and no error, so
// status stays informational.
func (a *App) loadReviewedCorrections(ctx context.Context, proj *project.KapiProject, root string) (reviewedIndex, error) {
	idx := newReviewedIndex(nil, model.LocaleID(a.SourceLocale()))
	if root == "" {
		return idx, nil
	}
	idx.loop = a.newLoopWrites(ctx, root)
	st, err := a.OpenProjectState(ctx, root)
	if errors.Is(err, errNoProjectStore) {
		// A read that creates no store finds no decision in a project with none.
		return idx, nil
	}
	if err != nil {
		return idx, err
	}

	all, err := st.All(ctx)
	if err != nil {
		return idx, err
	}
	for _, u := range all {
		idx.put(u, u.Scope)
	}
	// A record filed under another spelling of its scope answers by the key a
	// reader asks with, where that key holds none for the unit.
	for _, u := range all {
		for _, alias := range scopeAliases(u.Scope) {
			idx.put(u, alias)
		}
	}
	return idx, nil
}

// reviewedDocumentAt is reviewedIndex.document for one document, from the
// records of that document alone. scope is the document's key, and address its
// path in the project, under which a record from before the key is filed.
func (a *App) reviewedDocumentAt(ctx context.Context, root string, st *state.WorkStore, scope, address string, blocks []*model.Block, locale string) (*reviewedDocument, error) {
	idx := newReviewedIndex(a.newLoopWrites(ctx, root), model.LocaleID(a.SourceLocale()))
	scopes := []string{scope}
	if address != scope {
		scopes = append(scopes, address)
	}
	for _, s := range scopes {
		held, err := st.Priors(ctx, s)
		if err != nil {
			return nil, err
		}
		for _, u := range held {
			idx.put(u, scope)
		}
	}
	return idx.document(scope, blocks, locale), nil
}

// newReviewedIndex is an index with no records.
func newReviewedIndex(loop *loopWrites, source model.LocaleID) reviewedIndex {
	return reviewedIndex{
		byUnit: map[reviewUnit]reviewedEntry{}, aiReviews: map[reviewUnit]aiReviewEntry{},
		records: map[reviewDocument][]state.UnitState{}, loop: loop, source: source,
	}
}

// decisionEntry is the entry u grades its unit by, where u is an approval or a
// rejection. The ledger holds decisions only; an undecided translation is
// graded by the flow's last write to it, from the block history (lookup). A
// source approval or an agent's pre-review answers no question the index is
// asked.
func decisionEntry(u state.UnitState) (reviewedEntry, bool) {
	switch u.Status {
	case model.TargetStatusEstablished, model.TargetStatusDraft:
		return reviewedEntry{
			status: u.Status, targetHash: u.TargetHash, revision: u.Revision,
			contentHash: u.ContentHash, basis: u.Basis, by: u.Decision.By, decided: true,
			governing: u.GoverningContext(), at: u.DecidedAt(),
		}, true
	}
	return reviewedEntry{}, false
}

// undecidedRecord reports whether a ledger record carries no verdict on its
// translation: an agent's pre-review on a unit nobody has decided.
func undecidedRecord(u state.UnitState) bool {
	return u.Status != model.TargetStatusEstablished && u.Status != model.TargetStatusDraft && u.Decision.ReviewState == ""
}

// put files a record under scope: its decision unless the unit has one there,
// and its pre-review unless the unit has one there. The unit's record in
// records is the decided one where either is.
func (r reviewedIndex) put(u state.UnitState, scope string) {
	key := reviewUnitKey(scope, u.Unit, string(u.Variant.Locale))
	_, hasDecision := r.byUnit[key]
	_, hasReview := r.aiReviews[key]
	e, decided := decisionEntry(u)
	decided = decided && !hasDecision
	if decided {
		r.byUnit[key] = e
	}
	if u.AIReview != nil && !hasReview {
		r.aiReviews[key] = aiReviewEntry{score: u.AIReview.Score, model: u.AIReview.Model, review: u.AIReview}
	}
	doc := reviewDocument{scope, key.locale}
	switch {
	case hasDecision || hasReview:
		if decided {
			i := slices.IndexFunc(r.records[doc], func(held state.UnitState) bool { return held.Unit == u.Unit })
			r.records[doc][i] = u
		}
	case decided || u.AIReview != nil:
		r.records[doc] = append(r.records[doc], u)
	}
}

// scopeAliases returns the other spellings of one recorded scope.
//
// A record acquires a document's ADDRESS rather than its key whenever it is
// written before the project has resolved identity, and AdoptDocuments sweeps
// those onto the key at the next extraction. A reader always asks by the key
// (DocumentIndex.Scope), so until that sweep runs a record filed under an
// address answers nothing, which is every record a project committed before it
// had a store, read on a checkout that has extracted nothing.
func scopeAliases(scope string) []string {
	if scope == "" || reconcile.IsDocumentKey(scope) {
		return nil
	}
	return []string{reconcile.DocumentKeyFor(scope)}
}

// ComputeShipCoverage rolls up per-locale coverage over the verify units and
// evaluates each locale against its resolved ship gate. Gate rules resolve
// against (collection, locale); content outside a named collection has an
// empty collection.
//
// Unit states come from working-tree reads and feed the shared coverage
// engine (convergence.CoverageTally) that the desktop's block-store path also
// uses, so both report the same numbers.
//
// The decisions loaded from the project state store upgrade a unit from the
// `translated` presence baseline to its decided rung.
//
// `excl` (optional, nil = off) is the check-findings set (#1078 G4): units that
// are produced but fail the project's bound checks. Such a unit is counted at
// its true rung and recorded as a failing check, which withholds the scope's
// ship verdict. The percentage stays a fact about the content. Every surface
// that publishes a verdict supplies excl (#2024).
func (a *App) ComputeShipCoverage(ctx context.Context, proj *project.KapiProject, root string, units []VerifyUnit, excl *CheckExclusions) ([]LocaleCoverage, error) {
	return a.shipCoverage(ctx, proj, root, units, excl, nil)
}

// shipCoverage is ComputeShipCoverage for a check over the project's declared
// content: a unit whose source no installed reader opens is left out of the
// tally and recorded in unread. With unread nil such a unit fails the rollup.
func (a *App) shipCoverage(ctx context.Context, proj *project.KapiProject, root string, units []VerifyUnit, excl *CheckExclusions, unread *UnreadSet) ([]LocaleCoverage, error) {
	rs, err := proj.BuildShipGates()
	if err != nil {
		return nil, err
	}
	vs, err := proj.BuildEstablishedGates()
	if err != nil {
		return nil, err
	}
	tally, err := a.coverageTally(ctx, proj, root, units, excl, unread)
	if err != nil {
		return nil, err
	}
	rows := tally.RollupGates(rs, vs)
	// Governance is known only where the checks ran: a caller that passed no
	// exclusions did not resolve the terms, so it names nothing as ungoverned. A
	// scope is governed when terms govern any of its units.
	if excl != nil {
		governed := map[convergence.Scope]bool{}
		for _, u := range units {
			if excl.termsGovern(u) {
				governed[convergence.Scope{Collection: u.Collection, Locale: u.Locale}] = true
			}
		}
		for i := range rows {
			if !governed[convergence.Scope{Collection: rows[i].Collection, Locale: rows[i].Locale}] {
				rows[i].NotGoverned = []string{"terms"}
			}
		}
	}
	return rows, nil
}

// ProjectCoverageTally derives the coverage tally from working-tree reads: the
// per-(collection, locale) unit states behind everything `kapi status` prints.
//
// ComputeShipCoverage is this plus the gate rollup. A surface that needs
// ABSOLUTE counts (how many units of this collection are translated into this
// locale) cannot recover them from the rolled-up rows, which carry
// percentages. It reads them here, so every surface counts the same units.
func (a *App) ProjectCoverageTally(ctx context.Context, proj *project.KapiProject, root string, units []VerifyUnit, excl *CheckExclusions) (*convergence.CoverageTally, error) {
	return a.coverageTally(ctx, proj, root, units, excl, nil)
}

// coverageTally is ProjectCoverageTally, skipping and recording in unread each
// unit whose source no installed reader opens. With unread nil such a unit
// fails the tally.
func (a *App) coverageTally(ctx context.Context, proj *project.KapiProject, root string, units []VerifyUnit, excl *CheckExclusions, unread *UnreadSet) (*convergence.CoverageTally, error) {
	reviewed, err := a.loadReviewedCorrections(ctx, proj, root)
	if err != nil {
		return nil, err
	}

	tally := convergence.NewCoverageTally()
	docs := a.documentIndexOrEmpty(ctx, root)
	rf := a.newReviewFeedbackIndex(proj, root)
	// A plan creates no store. A checkout without one has no terms and no record
	// to read, and there the original text counts as a translation.
	var identical *identicalTargetRule
	if !existingStoresOnly(ctx) || projectStoreExists(root) {
		identical = &identicalTargetRule{terms: a.newUnitTermRulesIn(ctx, proj, root), reviewed: reviewed, root: root, docs: docs}
	}

	for _, u := range units {
		AdvanceProgress(ctx)
		s := convergence.Scope{Collection: u.Collection, Locale: u.Locale}
		scope := docs.Scope(root, u.SourcePath)
		feedback, ferr := rf.forInputs(ctx, u.Locale, []string{u.SourcePath})
		if ferr != nil {
			return nil, ferr
		}
		feedbackRel := blockstore.SourceNamespace(root, u.SourcePath)
		blocks, missing, over, berr := a.bilingualFile(ctx, u)
		if berr != nil {
			if !errors.Is(berr, errTargetUnreadable) {
				if unread.skipUnit(nil, berr, root, u) {
					continue
				}
				return nil, berr
			}
			// The target exists but its format can't be read back (a compiled
			// .mo catalog, say). Per-unit measurement is impossible, so count by
			// file-presence: the materialized target stands in for its source
			// units as `translated`.
			srcs, serr := a.readSource(ctx, u)
			if serr != nil {
				return nil, serr
			}
			for _, b := range srcs {
				if b.AsksForTranslation() {
					tally.Add(s, string(model.TargetStatusTranslated))
					// The terminology check reads the target, and this one cannot be
					// read. Where terms govern the unit it has no terminology result,
					// and that withholds the verdict.
					if excl.termsGovern(u) {
						tally.NoteTermsNotChecked(s)
					}
				}
			}
			continue
		}
		if missing {
			// No target file yet, so every translatable source unit is untranslated.
			srcs, serr := a.readSource(ctx, u)
			if unread.skipUnit(nil, serr, root, u) {
				continue
			}
			if serr != nil {
				return nil, serr
			}
			for _, b := range srcs {
				if b.AsksForTranslation() {
					tally.Add(s, "")
				}
			}
			continue
		}
		if over.Outdated {
			tally.NoteOutdatedFile(s)
		}
		if len(over.Guessed) > 0 {
			tally.NoteUnpairedFile(s, u.DisplayPath)
		}
		recorded := reviewed.document(scope, blocks, u.Locale)
		recorded.guessed = over.Guessed
		original := identical.document(u.SourcePath, blocks, u.Locale)
		original.recorded = recorded
		for _, b := range blocks {
			if !b.Translatable {
				continue
			}
			// A unit failing the project's bound checks is recorded as such and
			// then tallied at the rung it actually holds. The finding withholds
			// the scope's verdict (convergence.RollupGates) rather than rewriting
			// what the unit is: a reviewed translation that drops a placeholder is
			// a reviewed translation with a defect, and reporting it as a draft
			// erased a person's decision from the display on the one surface that
			// ran the checks.
			if excl.excluded(u.SourcePath, b, u.Locale) {
				tally.NoteFailingCheck(s)
			}
			if !b.AsksForTranslation() {
				// An empty original is no work for anybody. A translation
				// written for it is checked all the same, above.
				continue
			}
			base := unitState(b, u.Locale)
			// A file that holds its own translations leaves a missing one out, so
			// the original text there is what somebody wrote.
			if base == string(model.TargetStatusTranslated) && !samePath(u.SourcePath, u.TargetPath) &&
				original.holdsOriginal(b, model.LocaleID(a.SourceLocale())) {
				base = ""
			}
			read := recorded.apply(base, b)
			// The basis: a decision blessed a specific source, and if that
			// source has been rewritten the translation under it renders a
			// sentence the project no longer has. Derived on every read; the
			// decision itself is history and is never rewritten.
			switch {
			case read.byHand:
				tally.NoteOriginalChanged(s)
			case read.basis == basisStale:
				if read.redrafted {
					tally.AddRedrafted(s)
				} else {
					tally.AddStale(s, read.forPerson)
				}
				if read.decision != "" {
					tally.NoteStaleDecision(s, displaySource(root, u.SourcePath), read.decision == model.TargetStatusEstablished)
				}
				continue
			case read.basis == basisUnknown:
				tally.NoteUnknownBasis(s)
			}
			// A reviewer turned this wording down and nothing has replaced it.
			// The unit is the loop's work, on a source the grading above reads
			// as settled, so it is counted where a reader can act on it.
			if read.rejectedOwed {
				if feedback[tool.FeedbackUnitKey(feedbackRel, blockKey(b))].Held {
					tally.NoteRejectedLeftForPerson(s)
				} else {
					tally.NoteRejectedAwaitingDraft(s)
				}
			}
			tally.Add(s, read.state)
		}
	}

	return tally, nil
}

// warnUnreadableFormats tells a human what the rollup could not open. The JSON
// output carries the same names under source.unreadable; this is the line a
// person reading the terminal sees, because a coverage table that silently
// omitted a collection looks exactly like one where that collection is fine.
func (a *App) warnUnreadableFormats(cmd Command, unreadable []string) {
	if a.Quiet {
		return
	}
	for _, f := range unreadable {
		fmt.Fprintf(cmd.ErrOrStderr(),
			"warning: no reader for format %q, so content declaring it was not measured; "+
				"%s\n", f, formatInstallClause(a.discoveredPlugins(), f))
	}
}

// sortedFormatSet renders a set of format names as a stable, sorted slice. A
// name is empty when the recipe left the format to extension detection, which
// never reaches a plugin format. Say so rather than printing "".
func sortedFormatSet(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for f := range set {
		if f == "" {
			f = "(detected by extension)"
		}
		out = append(out, f)
	}
	slices.Sort(out)
	return out
}
