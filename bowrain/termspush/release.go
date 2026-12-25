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
// read on tx. It leaves out what is in force already, and is nil when nothing
// is left for a reviewer to decide (admission.Undecided). A push proposes it in
// its change-set (Params.Release), whose merge puts it in force.
func WaitingRelease(ctx context.Context, tx platstore.ContextTx, project admission.Project, sender string) (*knowledge.LogReleasePayload, error) {
	ids, err := admission.WaitingFrom(ctx, tx, project, sender)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	ids, diffs, err := admission.Undecided(ctx, tx, project, ids)
	if err != nil || len(diffs) == 0 {
		return nil, err
	}
	return &knowledge.LogReleasePayload{
		ProjectID: project.ID, Ops: ids, Digest: admission.ChangeDigest(diffs), Changes: releaseChanges(diffs), Terms: true,
	}, nil
}

// ReleaseNow is r with what its operations change now, and whether whoever
// approved r was shown all of that. They were when it is what r lists.
//
// A release from before an approval wrote the terms of a rule (Terms) lists the
// rule without them. There a term counts as shown when a rule in the list states
// it (admission.Difference.Stated).
func ReleaseNow(ctx context.Context, tx platstore.ContextTx, project admission.Project, r knowledge.LogReleasePayload) (now knowledge.LogReleasePayload, shown bool, err error) {
	diffs, err := admission.Changes(ctx, tx, project, r.Ops)
	if err != nil {
		return r, false, err
	}
	now = r
	now.Digest, now.Changes, now.Terms = admission.ChangeDigest(diffs), releaseChanges(diffs), true
	if r.Terms {
		return now, now.Digest == r.Digest, nil
	}
	fresh, gone := ChangedSince(r, now)
	return now, len(fresh)+len(gone) == 0, nil
}

// ChangedSince compares what the release r lists with what it does now: what a
// reviewer of r was not shown, and what it no longer does. The rule that states a
// term is among what it does now, so it counts as not shown where r lacks it.
func ChangedSince(r, now knowledge.LogReleasePayload) (fresh, gone []knowledge.LogReleaseChange) {
	// says is c as r lists it, without the mark.
	says := func(c knowledge.LogReleaseChange) knowledge.LogReleaseChange {
		c.Stated = false
		if !r.Terms {
			c.Before = admission.EarlierRule(admission.RuleKind(c.Kind), c.Before)
			c.After = admission.EarlierRule(admission.RuleKind(c.Kind), c.After)
		}
		return c
	}
	listed := map[knowledge.LogReleaseChange]bool{}
	for _, was := range r.Changes {
		listed[says(was)] = true
	}
	stands := map[knowledge.LogReleaseChange]bool{}
	for _, is := range now.Changes {
		stands[says(is)] = true
		if !listed[says(is)] && (r.Terms || !is.Stated) {
			fresh = append(fresh, is)
		}
	}
	for _, was := range r.Changes {
		if !stands[says(was)] {
			gone = append(gone, was)
		}
	}
	return fresh, gone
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

// InEffect names the governed rules a push changed without another member's
// approval, because its sender owns the workspace and nobody else could give it
// (contextop.Judged.Alone), as a change that waits names them.
func InEffect(ctx context.Context, tx platstore.ContextTx, project admission.Project, judged contextop.Judged) ([]string, error) {
	if len(judged.Alone) == 0 {
		return nil, nil
	}
	diffs, err := admission.ChangedBy(ctx, tx, project, judged.Alone)
	if err != nil {
		return nil, err
	}
	return waitingNames(releaseChanges(diffs)), nil
}

// releaseChanges is diffs as a release records them.
func releaseChanges(diffs []admission.Difference) []knowledge.LogReleaseChange {
	var out []knowledge.LogReleaseChange
	for _, d := range diffs {
		out = append(out, knowledge.LogReleaseChange{
			Kind: string(d.Key.Kind), ID: d.Key.ID, Locale: d.Key.Locale, Text: d.Text(), Before: d.Before, After: d.After, Stated: d.Stated,
		})
	}
	return out
}
