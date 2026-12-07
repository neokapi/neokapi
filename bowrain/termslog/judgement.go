package termslog

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// Judgements. The review gate judges a governed operation once, when the
// server accepts it, and records that it did: a judgement object names every
// operation judged, admitted or refused, and a verdict in the log names the
// refused ones. A judgement is kept beside the log (bstore.JudgedDir), where
// no route reaches it, so a checkout neither pulls nor pushes one; the
// verdicts it pulls are what it needs.
//
// A governed operation the server did not write itself takes effect only once
// a judgement names it and no verdict does. Until then it is a suggestion.

// Governed reports whether an operation is one the review gate decides: a
// kind the registry marks judged (contextop.KindRule.Judged), a write to a
// governed store or a governed context operation.
func Governed(op workspace.Op) bool {
	rule, err := contextop.RuleOf(op.Kind)
	return err == nil && rule.Judged()
}

// needsJudgement reports a governed operation the server did not write
// itself.
func needsJudgement(e Entry) bool {
	return Governed(e.Op) && !e.ServerAuthored()
}

// ReadJudged reads the governed operations of a project the gate has
// admitted (admission.ReadJudged).
func ReadJudged(ctx context.Context, r ObjectReader, projectID string) (map[string]bool, error) {
	return admission.ReadJudged(ctx, r, projectID)
}

// writeJudgement records, on q, that the gate judged ids in a project.
func writeJudgement(ctx context.Context, q storage.Runner, projectID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	obj, err := admission.JudgementObject(ids)
	if err != nil {
		return err
	}
	if _, err := bstore.PutContextObjectsOn(ctx, q, projectID, platstore.ServerPusher(), []platstore.ContextObject{obj}); err != nil {
		return fmt.Errorf("termslog: record the judgement in project %s: %w", projectID, err)
	}
	return nil
}
