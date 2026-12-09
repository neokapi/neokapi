package termslog

import (
	"context"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// Judgements. The review gate judges a governed operation once, when the
// server accepts it, and records that it did: a judgement object names every
// operation judged, admitted or refused, and a verdict in the log names the
// refused ones. A judgement is kept beside the log (bstore.JudgedDir). A
// checkout pulls the judgements with the log (workspace.RemoteJudgedDir) and
// applies them as the server does; no push writes one.
//
// A governed operation takes effect only once a judgement names it and no
// verdict does, whoever stored it. Until then it is a suggestion.

// Governed reports whether an operation is one the review gate decides: a
// kind the registry marks judged (contextop.KindRule.Judged), a write to a
// governed store or a governed context operation.
func Governed(op workspace.Op) bool {
	rule, err := contextop.RuleOf(op.Kind)
	return err == nil && rule.Judged()
}

// ReadJudged reads the governed operations of a project the gate has
// admitted (admission.ReadJudged).
func ReadJudged(ctx context.Context, r ObjectReader, projectID string) (map[string]bool, error) {
	return admission.ReadJudged(ctx, r, projectID)
}
