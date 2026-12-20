package store

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/terms/termtypes"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// ProposedByProperty is the concept property naming the identity that filed
// a term candidate (termcandidate.PropProposedBy).
const ProposedByProperty = "proposed_by"

// ProjectsProperty is the concept property naming the projects a concept is
// limited to, project ids joined with commas (termscope.PropProjects).
const ProjectsProperty = "project_id"

// RequestedByProperty is the concept property naming the members whose scan
// requests filed a candidate, member ids joined with commas. Only a scan
// filing sets it, and the context deck believes it only on a concept the log
// shows no one but the scan wrote.
const RequestedByProperty = "scan_requested_by"

// ScanIdentity is the identity the context scan files its candidates under:
// a tool identity whose name no token may carry (platauth.ScanToolName).
const ScanIdentity = platauth.ToolIdentityPrefix + platauth.ScanToolName

// CorrectionsIdentity is the identity the server files a word rule under when
// a voice profile's repeated corrections pass its threshold
// (platauth.CorrectionsToolName). The rule is a candidate like the scan's:
// every term proposed, in force only when a person keeps it.
const CorrectionsIdentity = platauth.ToolIdentityPrefix + platauth.CorrectionsToolName

// AvoidTermProperty is the concept property of a word-rule candidate naming
// its term to avoid: the term a keep makes forbidden, beside the replacement
// it makes preferred.
const AvoidTermProperty = "rule_avoid"

// Filer reports whether an identity is one the server files candidates under
// on its own account (ScanIdentity, CorrectionsIdentity).
func Filer(identity string) bool {
	return identity == ScanIdentity || identity == CorrectionsIdentity
}

// SystemOp reports whether an operation is a system write: of a system kind
// (SystemOpKind), and for a terms write, a scan filing (IsScanFiling).
func SystemOp(op workspace.Op) bool {
	if !SystemOpKind(op.Kind) {
		return false
	}
	return op.Kind != projector.KindTerms || IsScanFiling(op)
}

// IsScanFiling reports whether a terms write is a filing the server makes on
// its own account: it puts only candidates, each term of them proposed and a
// filer (Filer: the context scan or the corrections loop) named as proposer,
// and removes nothing.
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
	project := ""
	for _, cp := range change.PutConcepts {
		if !Filer(cp.Properties[ProposedByProperty]) || !AllProposed(cp) {
			return false
		}
		// A candidate is limited to the one project it was found in.
		ps := ConceptProjects(cp)
		if len(ps) != 1 || (project != "" && ps[0] != project) {
			return false
		}
		project = ps[0]
	}
	return true
}

// IsScanFilingIn reports a scan filing (IsScanFiling) whose candidates are
// limited to projectID, the project whose log records it.
func IsScanFilingIn(op workspace.Op, projectID string) bool {
	if projectID == "" || !IsScanFiling(op) {
		return false
	}
	change, err := projector.InlineTermsChangeOf(op)
	if err != nil {
		return false
	}
	for _, cp := range change.PutConcepts {
		if ps := ConceptProjects(cp); len(ps) != 1 || ps[0] != projectID {
			return false
		}
	}
	return true
}

// ConceptProjects are the ids of the projects a concept is limited to,
// sorted, nil for a concept of the whole workspace. It reads the concept's
// ProjectID and ProjectsProperty both, so a concept means the same thing in
// either store.
func ConceptProjects(cp termtypes.Concept) []string {
	var out []string
	if p := strings.TrimSpace(cp.ProjectID); p != "" {
		out = append(out, p)
	}
	for p := range strings.SplitSeq(cp.Properties[ProjectsProperty], ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// AllProposed reports a concept with terms, every one of them proposed.
func AllProposed(cp termtypes.Concept) bool {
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
