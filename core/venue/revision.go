package venue

import (
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/model"
)

// SourceRevision is the revision of b's source as a venue holds it and grades
// a decision's basis against: the source's runs under the project's source
// language, source. It depends on those runs and that language alone. The
// language the block's reader declared plays no part, and neither do the
// translations the block holds, so two writes of one source give one revision
// whichever of its translations each carries.
//
// A checkout takes the revision of the same content under whichever key its
// reader filed the source by: the project's language for a project read, the
// language a format declares for the change service, or no language. It
// accepts any of them as current (model.Block.SourceRevisions), and the
// venue's revision is always among them. A push sends a basis as the venue
// takes it (Basis), so a checkout's record and the venue's revision are one
// value for one content, inline codes included.
func SourceRevision(b *model.Block, source model.LocaleID) string {
	if b == nil {
		return ""
	}
	return model.RunsRevision(model.Variant(source), b.SourceRuns())
}

// Basis is a basis a checkout recorded, as a venue holding b grades it: when
// basis is a revision of b's source under any key a reader of the document
// takes one under (model.Block.SourceRevisions), it is the venue's revision
// of that source (SourceRevision). Any other basis names another source, and
// is returned as it is: it reads stale on the venue as it does on the
// checkout. An empty basis stays empty.
func Basis(b *model.Block, source model.LocaleID, basis string) string {
	if b == nil || basis == "" {
		return basis
	}
	if slices.Contains(b.SourceRevisions(source), basis) {
		return SourceRevision(b, source)
	}
	return basis
}

// BasisStale reports whether a record made against basis was made against a
// source other than the one a block holds at sourceRevision: basis names a
// revision, and not that one. A record that names no basis was made against no
// known source, and is not stale.
func BasisStale(basis, sourceRevision string) bool {
	return basis != "" && basis != sourceRevision
}

// TranslationStale reports whether the translation k of b, a block as a venue
// holds it with its source at sourceRevision, was made from a source that has
// changed since: by the source the translation records it was made from, else
// by the one its decision d names. One that neither describes is not stale.
//
// d is the latest decision on the translation, or the zero record. It counts
// only for the wording it names, so one on an earlier wording says nothing
// about the one somebody wrote since.
//
// An approval of the wording for the source as it is now holds, whatever the
// wording was made from. d says so, and so does the translation's status: a
// venue lowers an established translation when its source changes.
//
// By this rule the server shows a translation as stale and leaves it out of a
// delivery, and a pull holds one back.
func TranslationStale(b *model.Block, k model.EditionKey, d UnitDecision, sourceRevision string) bool {
	if b == nil || k.IsZero() || b.IsSourceEdition(k) {
		return false
	}
	e, ok := b.Edition(k)
	if !ok {
		return false
	}
	if d.Revision != model.RunsRevision(k, e.Runs) {
		d = UnitDecision{}
	}
	if e.Derived == nil || e.Derived.Rev == "" {
		return BasisStale(d.Basis, sourceRevision)
	}
	if e.Derived.Rev == sourceRevision {
		// Made from the source as it is now. The record of a push names that
		// source under no language, and b does not say which one its revision
		// is taken under.
		return false
	}
	approved := model.TargetStatus(e.Status).Rank() >= model.TargetStatusEstablished.Rank() ||
		d.ReviewState == ReviewStateApproved && d.Basis != "" && !BasisStale(d.Basis, sourceRevision)
	return !approved && b.BasisStanding(*e.Derived) == model.StandingStale
}

// RejectsWording reports whether d, the latest decision on a translation, is a
// rejection of runs, the wording the translation k has now. A rejection of
// another wording says nothing about this one. It holds until somebody decides
// again or writes the translation again, also where the project makes no new
// draft.
//
// The server shows a translation as rejected and leaves it out of a delivery
// by this rule, and a pull holds one back by it.
func RejectsWording(d UnitDecision, k model.EditionKey, runs []model.Run) bool {
	return d.ReviewState == ReviewStateRejected && d.Revision == model.RunsRevision(k, runs)
}

// RecordHash is the transfer hash of b: its content and context hashes, the
// revision of its source under the project's source language, its layout hash
// and whether it is translatable, folded by model.ComputeRecordHash. A push
// sends a block whose record hash the venue does not hold, so a change to an
// inline code or to a colour alone is transferred as a change to the wording
// is. A venue folds the same values from what it stores.
func RecordHash(b *model.Block, source model.LocaleID) string {
	id := model.ComputeIdentity(b)
	return model.ComputeRecordHash(id.ContentHash, id.ContextHash, SourceRevision(b, source), model.ComputeLayoutHash(b), b.Translatable)
}

// SourceLanguageMismatch reports why a push that takes source revisions under
// pushed cannot land on a project written in project, or "" when the two name
// one language. A venue stamps each source revision under its project's
// language and grades every basis by equality with it, so a push under another
// language would read every decision stale and send every block again on each
// push.
func SourceLanguageMismatch(pushed, project model.LocaleID) string {
	if pushed.IsEmpty() || project.IsEmpty() ||
		model.NormalizeLocale(pushed) == model.NormalizeLocale(project) {
		return ""
	}
	return fmt.Sprintf("the source language in kapi.yaml is %s, and the project on the server is written in %s; "+
		"set defaults.source_language to %s in kapi.yaml, or push to a project whose source language is %s",
		pushed, project, project, pushed)
}
