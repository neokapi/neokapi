package store

import (
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// ProposedByProperty is the concept property naming the identity that filed
// a term candidate (termcandidate.PropProposedBy).
const ProposedByProperty = "proposed_by"

// ScanIdentity is the identity the context scan files its candidates under:
// a tool identity whose name no token may carry (platauth.ScanToolName).
const ScanIdentity = platauth.ToolIdentityPrefix + platauth.ScanToolName

// SystemOp reports whether an operation is a system write: of a system kind
// (SystemOpKind), and for a terms write, a scan filing (IsScanFiling).
func SystemOp(op workspace.Op) bool {
	if !SystemOpKind(op.Kind) {
		return false
	}
	return op.Kind != projector.KindTerms || IsScanFiling(op)
}

// IsScanFiling reports whether a terms write is one the context scan makes
// on the server's own account: it puts only candidates the scan files, each
// term of them proposed and the scan named as proposer, and removes nothing.
// The write carries its change in its payload; one that names a blob is not
// a filing.
func IsScanFiling(op workspace.Op) bool {
	if op.Kind != projector.KindTerms {
		return false
	}
	change, err := projector.InlineTermsChangeOf(op)
	if err != nil || len(change.PutConcepts) == 0 || len(change.DeleteConcepts) > 0 ||
		len(change.PutRelations) > 0 || len(change.DeleteRelations) > 0 {
		return false
	}
	for _, cp := range change.PutConcepts {
		if cp.Properties[ProposedByProperty] != ScanIdentity || !AllProposed(cp) {
			return false
		}
	}
	return true
}

// AllProposed reports a concept with terms, every one of them proposed.
func AllProposed(cp terms.Concept) bool {
	if len(cp.Terms) == 0 {
		return false
	}
	for _, t := range cp.Terms {
		if t.Status != model.TermProposed {
			return false
		}
	}
	return true
}
