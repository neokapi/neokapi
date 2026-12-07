package termslog

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/partjoin"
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

// judgementPayload is a judgement object: the operations it names.
type judgementPayload struct {
	Judged []string `json:"judged"`
}

// Governed reports whether an operation is one the review gate decides: a
// kind the registry marks judged (contextop.KindRule.Judged), a write to a
// governed store or a governed context operation.
func Governed(op workspace.Op) bool {
	rule, err := contextop.RuleOf(op.Kind)
	return err == nil && rule.Judged()
}

// serverAuthored reports an operation the server wrote itself: in its own
// segment, marked as the server's own (platstore.ServerPusher). It needs no
// judgement. The segment's name alone marks nothing: no push may write under
// the server's writer name, and a store refuses the server's mark on a put
// outside the server's own segments.
func serverAuthored(e Entry) bool {
	return e.PushedBy.Server && e.Writer == Writer
}

// needsJudgement reports a governed operation the server did not write
// itself.
func needsJudgement(e Entry) bool {
	return Governed(e.Op) && !serverAuthored(e)
}

// judgementCache holds decoded judgements by project and name. A judgement is
// never replaced.
var judgementCache sync.Map

// ReadJudged reads the operations of a project the gate has judged: the union
// of its judgement objects. A judgement counts only as the server wrote it,
// marked as the server's own.
func ReadJudged(ctx context.Context, r ObjectReader, projectID string) (map[string]bool, error) {
	names, err := r.ListContextObjects(ctx, projectID, bstore.JudgedDir)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, name := range names {
		ck := partjoin.NUL(projectID, name)
		ids, ok := judgementCache.Load(ck)
		if !ok {
			obj, err := r.GetContextObject(ctx, projectID, name)
			if err != nil {
				return nil, err
			}
			var body judgementPayload
			if obj.PushedBy != platstore.ServerPusher() || json.Unmarshal(obj.Data, &body) != nil {
				body.Judged = nil
			}
			judgementCache.Store(ck, body.Judged)
			ids = body.Judged
		}
		for _, id := range ids.([]string) {
			out[id] = true
		}
	}
	return out, nil
}

// writeJudgement records, on q, that the gate judged ids in a project.
func writeJudgement(ctx context.Context, q storage.Runner, projectID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	obj, err := judgementObject(ids)
	if err != nil {
		return err
	}
	if _, err := bstore.PutContextObjectsOn(ctx, q, projectID, platstore.ServerPusher(), []platstore.ContextObject{obj}); err != nil {
		return fmt.Errorf("termslog: record the judgement in project %s: %w", projectID, err)
	}
	return nil
}

// judgementObject is the judgement object naming ids.
func judgementObject(ids []string) (platstore.ContextObject, error) {
	judged := slices.Clone(ids)
	slices.Sort(judged)
	data, err := json.Marshal(judgementPayload{Judged: slices.Compact(judged)})
	if err != nil {
		return platstore.ContextObject{}, err
	}
	return platstore.ContextObject{Name: bstore.JudgementObjectName(workspace.NewOpID(time.Now().UTC(), "")), Data: data}, nil
}

// verdictSegment is the server's segment holding one verdict that demotes
// ids, named after latest, the newest operation the log holds.
func verdictSegment(key workspace.ProjectKey, latest string, ids []string) (platstore.ContextObject, error) {
	now := time.Now().UTC()
	op, err := workspace.GateVerdict(key, now, ids)
	if err != nil {
		return platstore.ContextObject{}, err
	}
	op.ID = workspace.NewOpID(now, latest)
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	if err != nil {
		return platstore.ContextObject{}, err
	}
	return platstore.ContextObject{Name: workspace.SegmentName(Writer, op.ID), Data: data}, nil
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
	obj, err := judgementObject(judged)
	if err != nil {
		return nil, err
	}
	out := []platstore.ContextObject{obj}
	if len(demoted) > 0 {
		seg, err := verdictSegment(key, latest, demoted)
		if err != nil {
			return nil, err
		}
		out = append(out, seg)
	}
	return out, nil
}
