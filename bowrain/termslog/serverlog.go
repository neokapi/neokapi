package termslog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// The server's log, read through the review gate. Every reader of a project's
// log on the server reads it through ReadProjectLog and Gate.Admit: the terms
// read model, the governing context it resolves, the decision context, impact
// and navigation. A store write its pusher could not make is applied nowhere.
// It is a suggestion, listed beside the log, or nothing.

// Entry is one operation of a project's log with where the server accepted
// it (admission.Entry).
type Entry = admission.Entry

// ObjectReader reads a project's context objects (admission.ObjectReader).
type ObjectReader = admission.ObjectReader

// ReadProjectLog reads a project's log (admission.ReadProjectLog).
func ReadProjectLog(ctx context.Context, r ObjectReader, projectID string, key workspace.ProjectKey) ([]Entry, error) {
	return admission.ReadProjectLog(ctx, r, projectID, key)
}

// Gate is the review gate over a project's log: the one policy function
// applied to each store write's attributed actor, with that member's
// permission where the write lands.
type Gate struct {
	// Project resolves a member's permissions on a project.
	Project Permissions
	// Workspace resolves a member's permissions on the workspace, which a
	// widening needs, since it lands in every project.
	Workspace WorkspacePermissions
	// Principals resolves the principal a write's stamp names, which
	// admission judges a write by when its context carries none.
	Principals Principals
	// Unguarded is the gate of a server with no members to resolve
	// permissions for (no auth store): the route that accepted a write is all
	// the authority there is, so a person's write is admitted. A tool's
	// write, and one no member pushed that the server did not write itself,
	// are still refused.
	Unguarded bool
}

// gatedStore reports whether an operation of rule writes a store the gate
// governs: a judged kind outside the context ledger (terms, voice profiles,
// widened rules).
func gatedStore(rule contextop.KindRule) bool {
	return rule.Judged() && !rule.Context()
}

// gated reports whether an operation kind writes a store the gate governs.
func gated(kind string) bool {
	rule, err := contextop.RuleOf(kind)
	return err == nil && gatedStore(rule)
}

// Admit splits a project's log into the operations that take effect and the
// suggestions: store writes the gate refused that no admitted keep or drop
// has resolved. A governed context operation the gate refused, and a verdict
// read from anywhere but the server's own segment, take no effect. Other
// operations pass as they are.
//
// The gate judges an operation once, when the server accepts it, and records
// the judgement (ReadJudged) and each refusal as a verdict (admission.Admit).
// Admit reads those records and resolves no permission, so a later change of
// role never changes what an earlier operation did. It fails closed: a
// governed operation takes effect only once a judgement names it and no
// verdict does, wherever it was stored and whoever stored it. The server's
// mark on a segment grants nothing beyond the closed set of system writes
// (admission.SystemWrite); a governed operation no member pushed takes effect
// nowhere.
func (g *Gate) Admit(entries []Entry, judged map[string]bool) (admitted []Entry, suggestions []workspace.Op) {
	var verdicts []workspace.Op
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict && trustedVerdict(e) {
			verdicts = append(verdicts, e.Op)
		}
	}
	demoted := workspace.Demoted(verdicts)
	pending := map[string]workspace.Op{}
	resolved := map[string]bool{}
	var order []string
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict {
			if trustedVerdict(e) {
				admitted = append(admitted, e)
			}
			continue
		}
		// An operation under the server's mark outside the closed set of
		// system writes (a seed recorded before the server stopped seeding)
		// is nobody's write: it takes no effect and suggests nothing.
		if e.PushedBy.Server && !admission.SystemWrite(e) {
			continue
		}
		refused := demoted[e.Op.ID] || (!judged[e.Op.ID] && (unattributed(e) || needsJudgement(e)))
		if !gated(e.Op.Kind) {
			if !refused {
				admitted = append(admitted, e)
			}
			continue
		}
		if refused {
			pending[e.Op.ID] = e.Op
			order = append(order, e.Op.ID)
			continue
		}
		admitted = append(admitted, e)
		if cause, ok := resolves(e.Op); ok {
			delete(pending, cause)
			resolved[cause] = true
		}
	}
	for _, id := range order {
		op, ok := pending[id]
		if !ok {
			continue
		}
		// A keep or a drop that waits as a suggestion of its own is moot once
		// a person decided the suggestion it names.
		if cause, ok := resolves(op); ok && resolved[cause] {
			continue
		}
		suggestions = append(suggestions, op)
	}
	return admitted, suggestions
}

// unattributed reports a governed operation (a store write or a governed
// context operation) no member pushed: a claim token's push, one stored
// before pushes were stamped, or one the server stored on its own account. It
// takes effect only through a judgement admission recorded for it.
func unattributed(e Entry) bool {
	return Governed(e.Op) && e.PushedBy.UserID == ""
}

// admits decides one store write. An operation no member pushed is refused,
// the server's own included: no store write is a system write.
func (g *Gate) admits(e Entry, rule contextop.KindRule, perm, wsPerm permissionFunc) (bool, error) {
	if e.PushedBy.UserID == "" {
		return false, nil
	}
	actor := contextop.Actor{Kind: contextop.ActorPerson, Name: e.PushedBy.UserID}
	if e.PushedBy.Tool != "" {
		actor = contextop.Actor{Kind: contextop.ActorTool, Name: e.PushedBy.Tool, OnBehalfOf: e.PushedBy.UserID}
	}
	// A store write is a direct edit; one that lands in every project
	// widens too.
	if contextop.PersonDecides(contextop.Transition{Actor: actor, Kind: contextop.KindEdit, Widening: rule.Reach == contextop.ReachWorkspace}) != nil {
		return false, nil
	}
	if e.PushedBy.UserID == "" {
		return false, nil
	}
	need, ok := NeedPermission(rule.Need)
	if !ok {
		return false, nil
	}
	return reachPermission(rule, perm, wsPerm)(e.PushedBy, need)
}

// resolves names the suggestion an operation keeps or drops.
func resolves(op workspace.Op) (string, bool) {
	var body struct {
		Origin projector.Origin `json:"origin"`
	}
	if json.Unmarshal(op.Payload, &body) != nil {
		return "", false
	}
	if body.Origin.By != projector.OriginKeep && body.Origin.By != projector.OriginDrop {
		return "", false
	}
	return body.Origin.Cause, body.Origin.Cause != ""
}

// GatedReader is a project's log as the gate admitted it, for every fold the
// server runs over it: a store write the gate refused is not in it.
func GatedReader(r ObjectReader, projectID string, admitted []Entry) projector.LogReader {
	ops := make([]workspace.Op, 0, len(admitted))
	for _, e := range admitted {
		ops = append(ops, e.Op)
	}
	workspace.SortOps(ops)
	for i := range ops {
		ops[i].Seq = int64(i + 1)
	}
	return &gatedLog{ops: ops, r: r, project: projectID}
}

type gatedLog struct {
	ops     []workspace.Op
	r       ObjectReader
	project string
}

func (m *gatedLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	var out []workspace.Op
	for _, op := range m.ops {
		if op.Seq <= q.After ||
			(q.KindPrefix != "" && !strings.HasPrefix(op.Kind, q.KindPrefix)) ||
			(q.Project != "" && op.Project != q.Project) ||
			(q.Subject != "" && op.Subject != q.Subject) {
			continue
		}
		out = append(out, op)
		if q.Limit > 0 && len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

func (m *gatedLog) Blob(ctx context.Context, digest string) ([]byte, error) {
	obj, err := m.r.GetContextObject(ctx, m.project, workspace.BlobObjectName(digest))
	if errors.Is(err, platstore.ErrNoContextObject) {
		return nil, fmt.Errorf("%w: %s", workspace.ErrNoBlob, digest)
	}
	if err != nil {
		return nil, err
	}
	return obj.Data, nil
}
