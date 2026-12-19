package termspush

import (
	"context"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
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
	out := &knowledge.LogReleasePayload{ProjectID: project.ID, Ops: ids, Digest: admission.ChangeDigest(diffs)}
	for _, d := range diffs {
		out.Changes = append(out.Changes, knowledge.LogReleaseChange{
			Kind: string(d.Key.Kind), ID: d.Key.ID, Locale: d.Key.Locale, Text: d.Key.Text, Before: d.Before, After: d.After,
		})
	}
	return out, nil
}
