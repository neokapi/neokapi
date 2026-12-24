package store

import (
	"context"
	"errors"
	"sync"
)

// A proposed source approval.
//
// A person approves a source on their checkout and pushes it. When the venue
// does not accept the approval from them, it records the approval as a
// proposal that a reviewer with review permission for the source language
// accepts or declines. One proposal stands for one unit and one revision of
// its source. A later write of another revision lapses it, because an
// approval of one wording is not an approval of the wording that replaced it.

// SourceApprovalKey names one proposed approval: the unit within its item and
// the revision of the source the approval blessed.
type SourceApprovalKey struct {
	ItemName string
	Unit     string
	Revision string
}

// SourceApprovalProposal is one source approval a push carried and the venue
// recorded for review instead of accepting.
type SourceApprovalProposal struct {
	WorkspaceID string
	ProjectID   string
	Stream      string
	SourceApprovalKey
	// Proposer is the authenticated pusher.
	Proposer string
	// PushJobID is the push job that carried the approval.
	PushJobID string
	// WroteSource reports that the same push wrote the source's wording, so
	// the proposer is its author.
	WroteSource bool
}

// FiledSourceApproval is a proposal a push filed or refreshed.
type FiledSourceApproval struct {
	ID      string
	BlockID string
	SourceApprovalProposal
	// New reports that no open proposal stood for the unit and revision.
	New bool
}

// SourceApprovalFiler is the part of a push's transaction that records
// proposed source approvals. A store that keeps no proposals does not
// implement it, and its pushes report a refused approval as a refusal.
type SourceApprovalFiler interface {
	// DeclinedSourceApprovals reports which of keys a reviewer declined.
	DeclinedSourceApprovals(ctx context.Context, projectID, stream string, keys []SourceApprovalKey) (map[SourceApprovalKey]bool, error)
	// FileSourceApprovals records each proposal, after the push's blocks are
	// stored. An open proposal for the same unit and revision is refreshed
	// with the push that carried it again rather than filed twice.
	FileSourceApprovals(ctx context.Context, proposals []SourceApprovalProposal) ([]FiledSourceApproval, error)
}

// LapsedSourceApproval is an open proposal a write of another source revision
// closed. It lapsed the approval of the revision before, or, when Settled, it
// gave the text the new wording the proposal asked for.
type LapsedSourceApproval struct {
	ID        string
	ProjectID string
	Stream    string
	ItemName  string
	Unit      string
	BlockID   string
	// Revision is the revision the proposal approved, and Current the one
	// the write stored.
	Revision string
	Current  string
	Proposer string
	Settled  bool
}

// SourceProposalApproval is the open proposal an operation approves by carrying
// it out. The transaction that writes what it asks for also records it as
// approved, so neither is kept without the other.
type SourceProposalApproval struct {
	ID     string
	Reason string
	// Review reports a proposal that approves the source as it reads. The
	// review of the block records it (BlockReviewStore), and otherwise the
	// write of its text does (BlockWriteStore).
	Review bool
}

// ErrSourceProposalDecided fails the write that carries out a proposal when
// somebody decided the proposal first. Nothing is written.
var ErrSourceProposalDecided = errors.New("the proposal was decided before this approval was written")

// SourceApprovalLapses collects the proposals the writes of one operation
// closed, so the caller can record them once the operation has committed.
// The store adds to it from inside a block write's transaction; a write that
// rolls back leaves entries the caller must discard, which it does by
// reporting nothing when the operation fails.
type SourceApprovalLapses struct {
	// Writer is who the operation writes for, whom a proposal it settles or
	// approves names. Empty takes the actor of the write's change context.
	Writer string
	// Approving is the proposal the operation approves, nil for none.
	Approving *SourceProposalApproval

	mu   sync.Mutex
	list []LapsedSourceApproval
}

// Add records one lapsed proposal.
func (l *SourceApprovalLapses) Add(p LapsedSourceApproval) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list = append(l.list, p)
}

// All returns the lapsed proposals collected so far.
func (l *SourceApprovalLapses) All() []LapsedSourceApproval {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]LapsedSourceApproval(nil), l.list...)
}

type sourceApprovalLapsesKey struct{}

// WithSourceApprovalLapses returns ctx carrying l, which the store's block
// writes add each proposal they lapse to.
func WithSourceApprovalLapses(ctx context.Context, l *SourceApprovalLapses) context.Context {
	return context.WithValue(ctx, sourceApprovalLapsesKey{}, l)
}

// SourceApprovalLapsesFrom returns the collector ctx carries, or nil.
func SourceApprovalLapsesFrom(ctx context.Context) *SourceApprovalLapses {
	l, _ := ctx.Value(sourceApprovalLapsesKey{}).(*SourceApprovalLapses)
	return l
}
