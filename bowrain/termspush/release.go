package termspush

import (
	"context"
	"slices"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/contextchange"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// WaitingRelease is what of a project's context log waits for review and
// was sent by sender, with what it changes of the governed rules in force,
// read on tx. It is nil when nothing waits. A push proposes it in its
// change-set (Params.Release), whose merge puts it in force.
func WaitingRelease(ctx context.Context, tx platstore.ContextTx, project admission.Project, sender string) (*knowledge.LogReleasePayload, error) {
	ids, err := admission.WaitingFrom(ctx, tx, project, sender)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	diffs, err := admission.Changes(ctx, tx, project, ids)
	if err != nil {
		return nil, err
	}
	return &knowledge.LogReleasePayload{
		ProjectID: project.ID, Ops: ids, Digest: admission.ChangeDigest(diffs), Changes: releaseChanges(diffs),
	}, nil
}

// LeftToReview names the rules a push answered whose answer stands as a
// suggestion, because a change somebody else sent to them waits for review
// (admission.HeldAnswers), each once. judged is what admission decided of
// the push. A rule is named by what it says. An answer about no recorded
// rule, such as a reset or the drop of a suggested term, is named by what
// the changes it leaves waiting would change.
func LeftToReview(ctx context.Context, tx platstore.ContextTx, project admission.Project, judged contextop.Judged) ([]string, error) {
	held := admission.HeldAnswers(judged)
	if len(held) == 0 {
		return nil, nil
	}
	entries, err := admission.ReadProjectLog(ctx, tx, project.ID, project.Key)
	if err != nil {
		return nil, err
	}
	log := slices.Clone(held)
	for _, e := range entries {
		log = append(log, e.Op)
	}
	subjects := contextchange.SubjectsIn(log)
	var names []string
	var unnamed []workspace.Op
	for _, op := range held {
		if subject, ok := subjects(op.ID); ok && subject.Phrase() != "" {
			names = append(names, subject.Phrase())
			continue
		}
		unnamed = append(unnamed, op)
	}
	waiting, err := admission.LeftWaiting(ctx, entries, unnamed)
	if err != nil {
		return nil, err
	}
	if len(waiting) > 0 {
		diffs, err := admission.Changes(ctx, tx, project, waiting)
		if err != nil {
			return nil, err
		}
		names = append(names, waitingNames(releaseChanges(diffs))...)
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// releaseChanges is diffs as a release records them.
func releaseChanges(diffs []admission.Difference) []knowledge.LogReleaseChange {
	var out []knowledge.LogReleaseChange
	for _, d := range diffs {
		out = append(out, knowledge.LogReleaseChange{
			Kind: string(d.Key.Kind), ID: d.Key.ID, Locale: d.Key.Locale, Text: d.Text(), Before: d.Before, After: d.After,
		})
	}
	return out
}
