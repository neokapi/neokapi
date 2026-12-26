package server

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/neokapi/neokapi/bowrain/changes"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// changeSender is who sends a change set to a stream, as the server knows
// them: the user and what their permissions allow, per language for the
// language-scoped permissions. A nil allows is the server itself, running a
// job a person already started.
type changeSender struct {
	userID string
	name   string
	allows func(perm platauth.Permission, locale string) bool
}

// streamPolicy is the server's change.Policy: the sender's role permissions,
// each block's access state, and the rules for an agent.
//
//   - A translation needs translate for its language. The source and its
//     entities need edit source, and a synced source is edited at its connector.
//   - A restricted block takes an edit from its owner or a reviewer of the
//     language; a published block from a project manager.
//   - decide establish and reject need review, and withdraw where it takes back
//     a reviewer's decision that stands (standingDecision). The write asks
//     again, on the decision it finds. Any other withdraw needs translate.
//   - Anyone who reads the content adds a note; its author or a project
//     manager changes it.
//   - An agent sends no gate report, no if_match "*", and no decision but
//     prereview, which takes translate. Only a tool records provenance, and a
//     tool records no decision. On someone's behalf (onBehalf) it writes what
//     that person may.
type streamPolicy struct {
	ctx    context.Context //nolint:containedctx // the policy answers within one request
	s      *Server
	proj   *store.Project
	stream string
	wsID   string
	sender changeSender
	rows   *rowLookup
	synced map[string]*change.Error
	// onBehalf holds a tool's writes to the sender's permissions: the tool
	// runs a flow someone asked for, so it may write only what they may.
	onBehalf bool
	// settlesPush says the write answers a conflict a push left, so it is taken
	// where the source is synced too.
	settlesPush bool
}

var _ change.Policy = (*streamPolicy)(nil)

func (p *streamPolicy) Permit(actor change.Actor, set *change.Set, op change.Op) *change.Error {
	switch actor.Kind {
	case change.ActorPerson, change.ActorAgent, change.ActorTool:
	default:
		return &change.Error{Code: change.CodeNotPermitted,
			Message: fmt.Sprintf("a sender of kind %q may not send a change set to a stream", actor.Kind)}
	}
	decide, _ := op.Body.(*change.Decide)
	if actor.Kind == change.ActorAgent {
		switch {
		case set != nil && set.Gate == change.GateReport:
			return notPermittedTo("an agent", "choose gate report",
				"an edit lands over the findings it introduces only when a person overrides them; fix the wording, or ask a person")
		case blindWrite(op):
			return notPermittedTo("an agent", `send if_match "*"`,
				"an agent writes over the revision it read; read the edition and send its revision")
		case decide != nil && decide.Outcome != change.OutcomePrereview:
			return notPermittedTo("an agent", "decide "+string(decide.Outcome),
				"a review decision is a person's; record a pre-review with outcome prereview")
		}
	}
	if actor.Kind == change.ActorPerson && decide != nil && decide.Outcome == change.OutcomePrereview {
		return notPermittedTo("a person", "decide prereview",
			"a pre-review is an agent's, and the review queue shows it as AI advice; approve or reject the translation")
	}
	if op.Kind == change.KindProvenance && actor.Kind != change.ActorTool {
		return notPermittedTo("a "+string(actor.Kind), "record provenance", "only a tool records how it produced an edition")
	}
	if actor.Kind == change.ActorTool {
		if decide != nil {
			return notPermittedTo("a tool", "decide", "a review decision is a person's")
		}
		if !p.onBehalf {
			// The server's own job: the request that started it was
			// authorized.
			return nil
		}
		if op.Kind == change.KindProvenance {
			locale, source := p.editionLocale(op.At.Edition)
			var err *change.Error
			if source {
				err = p.need(platauth.PermEditSource, "", "edit the source")
			} else {
				err = p.need(platauth.PermTranslate, locale, "translate into "+string(locale))
			}
			if err != nil {
				return err
			}
			return p.access(op, locale)
		}
	}
	switch op.Kind {
	case change.KindTerm, change.KindMemory, change.KindRecipe:
		// A stream applies none of them; the service refuses them as
		// unsupported.
		return nil
	case change.KindDecide:
		locale, _ := p.editionLocale(op.At.Edition)
		if decide != nil {
			switch decide.Outcome {
			case change.OutcomeEstablish:
				return p.need(platauth.PermReview, locale, "approve a translation")
			case change.OutcomeReject:
				return p.need(platauth.PermReview, locale, "reject a translation")
			case change.OutcomeWithdraw:
				return p.withdraw(op, locale)
			}
		}
		return p.need(platauth.PermTranslate, locale, "decide on a translation")
	case change.KindAnnotate, change.KindUnannotate:
		switch annotationType(op) {
		case noteAnnotation:
			if _, source := p.editionLocale(op.At.Edition); !source {
				return &change.Error{Code: change.CodeNotPermitted, Field: "at/edition",
					Message: "a note is written on the block's own edition; a stream keeps no note on a translation"}
			}
			if err := p.need(platauth.PermViewContent, "", "write a note"); err != nil {
				return err
			}
			return p.mayChangeNote(op)
		case string(model.OverlayEntity):
			return p.need(platauth.PermEditSource, "", "mark an entity")
		}
	}
	locale, source := p.editionLocale(op.At.Edition)
	if source {
		if err := p.need(platauth.PermEditSource, "", "edit the source"); err != nil {
			return err
		}
		if err := p.sourceSynced(op.At.Doc); err != nil && !p.settlesPush {
			return err
		}
	} else if err := p.need(platauth.PermTranslate, locale, "translate into "+string(locale)); err != nil {
		return err
	}
	return p.access(op, locale)
}

// editionLocale is the language of edition k, and whether k is the source.
func (p *streamPolicy) editionLocale(k model.EditionKey) (model.LocaleID, bool) {
	src := p.proj.DefaultSourceLanguage
	if k.IsZero() || (k.Tone == "" && k.Channel == "" && model.NormalizeLocale(k.Locale) == model.NormalizeLocale(src)) {
		return src, true
	}
	return k.Locale, false
}

// permitMeta judges what a tool's pass writes to a block beyond its content,
// as Permit judges the operations that write the same: an edition's status
// as a write to that edition, and the block's annotations and properties as
// a write to its source.
func (p *streamPolicy) permitMeta(doc, block string, m changes.BlockMeta) *change.Error {
	at := change.Op{At: change.Ref{Doc: doc, Block: block}}
	for k := range m.Statuses {
		locale, source := p.editionLocale(k)
		var err *change.Error
		if source {
			err = p.need(platauth.PermEditSource, "", "edit the source")
		} else {
			err = p.need(platauth.PermTranslate, locale, "translate into "+string(locale))
		}
		if err == nil {
			err = p.access(at, locale)
		}
		if err != nil {
			return err
		}
	}
	if len(m.Annotations) > 0 || len(m.Unannotated) > 0 || len(m.Set) > 0 || len(m.Removed) > 0 {
		if err := p.need(platauth.PermEditSource, "", "edit the source"); err != nil {
			return err
		}
		return p.access(at, p.proj.DefaultSourceLanguage)
	}
	return nil
}

// need refuses the operation unless the sender holds perm, for locale when it
// is language-scoped.
func (p *streamPolicy) need(perm platauth.Permission, locale model.LocaleID, what string) *change.Error {
	if p.sender.allows == nil || p.sender.allows(perm, string(locale)) {
		return nil
	}
	return &change.Error{Code: change.CodeNotPermitted,
		Message: fmt.Sprintf("you may not %s: it takes the %s permission", what, perm.String())}
}

// withdraw judges a withdrawal: it takes translate, and review where it takes
// back a decision of a reviewer that stands. Who made that decision makes no
// difference. A decision that cannot be read refuses the operation (unread).
func (p *streamPolicy) withdraw(op change.Op, locale model.LocaleID) *change.Error {
	if err := p.need(platauth.PermTranslate, locale, "decide on a translation"); err != nil {
		return err
	}
	if p.sender.allows == nil || p.sender.allows(platauth.PermReview, string(locale)) {
		return nil
	}
	row, err := p.rows.read(p.ctx, op.At.Doc, op.At.Block)
	if err != nil {
		return p.unread(op, err)
	}
	if row == nil {
		return nil // the service refuses a block it does not find
	}
	ledger, ok := store.Capability[store.UnitDecisionReader](p.s.ContentStore)
	if !ok {
		return p.unread(op, fmt.Errorf("the content store %T reads no decisions", p.s.ContentStore))
	}
	var last *venue.UnitDecision
	if row.SourceID != "" {
		if last, err = ledger.GetUnitDecision(p.ctx, p.proj.ID, p.stream, row.ItemName, row.SourceID, string(locale)); err != nil {
			return p.unread(op, err)
		}
	}
	if standing := standingDecision(row, last, locale); standing != "" {
		return &change.Error{Code: change.CodeNotPermitted, Message: takingBackRefusal(standing, string(locale))}
	}
	return nil
}

// standingDecision is the decision of a reviewer that stands on the wording a
// translation has now, as venue.ReviewStateApproved or
// venue.ReviewStateRejected, or "" where none does. last is the ledger's latest
// record on the translation; one about another wording no longer stands. One
// that names no wording is a reviewer's to take back, as on a push
// (liftsRejection). An established translation is approved, with or without a
// record.
func standingDecision(sb *venue.StoredBlock, last *venue.UnitDecision, locale model.LocaleID) string {
	ed, held := sb.Block.TargetEdition(locale)
	switch {
	case !held:
		return ""
	case model.TargetStatus(ed.Status) == model.TargetStatusEstablished:
		return venue.ReviewStateApproved
	case last != nil && (last.Revision == "" || last.Revision == store.TargetRevision(sb, locale)):
		return last.ReviewState
	}
	return ""
}

// takingBackRefusal refuses the withdrawal of a standing decision.
func takingBackRefusal(standing, locale string) string {
	if standing == venue.ReviewStateRejected {
		return "taking back a rejection takes the review permission for " + locale
	}
	return "taking back an approval takes the review permission for " + locale
}

// access judges an edit by the block's access state (AccessPermits). A state
// that cannot be read refuses the operation (unread).
func (p *streamPolicy) access(op change.Op, locale model.LocaleID) *change.Error {
	as, ok := p.s.ContentStore.(store.BlockAccessStore)
	if !ok || op.At.Block == "" {
		return nil
	}
	row, err := p.rows.read(p.ctx, op.At.Doc, op.At.Block)
	if err != nil {
		return p.unread(op, err)
	}
	if row == nil {
		return nil
	}
	state, owner, err := as.GetBlockAccess(p.ctx, p.proj.ID, p.stream, row.Block.ID)
	if err != nil {
		return p.unread(op, err)
	}
	var refusal *change.Error
	bstore.AccessPermits(store.BlockAccess{State: state, OwnerID: owner}, p.sender.userID, string(locale), func(perm platauth.Permission, l string) bool {
		refusal = p.need(perm, model.LocaleID(l), "edit a "+state+" block")
		return refusal == nil
	})
	return refusal
}

// unread refuses an operation whose permission could not be judged, because the
// block or its access state could not be read. The code tells the sender to try
// again.
func (p *streamPolicy) unread(op change.Op, err error) *change.Error {
	slog.ErrorContext(p.ctx, "change set: a block's access could not be read",
		"project", p.proj.ID, "stream", p.stream, "item", op.At.Doc, "block", op.At.Block, "error", err)
	return &change.Error{Code: change.CodeUnreachable,
		Message: "whether you may change this block could not be read; try again"}
}

// mayChangeNote lets anyone who may read the content add a note, and a note's
// author or a project manager rewrite or remove one that exists: an annotate
// naming the id of a note the block holds takes that note's place.
func (p *streamPolicy) mayChangeNote(op change.Op) *change.Error {
	var id, what string
	switch body := op.Body.(type) {
	case *change.Annotate:
		id, what = body.ID, "rewrite"
	case *change.Unannotate:
		id, what = body.ID, "remove"
	}
	if id == "" {
		return nil
	}
	row, err := p.rows.read(p.ctx, op.At.Doc, op.At.Block)
	if err != nil {
		return p.unread(op, err)
	}
	if row == nil {
		return nil
	}
	span := row.Block.OverlaySpan(model.OverlayType(noteAnnotation), id)
	if span == nil {
		// An annotate with a new id adds a note; the service refuses an
		// unannotate that names none.
		return nil
	}
	if wroteNote(span.Props[notePropAuthorID], p.sender.userID) {
		return nil
	}
	if err := p.need(platauth.PermManageProject, "", what+" another person's note"); err != nil {
		err.Message = "only the note's author or a project manager can " + what + " a note"
		return err
	}
	return nil
}

// sourceSynced refuses a source edit to an item a connector syncs: the source
// is edited at the connector and comes back with the next sync. When it cannot
// read whether one does, it refuses the edit (ownerUnread).
func (p *streamPolicy) sourceSynced(item string) *change.Error {
	if err, ok := p.synced[item]; ok {
		return err
	}
	coll, err := p.s.collectionForItem(p.ctx, p.proj.ID, p.stream, item)
	if err != nil {
		return p.ownerUnread(item, err)
	}
	synced, err := p.s.sourceSyncedFrom(p.ctx, p.wsID, p.proj.ID, coll)
	if err != nil {
		return p.ownerUnread(item, err)
	}
	var refusal *change.Error
	if synced != nil {
		refusal = &change.Error{Code: change.CodeNotPermitted, Message: synced.message()}
	}
	if p.synced == nil {
		p.synced = map[string]*change.Error{}
	}
	p.synced[item] = refusal
	return refusal
}

// ownerUnread refuses a source edit because it could not be read who owns the
// source. The code tells the sender to try again.
func (p *streamPolicy) ownerUnread(item string, err error) *change.Error {
	slog.ErrorContext(p.ctx, "change set: who owns an item's source could not be read",
		"project", p.proj.ID, "stream", p.stream, "item", item, "error", err)
	return &change.Error{Code: change.CodeUnreachable,
		Message: "whether a connector syncs this document could not be read; try again"}
}

// notPermittedTo is a refusal naming who tried what, and why not.
func notPermittedTo(who, what, why string) *change.Error {
	return &change.Error{Code: change.CodeNotPermitted, Message: fmt.Sprintf("%s may not %s: %s", who, what, why)}
}

// blindWrite reports whether op names change.AnyRevision as the revision it
// read.
func blindWrite(op change.Op) bool {
	if op.IfMatch == change.AnyRevision {
		return true
	}
	if d, ok := op.Body.(*change.DeleteBlock); ok && d != nil {
		for _, rev := range d.IfMatch {
			if rev == change.AnyRevision {
				return true
			}
		}
	}
	return false
}

// annotationType is the type an annotate or unannotate names.
func annotationType(op change.Op) string {
	switch b := op.Body.(type) {
	case *change.Annotate:
		return b.Type
	case *change.Unannotate:
		return b.Type
	}
	return ""
}

// rowLookup reads the rows of a stream by item and block key, once each, for
// the decisions a policy and a review make about a block before the change
// set reads it.
type rowLookup struct {
	s       *Server
	project string
	stream  string
	rows    map[[2]string]*venue.StoredBlock
}

func newRowLookup(s *Server, projectID, stream string) *rowLookup {
	return &rowLookup{s: s, project: projectID, stream: stream, rows: map[[2]string]*venue.StoredBlock{}}
}

// read returns the row of item keyed key (its durable key, name or row id), or
// nil when the item holds none. An error says that it could not be read.
func (l *rowLookup) read(ctx context.Context, item, key string) (*venue.StoredBlock, error) {
	k := [2]string{item, key}
	if sb, ok := l.rows[k]; ok {
		return sb, nil
	}
	var found *venue.StoredBlock
	if ws, ok := l.s.ContentStore.(store.BlockWriteStore); ok && item != "" && key != "" {
		rows, err := ws.ItemBlocks(ctx, l.project, l.stream, item, []string{key})
		if err != nil {
			return nil, fmt.Errorf("read block %s of %s: %w", key, item, err)
		}
		if len(rows) > 0 {
			found = rows[0]
		}
	}
	l.rows[k] = found
	return found, nil
}

// find is read for a caller that refuses a row it cannot read as it refuses
// one that is not there.
func (l *rowLookup) find(ctx context.Context, item, key string) *venue.StoredBlock {
	row, _ := l.read(ctx, item, key)
	return row
}
