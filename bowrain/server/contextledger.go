package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	coreobserve "github.com/neokapi/neokapi/core/observe"
	"github.com/neokapi/neokapi/core/workspace"
)

// contextLedgerWriter is the writer id the server's segments are named under
// (workspace.SegmentName), beside the writer ids of the machines that push.
const contextLedgerWriter = platstore.ServerWriter

// ErrNoContextKey reports a write to the context ledger of a project whose
// context no push has bound to a project key yet.
var ErrNoContextKey = errors.New("the project's context has no project key yet: push it from kapi first")

// ContextLedger returns the context ledger of a project, read from its
// context objects and written as member. Every operation the ledger records
// carries the member as its actor, a person under the member's name (ledgerName),
// whatever actor the caller filled in; a member acting through a tool token
// is the tool, on behalf of the member, and the policy then refuses it every
// governing operation. A governing operation (a keep, a drop, an edit) is
// refused with ErrOutsideReach unless the member holds PermManageTerms at
// every point it governs.
func (s *Server) ContextLedger(ctx context.Context, projectID string, member LedgerMember) (*contextop.Ledger, error) {
	objects, ok := s.contextObjects()
	if !ok {
		return nil, errors.New("context objects not configured")
	}
	actor := optypes.Actor{Kind: optypes.ActorPerson, Name: s.ledgerName(ctx, member.UserID)}
	if member.Tool != "" {
		actor = optypes.Actor{Kind: optypes.ActorTool, Name: member.Tool, OnBehalfOf: actor.Name}
	}
	log := &contextLog{
		objects: objects,
		cache:   s.contextLogs.project(projectID),
		project: projectID,
		actor:   actor,
		member:  member,
		nameOf:  s.ledgerName,
	}
	return contextop.NewLedger(log, contextop.AdmissionDecides), nil
}

// ContextSettler returns the context ledger a project is settled through
// (contextop.Ledger.Settle). Every operation it records carries
// contextop.SettleActor, the tool settling acts as, which the server sets
// itself; no caller names it. Settling is a system write: it is recorded as
// the system principal (principal.SystemOf) under the server's mark, and
// admission admits only a settling that follows from the log, one Settle
// records over the operations the log holds (contextop.FollowsFromLog). It
// holds no permission beyond that.
func (s *Server) ContextSettler(projectID string) (*contextop.Ledger, error) {
	objects, ok := s.contextObjects()
	if !ok {
		return nil, errors.New("context objects not configured")
	}
	system := principal.SystemOf(projectID)
	log := &contextLog{
		objects: objects,
		cache:   s.contextLogs.project(projectID),
		project: projectID,
		actor:   contextop.SettleActor,
		member:  LedgerMember{Principal: &system},
		nameOf:  s.ledgerName,
	}
	return contextop.NewLedger(log, contextop.AdmissionDecides), nil
}

// contextLog is a project's operation log (contextop.Log) over its context
// objects: the segments under log/ that the machines sharing the project
// pushed and the server wrote.
type contextLog struct {
	objects platstore.ContextObjectStore
	cache   *projectContextLog
	project string
	// actor is stamped on every context operation Record writes.
	actor optypes.Actor
	// member is who writes: the segments Record writes are stamped with the
	// member's id, and a governing operation is checked against the member's
	// permissions and reach.
	member LedgerMember
	// nameOf is the name a member is shown by. A context operation by a
	// person with no name is read as by the member who pushed its segment,
	// under this name.
	nameOf func(ctx context.Context, userID string) string
	// onJudged, when set, is told what admission decided about each segment
	// Record writes.
	onJudged func(contextop.Judged)
	// inTx, when set, runs the append on a transaction that also does what
	// depends on it (Server.withTerms).
	inTx contextTx
	// also are further projects whose logs get what Record writes, under the
	// same ids. It is one answer: it stands or falls together in all of them.
	also []admission.Project
}

// contextTx runs a function on a transaction of the logs.
type contextTx func(ctx context.Context, fn func(ctx context.Context, tx platstore.ContextTx) error) error

var _ contextop.Log = (*contextLog)(nil)

// Select implements contextop.Log. It returns the operations of every
// segment under log/ that decodes as operations of the project's key, merged
// in id order and numbered from 1 in that order (Op.Seq), less those the
// query leaves out.
//
// A context operation whose actor is a person, named or not, is returned
// under the name of the member who pushed its segment in person. The name a
// client records is free text (a checkout records its git identity), so it
// never says which member did the work: the segment's stamp does. Every
// context operation of a segment a tool
// pushed is returned as the tool's, on behalf of the member who issued its
// token, whatever actor the client wrote. The log itself holds the operation
// as it was pushed, so a later push of the same operation still matches it.
func (l *contextLog) Select(ctx context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	_, ops, pushers, verdicts, err := l.cache.readVerdicts(ctx, l.objects, l.project)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	nameOf := func(userID string) string {
		name, ok := names[userID]
		if !ok && l.nameOf != nil {
			name = l.nameOf(ctx, userID)
			names[userID] = name
		}
		return name
	}
	decidedBy := deciders(ops, verdicts)
	out := []workspace.Op{}
	for _, op := range ops {
		if op.Seq <= q.After ||
			(q.KindPrefix != "" && !strings.HasPrefix(op.Kind, q.KindPrefix)) ||
			(q.Project != "" && op.Project != q.Project) ||
			(q.Subject != "" && op.Subject != q.Subject) {
			continue
		}
		// A verdict counts only as the server wrote it: an operation of a
		// segment under the server's writer name that carries the server's
		// mark. A push refuses one, and one that reached the log another way
		// is read as nothing, whatever other segment repeats its id.
		if op.Kind == workspace.OpGateVerdict && !verdicts[op.ID] {
			continue
		}
		if pusher := pushers[op.ID]; pusher.UserID != "" && strings.HasPrefix(op.Kind, contextop.OpKindPrefix) {
			switch {
			case pusher.Tool != "":
				op.Payload = actAsTool(op.Payload, pusher.Tool, func() string { return nameOf(pusher.UserID) })
			case l.nameOf != nil:
				op.Payload = personAsPusher(op.Payload, func() string { return nameOf(pusher.UserID) })
			}
		}
		if by := decidedBy[op.ID]; by != "" && strings.HasPrefix(op.Kind, contextop.OpKindPrefix) {
			op.Payload = decidedAs(op.Payload, by, nameOf(by))
		}
		out = append(out, op)
		if q.Limit > 0 && len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

// Record implements contextop.Log. The operations the log does not hold
// already, by id or by content address, are written as one new segment,
// log/bowrain/<first-op-id>.jsonl, under the project's key; an operation it
// holds is returned as held. Each context operation is stamped with the log's
// actor.
func (l *contextLog) Record(ctx context.Context, ops ...workspace.Op) ([]workspace.Op, error) {
	key, held, err := l.cache.read(ctx, l.objects, l.project)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, ErrNoContextKey
	}
	byID := make(map[string]workspace.Op, len(held))
	byAddress := map[string]workspace.Op{}
	after := ""
	for _, op := range held {
		byID[op.ID] = op
		if op.Address != "" {
			byAddress[op.Address] = op
		}
		after = max(after, op.ID)
	}
	now := time.Now().UTC()
	out := make([]workspace.Op, len(ops))
	// again are the operations the log holds already: admission reinstates
	// one that stands as a suggestion when the member may make it, since a
	// judgement is upgraded, never downgraded.
	var fresh, again []workspace.Op
	for i, op := range ops {
		if op.Kind == "" {
			return nil, errors.New("record a context operation: the operation has no kind")
		}
		switch op.Project {
		case "":
			op.Project = key
		case key:
		default:
			return nil, fmt.Errorf("record a context operation: an operation of project %q, not %q", op.Project, key)
		}
		if h, ok := byID[op.ID]; ok && op.ID != "" {
			out[i] = h
			again = append(again, h)
			continue
		}
		if h, ok := byAddress[op.Address]; ok && op.Address != "" {
			out[i] = h
			again = append(again, h)
			continue
		}
		if op.ID != "" && !workspace.ValidOpID(op.ID) {
			return nil, fmt.Errorf("record a context operation: %q is not an operation id", op.ID)
		}
		// A kind the registry does not list, or one only the server's
		// verdict path records, is refused.
		if rule, err := contextop.RuleOf(op.Kind); err != nil {
			return nil, fmt.Errorf("record a context operation: %w", err)
		} else if rule.System {
			return nil, fmt.Errorf("record a context operation: %s is recorded only by the review gate", op.Kind)
		}
		if strings.HasPrefix(op.Kind, contextop.OpKindPrefix) {
			if op.Payload, err = stampActor(op.Payload, l.actor); err != nil {
				return nil, err
			}
		}
		if op.At.IsZero() {
			op.At = now
		}
		op.At = op.At.UTC()
		if op.ID == "" {
			op.ID = workspace.NewOpID(op.At, after)
		}
		after = max(after, op.ID)
		op.Seq = 0
		byID[op.ID] = op
		if op.Address != "" {
			byAddress[op.Address] = op
		}
		fresh = append(fresh, op)
		out[i] = op
	}
	if len(fresh) == 0 && len(again) == 0 {
		return out, nil
	}
	var objects []platstore.ContextObject
	if len(fresh) > 0 {
		slices.SortFunc(fresh, func(a, b workspace.Op) int { return strings.Compare(a.ID, b.ID) })
		data, err := workspace.EncodeSegment(fresh)
		if err != nil {
			return nil, err
		}
		objects = []platstore.ContextObject{{Name: workspace.SegmentName(contextLedgerWriter, fresh[0].ID), Data: data}}
	}
	if err := l.put(ctx, key, objects, append(fresh, again...)); err != nil {
		return nil, fmt.Errorf("record context operations: %w", err)
	}
	return out, nil
}

// put stores one segment of the log, of the project key the ledger is bound
// to, through admission (admission.Admit),
// which judges each operation by the member's principal and records the
// judgement on the same transaction. A store with no transaction to judge
// on stores nothing (errNoContextTx).
func (l *contextLog) put(ctx context.Context, key workspace.ProjectKey, objects []platstore.ContextObject, ops []workspace.Op) error {
	if len(ops) == 0 {
		return nil
	}
	txs, ok := l.objects.(platstore.ContextTxStore)
	if !ok {
		return errNoContextTx
	}
	// The operations one Record writes are one answer, such as the two
	// sides of a decision: they stand or fall together.
	parts := []admission.Part{{
		Project: admission.Project{ID: l.project, Key: key},
		Batch:   admission.Batch{Ops: ops, Objects: objects, Answer: true},
	}}
	for _, p := range l.also {
		there := slices.Clone(ops)
		for i := range there {
			there[i].Project = p.Key
		}
		parts = append(parts, admission.Part{Project: p, Batch: admission.Batch{Ops: there, Answer: true}})
	}
	run := l.inTx
	if run == nil {
		run = txs.InContextTx
	}
	return run(ctx, func(ctx context.Context, tx platstore.ContextTx) error {
		judged, err := admission.AdmitAnswer(ctx, tx, l.member.admissionPrincipal(l.project), parts)
		if err == nil && l.onJudged != nil {
			l.onJudged(judged[0])
		}
		return err
	})
}

// stampActor sets the actor of a context operation to the log's actor,
// whatever actor the payload names. A payload that names that actor already
// is kept byte for byte, so a settling stays the operation Settle recorded
// over the log (contextop.FollowsFromLog compares its bytes).
func stampActor(payload []byte, actor optypes.Actor) ([]byte, error) {
	body := map[string]json.RawMessage{}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &body); err != nil {
			return nil, fmt.Errorf("record a context operation: the payload is not a JSON object: %w", err)
		}
	}

	if body == nil {
		return nil, errors.New("record a context operation: the payload is not a JSON object")
	}
	stamped, err := json.Marshal(actor)
	if err != nil {
		return nil, err
	}
	if raw, ok := body["actor"]; ok && bytes.Equal(raw, stamped) {
		return payload, nil
	}
	body["actor"] = stamped
	return json.Marshal(body)
}

// personAsPusher returns a context operation's payload with name as its
// actor's name when the actor is a person: one of kind person, or one with no
// kind that carries a name, which admission counts as a person. A person with
// no name gains one, and a named one is renamed. The rest of the actor, such
// as the agent host a person declared, is kept. A payload with an agent or a
// tool as its actor, with no actor, or that does not read as a JSON object is
// returned as it is.
func personAsPusher(payload []byte, name func() string) []byte {
	body := map[string]json.RawMessage{}
	if len(payload) == 0 || json.Unmarshal(payload, &body) != nil {
		return payload
	}
	raw, ok := body["actor"]
	if !ok {
		return payload
	}
	var actor *optypes.Actor
	if json.Unmarshal(raw, &actor) != nil || actor == nil {
		return payload
	}
	if actor.Kind != optypes.ActorPerson && (actor.Kind != "" || actor.Name == "") {
		return payload
	}
	pusher := name()
	if pusher == "" || (actor.Kind == optypes.ActorPerson && actor.Name == pusher) {
		return payload
	}
	actor.Kind, actor.Name = optypes.ActorPerson, pusher
	stamped, err := json.Marshal(actor)
	if err != nil {
		return payload
	}
	body["actor"] = stamped
	out, err := json.Marshal(body)
	if err != nil {
		return payload
	}
	return out
}

// deciders names the member who decided an operation, by operation id, where
// that is not who pushed it. verdicts are the ids of the verdicts the server
// wrote (serverVerdicts); no other verdict counts.
//
// A suggestion a member who may make it pushed again was reinstated
// (admission): the member is who decided it, and the first pusher only
// recorded it. An operation that waited for review is decided by the member
// whose push sent it for review, once another member approves it.
func deciders(ops []workspace.Op, verdicts map[string]bool) map[string]string {
	decidedBy, sentBy := map[string]string{}, map[string]string{}
	for _, op := range ops {
		if op.Kind != workspace.OpGateVerdict || !verdicts[op.ID] {
			continue
		}
		for _, id := range workspace.VerdictDemotes(op) {
			delete(decidedBy, id)
			delete(sentBy, id)
		}
		review, reviewBy := workspace.VerdictReview(op)
		for _, id := range review {
			if reviewBy != "" {
				sentBy[id] = reviewBy
			}
		}
		by := workspace.VerdictReinstatedBy(op)
		for _, id := range workspace.VerdictReinstates(op) {
			switch {
			case by != "":
				decidedBy[id] = by
			case sentBy[id] != "":
				decidedBy[id] = sentBy[id]
			}
		}
	}
	return decidedBy
}

// decidedAs returns a context operation's payload with the member who
// decided it as its actor, and the actor it carried as who recorded it. A
// payload that does not read as a JSON object is returned as it is.
func decidedAs(payload []byte, userID, name string) []byte {
	body := map[string]json.RawMessage{}
	// A payload of null leaves no map to write to.
	if len(payload) == 0 || json.Unmarshal(payload, &body) != nil || body == nil {
		return payload
	}
	if name == "" {
		name = userID
	}
	decider, err := json.Marshal(optypes.Actor{Kind: optypes.ActorPerson, Name: name})
	if err != nil {
		return payload
	}
	if recorder, ok := body["actor"]; ok {
		body["recorded_by"] = recorder
	}
	body["actor"] = decider
	out, err := json.Marshal(body)
	if err != nil {
		return payload
	}
	return out
}

// actAsTool returns a context operation's payload with the tool as its
// actor, on behalf of the member issuer names, whatever actor the payload
// named. A payload that does not read as a JSON object is returned as it is.
func actAsTool(payload []byte, tool string, issuer func() string) []byte {
	body := map[string]json.RawMessage{}
	// A payload of null leaves no map to write to.
	if len(payload) == 0 || json.Unmarshal(payload, &body) != nil || body == nil {
		return payload
	}
	stamped, err := json.Marshal(optypes.Actor{Kind: optypes.ActorTool, Name: tool, OnBehalfOf: issuer()})
	if err != nil {
		return payload
	}
	body["actor"] = stamped
	out, err := json.Marshal(body)
	if err != nil {
		return payload
	}
	return out
}

// contextLogCache holds each project's merged log between requests. The
// zero value is ready to use.
type contextLogCache struct {
	mu       sync.Mutex
	projects map[string]*projectContextLog
	// evictions registers forget with the shared segment cache on first use.
	evictions sync.Once
}

// project returns the cache entry of one project, creating it on first use.
func (c *contextLogCache) project(projectID string) *projectContextLog {
	c.evictions.Do(func() {
		// The registration holds the cache weakly, so a server that is gone
		// drops out of the shared cache's list.
		w := weak.Make(c)
		platstore.LogSegments.OnEvict(func(projectID string) bool {
			c := w.Value()
			if c == nil {
				return false
			}
			c.forget(projectID)
			return true
		})
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.projects == nil {
		c.projects = map[string]*projectContextLog{}
	}
	p, ok := c.projects[projectID]
	if !ok {
		p = &projectContextLog{}
		c.projects[projectID] = p
	}
	return p
}

// forget drops a project's merged log once the shared segment cache dropped
// one of its segments. A reading in progress keeps the entry it holds; the
// next reading builds the merge again in a new one.
func (c *contextLogCache) forget(projectID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.projects, projectID)
}

// projectContextLog is one project's log as last read, keyed by the project
// key and by the names and versions of the segments it was read from. The
// segments themselves are decoded once, in platstore.LogSegments, which every
// reader of the log shares; this entry keeps only their merge. When the
// shared cache drops one of the project's segments, the merge is dropped too
// (contextLogCache.forget), so the merge holds no segment the cache let go.
type projectContextLog struct {
	mu   sync.Mutex
	key  workspace.ProjectKey
	list string
	ops  []workspace.Op
	// pushers names the member who pushed the segment each operation was
	// read from, by operation id.
	pushers map[string]platstore.Pusher
	// verdicts names the verdicts the server wrote, by operation id
	// (serverVerdicts).
	verdicts map[string]bool
}

// readVerdicts is readPushers, with the ids of the verdicts the server wrote
// itself. The maps are shared and read-only.
func (p *projectContextLog) readVerdicts(ctx context.Context, objects platstore.ContextObjectStore, projectID string) (workspace.ProjectKey, []workspace.Op, map[string]platstore.Pusher, map[string]bool, error) {
	key, ops, pushers, err := p.readPushers(ctx, objects, projectID)
	if err != nil {
		return "", nil, nil, nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return key, ops, pushers, p.verdicts, nil
}

// serverVerdicts names each verdict a segment the server wrote holds: a
// segment under the server's writer name that carries the server's mark. The
// decision is the segment's own; another segment holding the same id changes
// nothing.
func serverVerdicts(segments map[string]readSegment) map[string]bool {
	out := map[string]bool{}
	for name, seg := range segments {
		if workspace.SegmentWriter(name) != platstore.ServerWriter || seg.pushedBy != platstore.ServerPusher() {
			continue
		}
		for _, op := range seg.ops {
			if op.Kind == workspace.OpGateVerdict {
				out[op.ID] = true
			}
		}
	}
	return out
}

// readSegment is one segment as it was decoded, and the member who pushed it.
type readSegment struct {
	ops      []workspace.Op
	pushedBy platstore.Pusher
}

// read returns the project's key and its log, merged in id order and numbered
// from 1. The slice is the caller's own.
func (p *projectContextLog) read(ctx context.Context, objects platstore.ContextObjectStore, projectID string) (workspace.ProjectKey, []workspace.Op, error) {
	key, ops, _, err := p.readPushers(ctx, objects, projectID)
	return key, ops, err
}

// readPushers is read, with the member who pushed the segment each operation
// was read from, by operation id. The map is shared and read-only.
func (p *projectContextLog) readPushers(ctx context.Context, objects platstore.ContextObjectStore, projectID string) (workspace.ProjectKey, []workspace.Op, map[string]platstore.Pusher, error) {
	raw, err := objects.ContextKey(ctx, projectID)
	if err != nil {
		return "", nil, nil, err
	}
	key := workspace.ProjectKey(raw)
	versions, err := objects.ContextObjectVersions(ctx, projectID, workspace.RemoteLogDir)
	if err != nil {
		return "", nil, nil, err
	}
	list := platstore.LogListDigest(key, versions)

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ops != nil && p.list == list {
		return key, slices.Clone(p.ops), p.pushers, nil
	}
	segments := make(map[string]readSegment, len(versions))
	if key != "" {
		read, err := platstore.LogSegments.Segments(ctx, objects, projectID, key, versions)
		if err != nil {
			return "", nil, nil, err
		}
		for _, seg := range read {
			segments[seg.Name] = readSegment{ops: seg.Ops, pushedBy: seg.PushedBy}
		}
	}
	_, span := coreobserve.Start(ctx, "context.log", "context log: merge segments")
	p.key, p.list, p.ops = key, list, mergeSegments(segments)
	p.pushers, p.verdicts = segmentPushers(segments), serverVerdicts(segments)
	span.SetAttr("ops", strconv.Itoa(len(p.ops)))
	span.End(nil)
	return key, slices.Clone(p.ops), p.pushers, nil
}

// segmentPushers names who pushed each operation's segment, by operation id:
// the member, or else the server or a claim token. Where two segments hold
// one id, the first in name order that a member pushed names it, as
// mergeSegments keeps that segment's operation; a segment no member pushed
// names only an operation no member's segment holds.
func segmentPushers(segments map[string]readSegment) map[string]platstore.Pusher {
	names := make([]string, 0, len(segments))
	for name := range segments {
		names = append(names, name)
	}
	slices.Sort(names)
	out := map[string]platstore.Pusher{}
	for _, member := range []bool{true, false} {
		for _, name := range names {
			seg := segments[name]
			if (seg.pushedBy.UserID != "") != member || seg.pushedBy.IsZero() {
				continue
			}
			for _, op := range seg.ops {
				if _, ok := out[op.ID]; !ok {
					out[op.ID] = seg.pushedBy
				}
			}
		}
	}
	return out
}

// mergeSegments merges the operations of every segment
// (platstore.MergeLogSegments).
func mergeSegments(segments map[string]readSegment) []workspace.Op {
	ops := make(map[string][]workspace.Op, len(segments))
	for name, seg := range segments {
		ops[name] = seg.ops
	}
	return platstore.MergeLogSegments(ops)
}

// segmentKeys returns the project keys a segment's operations name, in the
// order they first appear. Bytes that are not operations name none.
func segmentKeys(data []byte) []workspace.ProjectKey {
	var keys []workspace.ProjectKey
	for raw := range bytes.SplitSeq(data, []byte("\n")) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var line struct {
			ID      string `json:"id"`
			Project string `json:"project"`
		}
		if json.Unmarshal(raw, &line) != nil || !workspace.ValidOpID(line.ID) || line.Project == "" {
			continue
		}
		if key := workspace.ProjectKey(line.Project); !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}
