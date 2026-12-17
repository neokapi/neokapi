package server

import (
	"context"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/changes"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A decision on the source.
//
// A stream takes an approval of a block's source on the decide path, bound to
// the revision the reviewer read, and asks what a push of one is asked
// (askSourceApproval). It writes what an accepted push writes: the source
// edition's status and a decision record under the source language.
//
// Separation of duties judges the approval against the source's author: the
// sender when the change set writes the source, or the proposer of the
// approval being accepted. With neither, a workspace that blocks
// self-approval takes no approval, as a push of one is refused.

// sourceUnknownAuthor is the refusal of a source approval the policy cannot
// judge.
const sourceUnknownAuthor = "separation of duties: the platform keeps no record of who wrote this source, so it is approved by accepting a proposed approval"

// prepareSource judges a decision on a block's source.
func (d *streamDecisions) prepareSource(ctx context.Context, body *change.Decide, target *change.DecisionTarget) *change.Error {
	if d.c == nil {
		return &change.Error{Code: change.CodeUnsupported, Capability: "decide",
			Message: "a review decision on a stream is a person's, sent to the server's changes route"}
	}
	if body.Outcome != change.OutcomeEstablish {
		return &change.Error{Code: change.CodeUnsupported, Capability: "decide." + string(body.Outcome),
			Message: "a stream records an approval of the source; to change the source, write it"}
	}
	source := string(d.proj.DefaultSourceLanguage)
	if source == "" {
		return &change.Error{Code: change.CodeUnsupported, Capability: "decide",
			Message: "the project names no source language to approve the source under"}
	}
	row := d.rows.find(ctx, target.Doc.Doc, target.Ref.Block)
	if row == nil {
		return &change.Error{Code: change.CodeNotFound, Field: "at/block",
			Message: fmt.Sprintf("%s holds no block keyed %q", target.Doc.Doc, target.Ref.Block)}
	}
	if !allowsLanguage(d.c, platauth.PermReview, source) {
		return &change.Error{Code: change.CodeNotPermitted,
			Message: "approving the source takes the review permission for " + source}
	}
	// The row is the source before the change set lands, and target.Rev the
	// one the decision binds to once it has. When they differ, the change set
	// writes the wording it approves, and the sender is its author.
	edited := sourceEditionRevision(row.Block, d.proj.DefaultSourceLanguage) != target.Rev
	if !edited && sourceStatusOf(row.Block) == model.SourceStatusEstablished {
		return nil
	}
	sod, err := d.s.newReviewSoD(ctx, d.c, d.proj.ID, d.stream, []string{row.Block.ID}, []string{source})
	if err != nil {
		return &change.Error{Code: change.CodeUnreachable, Message: "the separation-of-duties policy could not be read: " + err.Error()}
	}
	author := d.sourceAuthors[row.Block.ID]
	var refused error
	switch {
	case edited:
		refused = sod.vetOwn(row.Block.ID, source)
	case author != "":
		refused = sod.vetBy(row.Block.ID, source, author)
	case sod.mode() == platauth.SoDBlock:
		return &change.Error{Code: change.CodeNotPermitted, Message: sourceUnknownAuthor}
	default:
		refused = sod.vet(row.Block.ID, source)
	}
	if refused != nil {
		return decisionRefusal(refused)
	}
	return nil
}

// applySource approves a block's source at the revision the decision binds to.
func (d *streamDecisions) applySource(ctx context.Context, set *change.Set, target *change.DecisionTarget) (change.OpStatus, *change.Error) {
	source := d.proj.DefaultSourceLanguage
	row := d.rows.find(ctx, target.Doc.Doc, target.Ref.Block)
	if row == nil {
		return "", &change.Error{Code: change.CodeNotFound, Field: "at/block",
			Message: fmt.Sprintf("%s holds no block keyed %q", target.Doc.Doc, target.Ref.Block)}
	}
	// The block as the change set left it.
	sb, err := d.s.ContentStore.GetBlock(ctx, d.proj.ID, d.stream, row.Block.ID)
	if err != nil || sb == nil {
		return "", &change.Error{Code: change.CodeNotFound, Field: "at/block", Message: "the block is gone"}
	}
	if sourceEditionRevision(sb.Block, source) != target.Rev {
		return "", &change.Error{Code: change.CodeStale, Field: "if_match",
			Message: "the source moved since the decision was made; read it again and decide on its wording"}
	}
	from := sourceStatusOf(sb.Block)
	revision := venue.SourceRevision(sb.Block, source)
	if from != model.SourceStatusEstablished {
		before := changes.Snapshot(sb.Block, "")
		sb.Block.SetEditionStatus(sb.Block.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
		// The settle pass reads the revision a status was stamped against to
		// tell an approved source that changed since.
		stampSettledRevision(sb.Block, sb.SourceRevision)
		home := &changes.Home{Store: d.s.ContentStore, ProjectID: d.proj.ID, Stream: d.stream}
		moved, err := home.WriteMeta(ctx, []changes.Draft{{Doc: sb.ItemName, Before: before, After: sb.Block}})
		if err != nil {
			return "", &change.Error{Code: change.CodeUnreachable, Message: "the approval could not be stored: " + err.Error()}
		}
		if len(moved) > 0 {
			return "", &change.Error{Code: change.CodeStale, Field: "if_match",
				Message: "the source moved since the decision was made; read it again and decide on its wording"}
		}
	}
	if !d.ledgerOpen {
		d.ledger, d.ledgerOpen = d.s.newReviewLedger(ctx, d.c, d.proj.ID, d.stream), true
	}
	recorded := false
	if d.ledger != nil && sb.SourceID != "" {
		now := time.Now().UTC().Format(time.RFC3339)
		decision := venue.UnitDecision{
			ItemName: sb.ItemName, Unit: sb.SourceID, Variant: string(source),
			Status: string(model.SourceStatusEstablished), ReviewState: venue.ReviewStateApproved,
			Basis: revision, DecidedBy: d.ledger.decider, DecidedAt: now, Updated: now,
		}
		if set != nil {
			decision.Note = set.Note
		}
		if _, err := d.ledger.ds.UpsertUnitDecisions(d.ledger.reviewed(ctx), d.proj.ID, d.stream, []venue.UnitDecision{decision}); err != nil {
			return "", &change.Error{Code: change.CodeUnreachable, Message: "the approval could not be recorded: " + err.Error()}
		}
		recorded = true
	}
	if from == model.SourceStatusEstablished && !recorded {
		return change.OpUnchanged, nil
	}
	d.emitSourceDecision(sb.Block.ID, string(source), from)
	d.applied++
	return change.OpApplied, nil
}

// emitSourceDecision records an approval of the source in the audit trail, in
// the event every review decision files, with the way it arrived.
func (d *streamDecisions) emitSourceDecision(blockID, locale string, from model.SourceStatus) {
	if d.quiet {
		return
	}
	data := map[string]string{
		"locale":   locale,
		"stream":   d.stream,
		"decision": "approved",
		"edition":  "source",
	}
	if d.via != "" {
		data["via"] = d.via
	}
	d.s.emitAudit(d.c, auditEvent{
		Type:         platev.EventReviewDecided,
		ProjectID:    d.proj.ID,
		ResourceType: "block",
		ResourceID:   blockID,
		Data:         data,
		Before:       map[string]string{"status": string(from)},
		After:        map[string]string{"status": string(model.SourceStatusEstablished)},
	})
}

// sourceStatusOf is the status of the edition a block was read in.
func sourceStatusOf(b *model.Block) model.SourceStatus {
	e, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
	return model.SourceStatus(e.Status)
}

// sourceEditionRevision is the revision of the edition a stored block was read
// in, as the change service reads it: in the project's source language.
func sourceEditionRevision(b *model.Block, source model.LocaleID) string {
	read := *b
	if read.SourceLocale == "" {
		read.SourceLocale = source
	}
	return model.EditionRevision(&read, model.EditionKey{})
}
