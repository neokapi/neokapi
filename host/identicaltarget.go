package host

import (
	"context"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	coretools "github.com/neokapi/neokapi/core/tools"
)

// identicalTargetRule is the one definition of when a target identical to its
// source is a settled outcome rather than a unit nobody translated. Every
// surface that reports such a unit asks it, so they give one answer: the checks
// gate of `kapi check`, computeLoopCheckExclusions during `kapi up`, and the
// findings Review shows (DocumentChecks).
//
// Either of two things settles it:
//
//   - The project's terms keep the string unchanged (profile.ProtectedTerms), such as a
//     product name.
//   - The project's record approves the unit in this locale, with both halves of
//     the pairing still on disk. A person read the exact pairing. A rejection
//     settles nothing, and neither does an approval of another translation or
//     another source (approvesTarget).
//
// Only target-same-as-source is suppressed. A dropped placeholder on an approved
// unit is still a defect.
type identicalTargetRule struct {
	// terms resolves the term rules governing a unit at its point, from which
	// the do-not-translate half reads the strings kept unchanged there; nil
	// disables that half.
	terms    *unitTermRules
	reviewed reviewedIndex
	// root is the project root the rule resolves a unit's source path against,
	// so it asks the index for the decision made in that document.
	root string
	// docs turns that path into the document's durable key, so a file that was
	// renamed since the decision still answers for it.
	docs DocumentIndex
}

// newIdenticalTargetRule builds the rule from the project's terms and its
// committed decisions.
//
// The decisions are read only from a store that already exists. A gate is a
// read, and opening the project store creates it. A project with no store has
// recorded no decision, which is the empty index it gets.
func (a *App) newIdenticalTargetRule(ctx context.Context, cmd Command, proj *project.KapiProject, root string) (*identicalTargetRule, error) {
	r := &identicalTargetRule{
		terms: a.newUnitTermRules(cmd, proj, root),
		root:  root,
		docs:  a.documentIndexOrEmpty(ctx, root),
	}
	if !projectStoreExists(root) {
		return r, nil
	}
	// The store is there, so a failure to read it is a fault. Swallowing it
	// would drop every approval and report approved wording as untranslated.
	idx, err := a.loadReviewedCorrections(ctx, proj, root)
	if err != nil {
		return nil, fmt.Errorf("read the project's decisions for the checks gate: %w", err)
	}
	r.reviewed = idx
	return r, nil
}

// identicalTargets is the rule for one document in one language.
type identicalTargets struct {
	rule       *identicalTargetRule
	sourcePath string
	blocks     []*model.Block
	locale     string
	// recorded is the project's record of the document, read when the first
	// finding asks for it.
	recorded *reviewedDocument
}

// document is the rule for the document sourcePath names, as blocks hold it
// with its translation into locale.
func (r *identicalTargetRule) document(sourcePath string, blocks []*model.Block, locale string) *identicalTargets {
	return &identicalTargets{rule: r, sourcePath: sourcePath, blocks: blocks, locale: locale}
}

// settles reports whether the project's own record answers the identity for this
// block.
func (d *identicalTargets) settles(b *model.Block) bool {
	r := d.rule
	if r == nil {
		return false
	}
	if slices.Contains(r.protected(d.sourcePath, d.locale), b.SourceText()) {
		return true
	}
	e, _, applies := d.record().grade(b)
	return approvesTarget(e, applies)
}

// record is the project's record of the document.
func (d *identicalTargets) record() *reviewedDocument {
	if d.recorded == nil {
		r := d.rule
		d.recorded = r.reviewed.document(r.docs.Scope(r.root, d.sourcePath), d.blocks, d.locale)
	}
	return d.recorded
}

// holdsOriginal reports whether the block's translation is the original text
// that a written file holds where there is no translation (`kapi up
// --recycle-only`, `kapi merge`): the present one, or an earlier one that the
// project has on record (reviewedDocument.copiesOriginal). Coverage counts such a
// unit as untranslated.
//
// The same text counts as a translation when the project's terms keep it, when
// a decision or the write of a translation is recorded for it, and in a variety
// of the source language, which keeps most of its texts. With a nil rule every
// such text counts as a translation.
func (d *identicalTargets) holdsOriginal(b *model.Block, source model.LocaleID) bool {
	target := model.LocaleID(d.locale)
	if d.rule == nil || sameBaseLanguage(source, target) ||
		(!coretools.TargetKeepsSource(b.SourceRuns(), b.TargetRuns(target)) && !d.record().copiesOriginal(b)) {
		return false
	}
	if e, ok := d.record().lookup(b); ok && !e.unmade && e.blessesTarget(d.record().reading(b)) {
		return false
	}
	return !d.settles(b)
}

// sameBaseLanguage reports whether two locales are varieties of one language,
// as en and en-GB are.
func sameBaseLanguage(a, b model.LocaleID) bool {
	x, y := locale.Fallbacks(a), locale.Fallbacks(b)
	return len(x) > 0 && len(y) > 0 && x[len(x)-1] == y[len(y)-1]
}

// suppresses reports whether a check finding is answered by the project's record,
// and so is not a defect to report or to gate on.
func (d *identicalTargets) suppresses(f check.Finding, b *model.Block) bool {
	return f.Category == coretools.TargetSameAsSourceCategory && d.settles(b)
}

// protected returns the source texts the terms bound where sourcePath sits keep
// unchanged in a locale. A resolution error leaves the rule with nothing to
// suppress.
func (r *identicalTargetRule) protected(sourcePath, locale string) []string {
	if r.terms == nil {
		return nil
	}
	rules, err := r.terms.forUnit(VerifyUnit{SourcePath: sourcePath, Locale: locale})
	if err != nil {
		return nil
	}
	return profile.ProtectedTerms(rules)
}
