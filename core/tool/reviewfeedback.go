package tool

import (
	"context"
	"errors"
	"strings"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
)

// ReviewFeedbackKey is the configuration key a drafting tool and a recycle
// step take review feedback under, as a ReviewFeedbackGrant. A host builds it
// from its own record of decisions, on every route. A recipe never supplies
// it: TakeReviewFeedback refuses a value of any other type.
const ReviewFeedbackKey = "review_feedback"

// ErrReviewFeedbackFromConfig is the refusal of review feedback written into
// a step's configuration rather than granted by a host.
var ErrReviewFeedbackFromConfig = errors.New("review_feedback comes from the project's review decisions, and kapi.yaml or a step configuration cannot set it")

// ReviewFeedbackGrant is what a host hands a step under ReviewFeedbackKey.
type ReviewFeedbackGrant struct {
	Units ReviewFeedback
	// Approved holds, by FeedbackUnitKey, the translation of each unit that
	// its file holds and a person approved for the source the unit has now. A
	// recycle step fills it as it is, before it asks the content memory: the
	// memory keeps one answer for a source text, and two files may have
	// approved different ones.
	Approved map[string][]model.Run
	// Edited holds, by FeedbackUnitKey, the translation of each further unit
	// that its file has from an edit made for the source the unit has now, by a
	// person, by an agent or outside kapi. A recycle step fills it as it fills
	// an approved one.
	Edited map[string][]model.Run
	// Found has, by FeedbackUnitKey, the translation of each further unit that
	// somebody made outside kapi for the source the unit has now, and that was in
	// its file when kapi first read it. Nobody approved it, so a recycle step
	// fills it unless the content memory has another one for the same source that
	// somebody approved (InFiles).
	Found map[string][]model.Run
	// InFiles has the pairs of a source and its translation that the files of the
	// run have, by FilePairKey. The value is set for a pair that somebody
	// approved.
	InFiles map[string]bool
	// Owed has, by FeedbackUnitKey, the translation of each unit that needs a
	// new one although the file the run reads has one: the original of the unit
	// changed after it was made, or a reviewer rejected it. A host sets it for a
	// file with its translations beside the original. It takes the translation
	// from the unit before the first step, and puts it back when no step made
	// another.
	Owed map[string]model.Edition
	// Written has, by FeedbackUnitKey, the translation of each unit that somebody
	// wrote, and whose original changed afterwards. It waits for a person
	// (LeaveForPerson). A step that is not handed the grant can write another
	// translation, and the host then puts this one back.
	Written map[string]model.Edition
	// Repeated is told the Repeat name of each unit whose draft still
	// repeated a rejected one after the retry. The draft is not kept, and
	// the unit stays owed. Nil when the host does not count repeats.
	Repeated func(repeat string)
	// Redraft names the one unit (FeedbackUnitKey) a person asked to have
	// drafted again. While it is set, a drafting step drafts that unit afresh,
	// whatever target it holds or the block store keeps for it, and calls no
	// provider for any other unit: those keep what a recycle step or the
	// block store gives them. Empty for an ordinary run.
	Redraft string
}

// Redrafts reports whether unit, in the file the call's context names
// (blockstore.SourceRel), is the unit the grant asks to have drafted again.
func (g ReviewFeedbackGrant) Redrafts(ctx context.Context, unit string) bool {
	return g.Redraft != "" && g.Redraft == FeedbackUnitKey(blockstore.SourceRel(ctx), unit)
}

// ApprovedFor returns the approved translation of unit in the file the call's
// context names (blockstore.SourceRel), nil when it has none.
func (g ReviewFeedbackGrant) ApprovedFor(ctx context.Context, unit string) []model.Run {
	if len(g.Approved) == 0 {
		return nil
	}
	return g.Approved[FeedbackUnitKey(blockstore.SourceRel(ctx), unit)]
}

// EditedFor returns the edited translation of unit (Edited) in the file the
// call's context names (blockstore.SourceRel), nil when it has none.
func (g ReviewFeedbackGrant) EditedFor(ctx context.Context, unit string) []model.Run {
	if len(g.Edited) == 0 {
		return nil
	}
	return g.Edited[FeedbackUnitKey(blockstore.SourceRel(ctx), unit)]
}

// FoundFor returns the translation of unit that somebody made outside kapi
// (Found), in the file the call's context names (blockstore.SourceRel). It is nil
// when there is none.
func (g ReviewFeedbackGrant) FoundFor(ctx context.Context, unit string) []model.Run {
	if len(g.Found) == 0 {
		return nil
	}
	return g.Found[FeedbackUnitKey(blockstore.SourceRel(ctx), unit)]
}

// FilePairKey is the key of a source and its translation in InFiles, by their
// texts.
func FilePairKey(source, translation []model.Run) string {
	return partjoin.NUL(strings.TrimSpace(model.RunsText(source)), strings.TrimSpace(model.RunsText(translation)))
}

// KeepsTranslation reports whether a drafting step leaves unit with the
// translation it has: any translation under skip_matched, and in every flow one
// that a person approved or somebody made (Approved, Edited, Found). A unit that
// somebody asked to have drafted again gets a new one.
func (g ReviewFeedbackGrant) KeepsTranslation(ctx context.Context, unit string, skipMatched bool) bool {
	if g.Redrafts(ctx, unit) {
		return false
	}
	key := FeedbackUnitKey(blockstore.SourceRel(ctx), unit)
	return skipMatched || len(g.Approved[key]) > 0 || len(g.Edited[key]) > 0 || len(g.Found[key]) > 0
}

// OwedFor returns the translation of unit that a new one replaces (Owed), in
// the file the call's context names (blockstore.SourceRel). ok is false when
// the unit needs none.
func (g ReviewFeedbackGrant) OwedFor(ctx context.Context, unit string) (replaced model.Edition, ok bool) {
	if len(g.Owed) == 0 {
		return model.Edition{}, false
	}
	replaced, ok = g.Owed[FeedbackUnitKey(blockstore.SourceRel(ctx), unit)]
	return replaced, ok
}

// InPlaceOf is the stamp a drafting step stores with its translation of unit
// (blockstore.TargetOverlay.InPlaceOf): the one of the translation it replaces,
// and empty for a unit that has none to replace.
func (g ReviewFeedbackGrant) InPlaceOf(ctx context.Context, unit string) string {
	replaced, owed := g.OwedFor(ctx, unit)
	if !owed {
		return ""
	}
	return blockstore.TranslationStamp(replaced.Runs)
}

// CopiedFromFile reports whether stored is a copy of the translation of unit
// that needs a new one (blockstore.TargetOverlay.CopiedFrom).
func (g ReviewFeedbackGrant) CopiedFromFile(ctx context.Context, unit string, stored blockstore.TargetOverlay) bool {
	replaced, owed := g.OwedFor(ctx, unit)
	return owed && stored.CopiedFrom(replaced.Runs)
}

// LeavesUndrafted reports whether a drafting step calls no provider for unit,
// because the grant asks for another unit to be drafted again.
func (g ReviewFeedbackGrant) LeavesUndrafted(ctx context.Context, unit string) bool {
	return g.Redraft != "" && !g.Redrafts(ctx, unit)
}

// LeaveForPerson leaves unit (FeedbackUnitKey) with the translation that somebody
// wrote (Written, and UnitReviewFeedback.Held).
func (g *ReviewFeedbackGrant) LeaveForPerson(unit string, written model.Edition) {
	if g.Written == nil {
		g.Written = map[string]model.Edition{}
	}
	g.Written[unit] = written
	if g.Units == nil {
		g.Units = ReviewFeedback{}
	}
	fb := g.Units[unit]
	fb.Held = true
	g.Units[unit] = fb
}

// Rejected counts the units with a rejected draft.
func (f ReviewFeedback) Rejected() int {
	n := 0
	for _, fb := range f {
		if len(fb.Rejections) > 0 {
			n++
		}
	}
	return n
}

// TakeReviewFeedback removes the review feedback grant from config and
// returns it. A value of any other type came from a recipe, not a host, and
// is refused with ErrReviewFeedbackFromConfig.
func TakeReviewFeedback(config map[string]any) (ReviewFeedbackGrant, error) {
	v, ok := config[ReviewFeedbackKey]
	if !ok {
		return ReviewFeedbackGrant{}, nil
	}
	delete(config, ReviewFeedbackKey)
	g, ok := v.(ReviewFeedbackGrant)
	if !ok {
		return ReviewFeedbackGrant{}, ErrReviewFeedbackFromConfig
	}
	return g, nil
}

// ReportRepeated tells the host that the unit's draft repeated a rejected
// one.
func (g ReviewFeedbackGrant) ReportRepeated(fb UnitReviewFeedback) {
	if g.Repeated != nil && fb.Repeat != "" {
		g.Repeated(fb.Repeat)
	}
}

// MaxRejectionsSent is how many of a unit's latest rejections a prompt
// carries; older ones are dropped. MaxRejections is how many rejections of
// drafts of one source a unit takes before kapi stops drafting it and leaves
// it for a person.
const (
	MaxRejectionsSent = 3
	MaxRejections     = 3
)

// ReviewRejection is one rejection of an earlier draft of a unit: what was
// rejected and why. It names no reviewer.
type ReviewRejection struct {
	// Text is the rejected draft, when the host still holds its wording. A
	// rejection whose wording is gone still carries its reasons and note.
	Text string `json:"text,omitempty"`
	// TargetHash identifies the rejected draft, so the rejection is the same
	// fact whether or not its wording is still held.
	TargetHash string `json:"target_hash,omitempty"`
	// Reasons are the reviewer's reason codes (RejectionReasonPhrase renders
	// each as a person reads it).
	Reasons []string `json:"reasons,omitempty"`
	// Note is what the reviewer wrote.
	Note string `json:"note,omitempty"`
	// Check is what a check found wrong with the draft, as a person reads
	// it, when the host draws it again because it failed the checks rather
	// than because a reviewer turned it down. Such a rejection judges no
	// reviewed draft, so it stays out of FeedbackFingerprint.
	Check string `json:"check,omitempty"`
}

// UnitReviewFeedback is what a host says about one unit's earlier drafts.
type UnitReviewFeedback struct {
	// Rejections are the latest rejections, oldest first, at most
	// MaxRejectionsSent.
	Rejections []ReviewRejection `json:"rejections,omitempty"`
	// Held marks a unit that the loop leaves for a person. One is a unit
	// rejected MaxRejections times, counting each draft that repeated a rejected
	// one: a person writes its translation. The other is a unit whose original
	// changed after somebody wrote its translation: a person brings the wording
	// up to date, and no step replaces it. A step fills a held unit with nothing,
	// except for the one a person asked to have drafted again
	// (ReviewFeedbackGrant.Redraft).
	Held bool `json:"held,omitempty"`
	// Repeat is the name the host files a repeated draft of this unit under.
	// A tool hands it back through ReviewFeedbackGrant.Repeated and reads
	// nothing in it.
	Repeat string `json:"-"`
}

// ReviewFeedback maps a unit (FeedbackUnitKey) to its feedback.
type ReviewFeedback map[string]UnitReviewFeedback

// FeedbackUnitKey is the key a unit's feedback is filed under: the source
// file the unit is read from, as blockstore.SourceNamespace names it, and the
// unit's key in that document. One run's tools serve several files, and two
// files can hold a unit of the same key.
func FeedbackUnitKey(sourceRel, unit string) string {
	if sourceRel == "" {
		return unit
	}
	return sourceRel + "#" + unit
}

// ForBlock returns the feedback for the unit with key unit in the file the
// call's context names (blockstore.SourceRel).
func (f ReviewFeedback) ForBlock(ctx context.Context, unit string) UnitReviewFeedback {
	if len(f) == 0 {
		return UnitReviewFeedback{}
	}
	return f[FeedbackUnitKey(blockstore.SourceRel(ctx), unit)]
}

// rejectionPhrases renders each reason code as the words a person reads. A
// code missing here reaches a prompt as "another reason", never as a bare
// identifier. TestReviewFeedback_EveryReasonHasAPhrase holds every code in
// venue.DecisionReasons to a phrase.
var rejectionPhrases = map[string]string{
	"wrong_term":  "a term is wrong",
	"meaning":     "the meaning is wrong",
	"tone":        "the tone does not fit",
	"placeholder": "a placeholder is wrong or missing",
	"grammar":     "the grammar is wrong",
}

// RejectionReasonPhrase renders a reason code as the words a person reads.
func RejectionReasonPhrase(code string) string {
	if p, ok := rejectionPhrases[code]; ok {
		return p
	}
	return "another reason"
}

// FeedbackFingerprint folds a unit's review feedback into the governing
// fingerprint a producer stamps on its draft, and the staleness read
// recomputes the same way, per unit. A unit with no feedback keeps contextFP
// as it is.
//
// Only which drafts were rejected is folded in, so only a rejection of
// another draft makes a unit stale. A rejection restated with an edited note
// or other reasons judges no new draft and asks for none: the next draft,
// made when the unit is next owed one, reads the note as it is then. The
// wording of a rejected draft is left out too: whether the host still holds
// it says nothing about the feedback.
func FeedbackFingerprint(contextFP string, fb UnitReviewFeedback) string {
	if len(fb.Rejections) == 0 {
		return contextFP
	}
	parts := []string{contextFP, "review-feedback"}
	for _, r := range fb.Rejections {
		if r.Check != "" {
			continue
		}
		parts = append(parts, r.TargetHash)
	}
	if len(parts) == 2 {
		return contextFP
	}
	return OverlayConfigFingerprint(parts...)
}
