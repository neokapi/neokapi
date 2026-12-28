package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"
	"github.com/neokapi/neokapi/bowrain/changes"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// streamDecisions is the server's change.Assets: decide, applied to the
// translation it binds to with the review semantics every review path shares
// (applyBlockReview): the status transition, the decision ledger and the
// workspace content memory. A stream keeps no terms, content memory or recipe
// of its own through a change set, so those operations are refused as
// unsupported.
//
//   - establish moves the translation to established, under the workspace's
//     separation-of-duties policy. A change set that also writes the
//     translation is judged as the sender's own work, and a refusal keeps the
//     correction.
//   - reject moves it to draft, back into the work queue; withdraw moves it to
//     translated. Moving an established translation takes review permission.
//   - establish on the source approves it (content_changes_decide_source.go).
//   - prereview records a pre-review: the score and reasons an agent gives the
//     translation, which the review queue shows beside it while it stands at
//     the revision judged (prereviews.go). It moves no status.
type streamDecisions struct {
	s      *Server
	c      *echo.Context
	proj   *store.Project
	stream string
	rows   *rowLookup

	// sod, when set, is the separation-of-duties gate a bulk action opened
	// for every block and language it decides, so a decision asks no query of
	// its own.
	sod *reviewSoD
	// ledger is the decision ledger the change set's decisions write
	// through, opened on the first.
	ledger     *reviewLedger
	ledgerOpen bool
	// busy is the refusal of a decision that waited as long as it may for a
	// push being applied to the stream. Every later decision of the change
	// answers with it at once, rather than waiting again.
	busy *change.Error
	// quiet files no review.decided record per decision: a bulk action over
	// a corpus files one record for the pass.
	quiet bool

	// reviewed are the languages in which a decision ended a translation's
	// wait for review, by an approval or a rejection, so the review loop
	// knows where to look for the last one.
	reviewed map[model.LocaleID]bool
	// applied counts the decisions that moved a translation.
	applied int
	// sourcesApproved are the documents in which a decision approved the
	// wording of a source.
	sourcesApproved []string
	// heldForSecondReviewer are the approvals of the sender's own
	// correction that the separation-of-duties policy refuses, keyed by
	// block id and locale. The correction lands, and Apply refuses the
	// decision.
	heldForSecondReviewer map[[2]string]error
	// selfReviews are the approvals of work the sender directed, in a team
	// under a warn or block policy, keyed by block id and locale. Apply
	// records each as a self-review and moves no rung.
	selfReviews map[[2]string]selfReview
	// selfDecided are the approvals of work the sender directed that decide
	// it, the sender being the workspace's only reviewer, each with the policy
	// it was judged under. Apply records the self-review in the audit trail
	// beside the approval.
	selfDecided map[[2]string]platauth.SoDMode

	// sourceAuthors names, by block id, whom separation of duties judges an
	// approval of the block's source against: the proposer of the approval
	// being accepted (content_changes_decide_source.go).
	sourceAuthors map[string]string
	// via names how a decision arrived when it is not a person's own on the
	// changes route, for the audit trail: "proposal" for an accepted proposal.
	via string
}

// streamStates gives the change service the state of a stream's translations:
// from their rows, and from the decision ledger for a row that does not record
// what its translation was made from.
type streamStates struct {
	changes.RowStates
	d *streamDecisions
}

func (s streamStates) Document(ctx context.Context, doc change.DocInfo, _ int) change.DocumentStates {
	return streamDocumentStates{ctx: ctx, d: s.d, doc: doc.Doc}
}

type streamDocumentStates struct {
	changes.RowStates
	ctx context.Context
	d   *streamDecisions
	doc string
}

// Outdated is venue.TranslationStale, the rule by which the review pages show
// that the original of a translation has changed. It reads the ledger only for a
// row that does not record the original, with one query for each such text.
func (s streamDocumentStates) Outdated(b *model.Block, k model.EditionKey) (bool, error) {
	source := venue.SourceRevision(b, s.d.proj.DefaultSourceLanguage)
	if !needsDecision(b, k, source) {
		return false, nil
	}
	decision, err := s.decision(b, k)
	if err != nil {
		slog.WarnContext(s.ctx, "read the decision on a translation failed", "project", s.d.proj.ID, "stream", s.d.stream, "error", err)
		return false, errDecisionsUnread
	}
	return venue.TranslationStale(b, k, decision, source), nil
}

// errDecisionsUnread is the reason that the sender of an approval gets. The log
// has the error of the store.
var errDecisionsUnread = errors.New("the server could not read the earlier decisions on it")

// decision reads the latest decision on edition k of b.
func (s streamDocumentStates) decision(b *model.Block, k model.EditionKey) (venue.UnitDecision, error) {
	reader, ok := store.Capability[store.UnitDecisionReader](s.d.s.ContentStore)
	if !ok {
		return venue.UnitDecision{}, nil
	}
	row, err := s.d.rows.read(s.ctx, s.doc, change.BlockKey(b))
	if err != nil || row == nil || row.SourceID == "" {
		return venue.UnitDecision{}, err
	}
	d, err := reader.GetUnitDecision(s.ctx, s.d.proj.ID, s.d.stream, row.ItemName, row.SourceID, bstore.VariantKeyText(k))
	if err != nil || d == nil {
		return venue.UnitDecision{}, err
	}
	return *d, nil
}

// needsDecision reports whether the decision on translation k of b can
// determine that its original has changed. It cannot for a translation whose
// row records that it was made from the original as it is now, or that it is
// approved for it.
func needsDecision(b *model.Block, k model.EditionKey, sourceRevision string) bool {
	basis, _ := b.Derivation(k)
	return basis.Rev == "" || venue.TranslationStale(b, k, venue.UnitDecision{}, sourceRevision)
}

// outdatedTranslations finds the translations of blocks into locales whose
// original has changed since they were made (venue.TranslationStale). It reads
// the decisions of the whole batch with one query, and with none when the rows
// record what every translation was made from.
func outdatedTranslations(ctx context.Context, cs store.ContentStore, projectID, stream string, blocks []*venue.StoredBlock, locales []model.LocaleID) (map[store.TargetRef]bool, error) {
	type candidate struct {
		sb  *venue.StoredBlock
		loc model.LocaleID
	}
	var candidates []candidate
	var units []store.ItemUnit
	for _, sb := range blocks {
		if sb == nil || sb.Block == nil {
			continue
		}
		before := len(candidates)
		for _, loc := range locales {
			if sb.Block.HasTarget(loc) && needsDecision(sb.Block, model.Variant(loc), sb.SourceRevision) {
				candidates = append(candidates, candidate{sb, loc})
			}
		}
		if len(candidates) > before && sb.SourceID != "" {
			units = append(units, store.ItemUnit{ItemName: sb.ItemName, Unit: sb.SourceID})
		}
	}
	decisions := map[store.TranslationRef]venue.UnitDecision{}
	if reader, ok := store.DecisionIndex(cs); ok && len(units) > 0 {
		found, err := reader.UnitDecisionsOf(ctx, projectID, stream, units)
		if err != nil {
			return nil, err
		}
		for _, d := range found {
			decisions[store.TranslationRef{ItemName: d.ItemName, Unit: d.Unit, Variant: d.Variant}] = d
		}
	}
	out := map[store.TargetRef]bool{}
	for _, c := range candidates {
		k := model.Variant(c.loc)
		decision := decisions[store.TranslationRef{ItemName: c.sb.ItemName, Unit: c.sb.SourceID, Variant: bstore.VariantKeyText(k)}]
		if venue.TranslationStale(c.sb.Block, k, decision, c.sb.SourceRevision) {
			out[store.TargetRef{BlockID: c.sb.Block.ID, Locale: string(c.loc)}] = true
		}
	}
	return out, nil
}

// selfReview is an approval of work the sender directed: the wording they
// checked, and the policy that asks a peer to decide.
type selfReview struct {
	text string
	mode platauth.SoDMode
}

func heldKey(blockID, locale string) [2]string { return [2]string{blockID, locale} }

var _ change.Assets = (*streamDecisions)(nil)

func (d *streamDecisions) Prepare(ctx context.Context, _ change.Actor, op change.Op, target *change.DecisionTarget) *change.Error {
	if op.Kind != change.KindDecide {
		return &change.Error{Code: change.CodeUnsupported, Capability: string(op.Kind),
			Message: fmt.Sprintf("a stream takes no %s operation: terms, content memory and kapi.yaml are kept outside the stream", op.Kind)}
	}
	body := op.Body.(*change.Decide)
	switch {
	case target == nil:
		return &change.Error{Code: change.CodeNotFound, Field: "at", Message: "the decision has no edition"}
	case target.Role == change.RoleAuthoritative:
		return d.prepareSource(ctx, body, target)
	case target.Ref.Edition.Tone != "" || target.Ref.Edition.Channel != "":
		return &change.Error{Code: change.CodeUnsupported, Capability: "decide",
			Message: "a stream records review decisions on a language's translation, not on a tone or channel edition"}
	case body.Outcome == change.OutcomePrereview:
		return d.prepareAdvice(ctx, body, target)
	case d.c == nil:
		return &change.Error{Code: change.CodeUnsupported, Capability: "decide",
			Message: "a review decision on a stream is a person's, sent to the server's changes route"}
	}
	row := d.rows.find(ctx, target.Doc.Doc, target.Ref.Block)
	if row == nil {
		return &change.Error{Code: change.CodeNotFound, Field: "at/block",
			Message: fmt.Sprintf("%s contains no block keyed %q", target.Doc.Doc, target.Ref.Block)}
	}
	if body.Outcome != change.OutcomeEstablish {
		return nil // the policy asked what a rejection and a withdrawal take
	}
	locale := string(target.Ref.Edition.Locale)
	current, held := row.Block.TargetEdition(target.Ref.Edition.Locale)
	currentStatus := model.TargetStatus(current.Status)
	if strings.TrimSpace(target.Text) == "" {
		return &change.Error{Code: change.CodeUnsupported, Capability: "decide.establish",
			Message: fmt.Sprintf("block %s has no %s translation to approve: translate it first", target.Ref.Block, locale)}
	}
	// The row is the translation before the change set lands, and
	// target.Rev the one the decision binds to once it has. When they
	// differ, the change set writes the wording it establishes, and the
	// sender is its author: the edit drops an established translation to
	// translated, and the decision is a fresh approval of the sender's
	// own work.
	edited := !held || model.RunsRevision(target.Ref.Edition, current.Runs) != target.Rev
	if !edited && currentStatus.Rank() >= model.TargetStatusEstablished.Rank() {
		return nil
	}
	sod := d.sod
	if sod == nil {
		var err error
		sod, err = d.s.newReviewSoD(ctx, d.c, d.proj.ID, d.stream, []string{row.Block.ID}, []string{locale})
		if err != nil {
			return d.gateUnread(ctx, row.Block.ID, err)
		}
	}
	vet := sod.vet
	if edited {
		vet = sod.vetOwn
	}
	if err := vet(row.Block.ID, locale); err != nil {
		if fault, ok := errors.AsType[reviewFault](err); ok && !edited && fault.msg == selfReviewNotice {
			if d.selfReviews == nil {
				d.selfReviews = map[[2]string]selfReview{}
			}
			d.selfReviews[heldKey(row.Block.ID, locale)] = selfReview{text: model.RunsText(current.Runs), mode: sod.mode()}
			return nil
		}
		if fault, ok := errors.AsType[reviewFault](err); ok && edited && fault.msg == sodRefusal {
			if d.heldForSecondReviewer == nil {
				d.heldForSecondReviewer = map[[2]string]error{}
			}
			d.heldForSecondReviewer[heldKey(row.Block.ID, locale)] = err
			return nil
		}
		return decisionRefusal(err)
	}
	if !edited && sod.selfDecided(row.Block.ID, locale) {
		if d.selfDecided == nil {
			d.selfDecided = map[[2]string]platauth.SoDMode{}
		}
		d.selfDecided[heldKey(row.Block.ID, locale)] = sod.mode()
	}
	return nil
}

func (d *streamDecisions) Apply(ctx context.Context, actor change.Actor, set *change.Set, op change.Op, target *change.DecisionTarget) (change.OpStatus, *change.Error) {
	body := op.Body.(*change.Decide)
	if target != nil && target.Role == change.RoleAuthoritative {
		return d.applySource(ctx, set, target)
	}
	if body.Outcome == change.OutcomePrereview {
		return d.recordAdvice(ctx, actor, body, target)
	}
	row := d.rows.find(ctx, target.Doc.Doc, target.Ref.Block)
	if row == nil {
		return "", &change.Error{Code: change.CodeNotFound, Field: "at/block",
			Message: fmt.Sprintf("%s contains no block keyed %q", target.Doc.Doc, target.Ref.Block)}
	}
	locale := string(target.Ref.Edition.Locale)
	if review, self := d.selfReviews[heldKey(row.Block.ID, locale)]; self && body.Outcome == change.OutcomeEstablish {
		return "", d.recordSelfReview(ctx, row.Block.ID, locale, review)
	}
	if err, held := d.heldForSecondReviewer[heldKey(row.Block.ID, locale)]; held && body.Outcome == change.OutcomeEstablish {
		e := decisionRefusal(err)
		e.Message = sodRefusal + "; your correction is saved and waits for another reviewer to approve it"
		return "", e
	}
	req := ReviewBlockRequest{TargetLocale: locale, ItemName: target.Doc.Doc, BaseRevision: target.Rev,
		Reasons: venue.NormalizeReasons(body.Reasons)}
	if set != nil {
		req.Note = set.Note
	}
	if err := venue.CheckDecisionInput(req.Note, body.Reasons); err != nil {
		return "", &change.Error{Code: change.CodeInvalid, Field: err.Field, Message: err.Message}
	}
	if d.busy != nil {
		return "", d.busy
	}
	demoteTo := model.TargetStatusTranslated
	switch body.Outcome {
	case change.OutcomeEstablish:
		req.Reviewed = true
	case change.OutcomeReject:
		req.Status = string(model.TargetStatusDraft)
		demoteTo = model.TargetStatusDraft
	}
	d.openLedger(ctx)
	out, err := d.s.applyBlockReview(ctx, d.c, blockReviewInput{
		ProjectID: d.proj.ID, Stream: d.stream, BlockID: row.Block.ID, Read: row, Request: req,
		DemoteTo: demoteTo, PromoteTo: model.TargetStatusEstablished,
		MayUndo: func(standing string) error {
			if allowsLanguage(d.c, platauth.PermReview, locale) {
				return nil
			}
			return reviewFault{http.StatusForbidden, takingBackRefusal(standing, locale)}
		},
		Ledger: d.ledger,
		// A decision that moves a rung records itself on the block write.
		Audit: func(from, to model.TargetStatus) (auditEvent, bool) {
			if d.quiet {
				return auditEvent{}, false
			}
			return reviewDecisionAudit(d.proj.ID, d.stream, row.Block.ID, locale, from, to, req.Reviewed, req.Note, req.Reasons), true
		},
	})
	if err != nil {
		return "", d.refusal(err)
	}
	if !out.Changed && !out.Recorded {
		// The same person's same decision, with the same note and reasons,
		// already stands.
		return change.OpUnchanged, nil
	}
	if !d.quiet && !out.Audited {
		d.s.emitReviewDecisionAudit(d.c, d.proj.ID, d.stream, row.Block.ID, locale, out.From, out.Status, req.Reviewed, req.Note, req.Reasons)
	}
	d.applied++
	rejection := body.Outcome == change.OutcomeReject
	if out.Approval || rejection {
		if d.reviewed == nil {
			d.reviewed = map[model.LocaleID]bool{}
		}
		d.reviewed[target.Ref.Edition.Locale] = true
	}
	if rejection && d.s.convergence != nil {
		// A rejected target owes a draft. The mark starts no run: the
		// stream's next run, or the one that follows the review, drafts it.
		d.s.convergence.markWork(context.WithoutCancel(ctx), d.proj.ID, d.stream,
			bstore.WorkMark{Item: target.Doc.Doc, Locale: locale, Kind: bstore.WorkDraft})
	}
	if out.Approval && d.s.convergence != nil {
		// An approval asks for a recheck of the item in the language. The
		// mark is read, so it opens no view of its own: the view the review
		// queue's emptying opens derives it.
		d.s.convergence.markWork(context.WithoutCancel(ctx), d.proj.ID, d.stream,
			bstore.WorkMark{Item: target.Doc.Doc, Locale: locale, Kind: bstore.WorkCheck, Read: true})
	}
	if mode, self := d.selfDecided[heldKey(row.Block.ID, locale)]; self && out.Approval && !d.quiet {
		d.s.emitTranslationSelfReview(d.c, d.proj, row.Block.ID, locale, mode, true)
	}
	return change.OpApplied, nil
}

// openLedger opens the ledger the change's decisions are filed in, once.
func (d *streamDecisions) openLedger(ctx context.Context) {
	if !d.ledgerOpen {
		d.ledger, d.ledgerOpen = d.s.newReviewLedger(ctx, d.c, d.proj.ID, d.stream), true
	}
}

// refusal is decisionRefusal, and remembers that the stream was busy.
func (d *streamDecisions) refusal(err error) *change.Error {
	refused := decisionRefusal(err)
	if refused.Code == change.CodeBusy {
		d.busy = refused
	}
	return refused
}

// gateUnread refuses an approval that could not be judged, because the
// separation-of-duties policy or who wrote the wording could not be read. The
// code tells the sender to try again.
func (d *streamDecisions) gateUnread(ctx context.Context, blockID string, err error) *change.Error {
	slog.ErrorContext(ctx, "change set: an approval could not be judged",
		"project", d.proj.ID, "stream", d.stream, "block", blockID, "error", err)
	return &change.Error{Code: change.CodeUnreachable,
		Message: "whether you may approve this block could not be read; try again"}
}

// recordSelfReview records the sender's approval of work they directed as a
// self-review, with an audit event, and answers it as an approval refused
// with CodeSelfReviewed: the rung stays, and a peer's approval decides.
func (d *streamDecisions) recordSelfReview(ctx context.Context, blockID, locale string, review selfReview) *change.Error {
	actor, _ := d.c.Get("user_id").(string)
	ts, ok := d.s.ContentStore.(store.TargetAuthorStore)
	if !ok {
		return &change.Error{Code: change.CodeUnreachable, Message: "this store keeps no self-reviews"}
	}
	if err := ts.RecordSelfReview(ctx, d.proj.ID, d.stream, blockID, locale, actor, review.text); err != nil {
		return unreachable(ctx, err, "the self-review could not be recorded; try again",
			"project", d.proj.ID, "stream", d.stream, "block", blockID)
	}
	d.s.emitTranslationSelfReview(d.c, d.proj, blockID, locale, review.mode, false)
	return &change.Error{Code: change.CodeSelfReviewed, Message: selfReviewNotice}
}

// decisionRefusal is a review refusal as the change contract reports it.
func decisionRefusal(err error) *change.Error {
	if _, ok := asBlockChanged(err); ok {
		return &change.Error{Code: change.CodeStale, Field: "if_match",
			Message: "the translation moved since the decision was made; read it again and decide on its wording"}
	}
	if fault, ok := errors.AsType[reviewFault](err); ok {
		code := change.CodeInvalid
		switch fault.code {
		case http.StatusForbidden:
			code = change.CodeNotPermitted
		case http.StatusNotFound:
			code = change.CodeNotFound
		case http.StatusUnprocessableEntity:
			code = change.CodeUnsupported
		}
		return &change.Error{Code: code, Message: fault.msg}
	}
	if errors.Is(err, store.ErrStreamBusy) {
		return &change.Error{Code: change.CodeBusy,
			Message: "a push is being applied to this stream, so the decision was not recorded; try again in a moment"}
	}
	return &change.Error{Code: change.CodeUnreachable, Message: "the decision could not be recorded: " + err.Error()}
}
