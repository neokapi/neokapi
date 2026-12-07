package termslog

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// Verdicts. When the server accepts an operation the gate refuses, it records
// a verdict (workspace.OpGateVerdict) naming it in its own segment of the
// project's log, in the transaction that stored the operation. Every reader
// of the log, on the server and on each checkout that pulls it, treats a
// named operation as a suggestion.
//
// A verdict counts only from the server's own segment, written with no
// pusher. A push carrying one is refused, and the gate drops one read from
// any other segment.

// governedContextKinds are the context operations the gate decides: the ones
// that establish, change or set aside what governs content. What somebody
// saw, a withdrawal of one's own suggestion, an attestation and a check run
// govern nothing; settling (establish) follows from the log and is checked
// when it is pushed.
var governedContextKinds = []contextop.Kind{
	contextop.KindKeep, contextop.KindDrop, contextop.KindImport, contextop.KindEdit,
	contextop.KindWiden, contextop.KindReset,
}

// governedContext reports the context kind an operation records when the
// gate decides it.
func governedContext(op workspace.Op) (contextop.Kind, bool) {
	kind, ok := strings.CutPrefix(op.Kind, contextop.OpKindPrefix)
	if !ok || !slices.Contains(governedContextKinds, contextop.Kind(kind)) {
		return "", false
	}
	return contextop.Kind(kind), true
}

// trustedVerdict reports whether a verdict was read from the server's own
// segment, written with no pusher.
func trustedVerdict(e Entry) bool {
	return e.Writer == Writer && e.PushedBy == (platstore.Pusher{})
}

// permissionFunc resolves one member's permissions, cached for one reading of
// a log.
type permissionFunc func(user string) (platauth.Permission, error)

// cachedPermissions returns the gate's project and workspace resolvers for a
// project, cached by member.
func (g *Gate) cachedPermissions(ctx context.Context, projectID string) (perm, wsPerm permissionFunc) {
	type answer struct {
		p   platauth.Permission
		err error
	}
	cache := map[string]answer{}
	wsCache := map[string]answer{}
	if g.Unguarded {
		all := func(string) (platauth.Permission, error) { return platauth.PermAll, nil }
		return all, all
	}
	perm = func(user string) (platauth.Permission, error) {
		if a, ok := cache[user]; ok {
			return a.p, a.err
		}
		var a answer
		if g.Project != nil {
			a.p, a.err = g.Project(ctx, projectID, user)
		}
		cache[user] = a
		return a.p, a.err
	}
	wsPerm = func(user string) (platauth.Permission, error) {
		if a, ok := wsCache[user]; ok {
			return a.p, a.err
		}
		var a answer
		if g.Workspace != nil {
			a.p, a.err = g.Workspace(ctx, user)
		}
		wsCache[user] = a
		return a.p, a.err
	}
	return perm, wsPerm
}

// admitsContext decides one governed context operation: the one policy
// function (contextop.PersonDecides) applied to its actor, then the
// permission its subject needs on the project. The actor is the tool when a
// tool's token pushed it, the agent or tool the operation names when it names
// one, and otherwise the member who pushed it. An operation with no pusher
// takes effect only from a segment the server wrote itself.
func admitsContext(e Entry, kind contextop.Kind, byID map[string]workspace.Op, perm permissionFunc) (bool, error) {
	if e.PushedBy == (platstore.Pusher{}) {
		return e.Writer == Writer, nil
	}
	actor := contextop.Actor{Kind: contextop.ActorPerson, Name: e.PushedBy.UserID}
	if e.PushedBy.Tool != "" {
		actor = contextop.Actor{Kind: contextop.ActorTool, Name: e.PushedBy.Tool, OnBehalfOf: e.PushedBy.UserID}
	} else if named := recordedActor(e.Op); named.Kind != "" && named.Kind != contextop.ActorPerson {
		actor = named
	}
	if contextop.PersonDecides(contextop.Transition{Actor: actor, Kind: kind, Widening: kind == contextop.KindWiden}) != nil {
		return false, nil
	}
	if e.PushedBy.UserID == "" {
		return false, nil
	}
	p, err := perm(e.PushedBy.UserID)
	if err != nil {
		return false, err
	}
	return p.Has(subjectPermission(e.Op, byID)), nil
}

// recordedActor reads the actor a context operation's payload names.
func recordedActor(op workspace.Op) contextop.Actor {
	var body struct {
		Actor contextop.Actor `json:"actor"`
	}
	if len(op.Payload) > 0 {
		_ = json.Unmarshal(op.Payload, &body)
	}
	return body.Actor
}

// maxTargetHops bounds how far subjectPermission follows a chain of
// operations that act on others.
const maxTargetHops = 8

// subjectPermission is the permission a decision about a context operation's
// subject needs, as the server's routes for that store gate on: a note is
// voice guidance, a memory pair is content memory, and a term rule, or a
// subject that cannot be read, is terms. An operation that acts on another
// decides about what its target holds.
func subjectPermission(op workspace.Op, byID map[string]workspace.Op) platauth.Permission {
	kind, target := subjectOf(op)
	for range maxTargetHops {
		if kind != "" || target == "" {
			break
		}
		t, ok := byID[target]
		if !ok {
			break
		}
		kind, target = subjectOf(t)
	}
	switch kind {
	case contextop.SubjectNote:
		return platauth.PermManageVoice
	case contextop.SubjectMemory:
		return platauth.PermManageMemory
	}
	return platauth.PermManageTerms
}

// subjectOf reads the subject kind and the target a context operation's
// payload carries.
func subjectOf(op workspace.Op) (contextop.SubjectKind, string) {
	var body struct {
		Subject struct {
			Kind contextop.SubjectKind `json:"kind"`
		} `json:"subject"`
		Target string `json:"target"`
	}
	if len(op.Payload) > 0 {
		_ = json.Unmarshal(op.Payload, &body)
	}
	return body.Subject.Kind, body.Target
}

// refuses decides whether the gate refuses one operation of a project's log.
// Operations that write no governed store and record no governed context
// operation are never refused.
func (g *Gate) refuses(e Entry, byID map[string]workspace.Op, perm, wsPerm permissionFunc) (bool, error) {
	if gated(e.Op.Kind) {
		ok, err := g.admits(e, perm, wsPerm)
		return !ok, err
	}
	if kind, ok := governedContext(e.Op); ok {
		ok, err := admitsContext(e, kind, byID, perm)
		return !ok, err
	}
	return false, nil
}

// Refuses reports whether the gate refuses op when pushedBy pushes it to a
// project whose log, with the push, holds byID: what the server will fold the
// operation to once it is stored. A push asks it before it accepts an
// operation its pusher's request could not make.
func (g *Gate) Refuses(ctx context.Context, projectID string, pushedBy platstore.Pusher, op workspace.Op, byID map[string]workspace.Op) (bool, error) {
	perm, wsPerm := g.cachedPermissions(ctx, projectID)
	return g.refuses(Entry{Op: op, PushedBy: pushedBy}, byID, perm, wsPerm)
}

// RecordVerdicts decides the governed operations of a project's log that
// fresh names, as the log reads on q. On q it records a judgement naming each
// operation it decided, and one verdict naming each the gate refuses, in the
// server's own segment. A caller stores the operations on q first, so the
// judgement and the verdict commit with them. It returns how many operations
// the verdict names.
//
// A permission that cannot be resolved fails the call rather than demote the
// operation, since a verdict is never taken back.
//
// A store write needs its permission beyond its own project too, since the
// workspace shares one terms store and one set of voice profiles: a voice
// write needs manage_voice in every bound project of the workspace, and a
// put of a concept needs manage_terms in every project the concept applies
// in. The gate judges this here, once, against the workspace as it stands
// when the write is accepted, and no later fold judges it again.
func RecordVerdicts(ctx context.Context, q storage.Runner, g *Gate, projectID string, fresh []string) (int, error) {
	return recordVerdicts(ctx, q, g, projectID, fresh, nil)
}

// recordVerdicts is RecordVerdicts with the workspace a write reaches read
// once for several projects' verdicts on one write (RecordTerms). A nil wr
// reads it for this call.
func recordVerdicts(ctx context.Context, q storage.Runner, g *Gate, projectID string, fresh []string, wr *workspaceReach) (int, error) {
	if g == nil || len(fresh) == 0 {
		return 0, nil
	}
	reads := bstore.LedgerReadsAt(q)
	if wr == nil {
		wr = &workspaceReach{g: g, q: q}
	}
	raw, err := reads.ContextKey(ctx, projectID)
	if err != nil || raw == "" {
		return 0, err
	}
	key := workspace.ProjectKey(raw)
	entries, err := ReadProjectLog(ctx, reads, projectID, key)
	if err != nil {
		return 0, err
	}
	want := map[string]bool{}
	for _, id := range fresh {
		want[id] = true
	}
	byID := make(map[string]workspace.Op, len(entries))
	latest := ""
	for _, e := range entries {
		byID[e.Op.ID] = e.Op
		latest = max(latest, e.Op.ID)
	}
	perm, wsPerm := g.cachedPermissions(ctx, projectID)
	var judged, demoted []string
	for _, e := range entries {
		if !want[e.Op.ID] || !needsJudgement(e) {
			continue
		}
		refused, err := g.refuses(e, byID, perm, wsPerm)
		if err == nil && !refused {
			refused, err = wr.refuses(ctx, projectID, e)
		}
		if err != nil {
			return 0, fmt.Errorf("termslog: decide operation %s: %w", workspace.ShortOpID(e.Op.ID), err)
		}
		judged = append(judged, e.Op.ID)
		if refused {
			demoted = append(demoted, e.Op.ID)
		}
	}
	// The judgement records that the gate judged each operation, admitted
	// or refused: a governed operation no judgement names takes effect
	// nowhere (Gate.Admit).
	if err := writeJudgement(ctx, q, projectID, judged); err != nil {
		return 0, err
	}
	if len(demoted) == 0 {
		return 0, nil
	}
	now := time.Now().UTC()
	op, err := workspace.GateVerdict(key, now, demoted)
	if err != nil {
		return 0, err
	}
	op.ID = workspace.NewOpID(now, latest)
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	if err != nil {
		return 0, err
	}
	obj := platstore.ContextObject{Name: workspace.SegmentName(Writer, op.ID), Data: data}
	if _, err := bstore.PutContextObjectsOn(ctx, q, projectID, platstore.Pusher{}, []platstore.ContextObject{obj}); err != nil {
		return 0, fmt.Errorf("termslog: record the verdict in project %s: %w", projectID, err)
	}
	return len(demoted), nil
}
