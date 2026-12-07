package termslog

import (
	"context"
	"fmt"
	"slices"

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

// JudgeBatch judges the governed operations of ops, which pushedBy is about
// to store in a project, against the log as r reads it, and returns the
// objects that record the judgement: a judgement naming each, and a verdict
// segment naming the refused ones. It serves a store that offers no
// transaction to judge on (RecordVerdicts). The caller stores the operations
// first and then these objects, as the server's own (platstore.ServerPusher): should the
// second write fail, the operations stand unjudged, which folds them as
// suggestions, never as admitted. It judges each
// operation in its project alone; the workspace-wide rules RecordVerdicts
// adds govern the read models only a PostgreSQL store keeps.
//
// denied names operations the request that stores them may not make by its
// own permissions, such as a token narrower than its member's role: the
// judgement demotes each, whatever the member's role allows.
func JudgeBatch(ctx context.Context, r ObjectReader, g *Gate, projectID string, key workspace.ProjectKey, pushedBy platstore.Pusher, ops []workspace.Op, denied map[string]bool) ([]platstore.ContextObject, error) {
	if g == nil || !slices.ContainsFunc(ops, func(op workspace.Op) bool { return needsJudgement(Entry{Op: op, PushedBy: pushedBy}) }) {
		return nil, nil
	}
	entries, err := ReadProjectLog(ctx, r, projectID, key)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]workspace.Op, len(entries)+len(ops))
	latest := ""
	for _, e := range entries {
		byID[e.Op.ID] = e.Op
		latest = max(latest, e.Op.ID)
	}
	for _, op := range ops {
		byID[op.ID] = op
		latest = max(latest, op.ID)
	}
	perm, wsPerm := g.cachedPermissions(ctx, projectID)
	var judged, demoted []string
	for _, op := range ops {
		e := Entry{Op: op, PushedBy: pushedBy}
		if !needsJudgement(e) {
			continue
		}
		refused, err := g.refuses(e, byID, perm, wsPerm)
		if err != nil {
			return nil, fmt.Errorf("termslog: decide operation %s: %w", workspace.ShortOpID(op.ID), err)
		}
		refused = refused || denied[op.ID]
		judged = append(judged, op.ID)
		if refused {
			demoted = append(demoted, op.ID)
		}
	}
	if len(judged) == 0 {
		return nil, nil
	}
	obj, err := admission.JudgementObject(judged)
	if err != nil {
		return nil, err
	}
	out := []platstore.ContextObject{obj}
	if len(demoted) > 0 {
		seg, err := admission.VerdictSegment(key, latest, demoted)
		if err != nil {
			return nil, err
		}
		out = append(out, seg)
	}
	return out, nil
}
