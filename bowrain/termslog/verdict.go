package termslog

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Verdicts. When the server accepts an operation the gate refuses, it records
// a verdict (workspace.OpGateVerdict) naming it in its own segment of the
// project's log, in the transaction that stored the operation. Every reader
// of the log, on the server and on each checkout that pulls it, treats a
// named operation as a suggestion.
//
// A verdict counts only as a system write: from the server's own segment,
// marked as the server's own (admission.SystemWrite). A push carrying one is
// refused, and the gate drops one read from any other segment.

// NeedPermission is the server's permission for a need of the kind registry
// (admission.NeedPermission).
func NeedPermission(n contextop.Need) (platauth.Permission, bool) {
	return admission.NeedPermission(n)
}

// SubjectPermission is the permission a decision about a subject of kind
// needs (contextop.SubjectNeed). ok is false for a subject kind the registry
// does not declare, which nobody may decide about.
func SubjectPermission(kind contextop.SubjectKind) (platauth.Permission, bool) {
	need, ok := contextop.SubjectNeed(kind)
	if !ok {
		return 0, false
	}
	return NeedPermission(need)
}

// OpPermission is the permission an operation's author needs, as the log
// holding byID reads (contextop.NeedOf). A kind the registry does not list, a
// subject that cannot be read and a need no permission meets are refused
// with an error. A settings write is refused here: its need depends on the
// names it writes (contextop.SettingRuleOf).
func OpPermission(op workspace.Op, byID map[string]workspace.Op) (platauth.Permission, error) {
	need, err := contextop.NeedOf(op, byID)
	if err != nil {
		return 0, err
	}
	p, ok := NeedPermission(need)
	if !ok {
		return 0, fmt.Errorf("operation %s (%s) needs %q, which no permission meets", workspace.ShortOpID(op.ID), op.Kind, need)
	}
	return p, nil
}

// trustedVerdict reports whether a verdict is a system write: read from the
// server's own segment, marked as the server's own (admission.SystemWrite).
func trustedVerdict(e Entry) bool {
	return admission.SystemWrite(e)
}

// permissionFunc resolves one member's permissions, cached for one reading of
// a log.
type permissionFunc func(by platstore.Pusher) (platauth.Permission, error)

// cachedPermissions returns the gate's project and workspace resolvers for a
// project, cached by member.
func (g *Gate) cachedPermissions(ctx context.Context, projectID string) (perm, wsPerm permissionFunc) {
	type answer struct {
		p   platauth.Permission
		err error
	}
	cache := map[platstore.Pusher]answer{}
	wsCache := map[platstore.Pusher]answer{}
	if g.Unguarded {
		all := func(platstore.Pusher) (platauth.Permission, error) { return platauth.PermAll, nil }
		return all, all
	}
	perm = func(user platstore.Pusher) (platauth.Permission, error) {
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
	wsPerm = func(user platstore.Pusher) (platauth.Permission, error) {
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
// one, and otherwise the member who pushed it. An operation no member pushed
// is refused here: the server's settling is judged at admission as the system
// principal, and stands through the judgement admission recorded for it.
func admitsContext(e Entry, rule contextop.KindRule, byID map[string]workspace.Op, perm, wsPerm permissionFunc) (bool, error) {
	if e.PushedBy.UserID == "" {
		return false, nil
	}
	actor := contextop.Actor{Kind: contextop.ActorPerson, Name: e.PushedBy.UserID}
	if e.PushedBy.Tool != "" {
		actor = contextop.Actor{Kind: contextop.ActorTool, Name: e.PushedBy.Tool, OnBehalfOf: e.PushedBy.UserID}
	} else if named := recordedActor(e.Op); named.Kind != "" && named.Kind != contextop.ActorPerson {
		actor = named
	}
	kind := contextop.Kind(strings.TrimPrefix(rule.Kind, contextop.OpKindPrefix))
	if contextop.PersonDecides(contextop.Transition{Actor: actor, Kind: kind, Widening: kind == contextop.KindWiden}) != nil {
		return false, nil
	}
	if e.PushedBy.UserID == "" {
		return false, nil
	}
	// A subject that cannot be read admits nothing.
	need, err := OpPermission(e.Op, byID)
	if err != nil {
		return false, nil
	}
	return reachPermission(rule, perm, wsPerm)(e.PushedBy, need)
}

// reachPermission checks a member's permission where an operation of rule
// lands. A widened rule (rules.write) lands in every project, so it needs the
// permission on the workspace. Every other operation needs it on the project
// whose log holds it; a voice write's and a shared concept's reach beyond that
// project is judged at acceptance (workspaceReach).
func reachPermission(rule contextop.KindRule, perm, wsPerm permissionFunc) func(user platstore.Pusher, need platauth.Permission) (bool, error) {
	resolve := perm
	if rule.Kind == projector.KindRules {
		resolve = wsPerm
	}
	return func(user platstore.Pusher, need platauth.Permission) (bool, error) {
		p, err := resolve(user)
		return p.Has(need), err
	}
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

// refuses decides whether the gate refuses one operation of a project's log.
// Operations that write no governed store and record no governed context
// operation are never refused.
func (g *Gate) refuses(e Entry, byID map[string]workspace.Op, perm, wsPerm permissionFunc) (bool, error) {
	rule, err := contextop.RuleOf(e.Op.Kind)
	if err != nil {
		// A kind the registry does not list is refused.
		return true, nil
	}
	if gatedStore(rule) {
		ok, err := g.admits(e, rule, perm, wsPerm)
		return !ok, err
	}
	if rule.Context() && rule.Judged() {
		ok, err := admitsContext(e, rule, byID, perm, wsPerm)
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
