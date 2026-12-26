package admission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Governed reports whether an operation is one the review gate decides: a
// kind the registry marks judged (contextop.KindRule.Judged), a write to a
// governed store or a governed context operation.
func Governed(op workspace.Op) bool {
	rule, err := contextop.RuleOf(op.Kind)
	return err == nil && rule.Judged()
}

// Gate applies what admission recorded to a project's log: each verdict the
// server wrote and each admitted marker (ReadJudged). It judges nothing and
// resolves no permission: admission judged every operation once, when the
// server accepted it, by the principal that sent it (Admit), and a
// reader only applies that judgement. A later change of role therefore
// changes nothing an earlier operation did.
type Gate struct{}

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
// of their kind has resolved. A governed context operation the gate refused, and a verdict
// read from anywhere but the server's own segment, take no effect. Other
// operations pass as they are.
//
// Admission judges an operation once, when the server accepts it, and
// records an admitted marker (ReadJudged) or a verdict (Admit).
// Admit applies those records and resolves no permission, so a later change
// of role never changes what an earlier operation did. It fails closed: a
// governed operation takes effect only once a marker names it and no verdict
// demotes it, wherever it was stored and whoever stored it. The server's mark
// on a segment grants nothing beyond the closed set of system writes
// (SystemWrite). A checkout pulling the log applies the same
// records the same way (workspace.Sync).
func (g *Gate) Admit(entries []Entry, judged map[string]bool) (admitted []Entry, suggestions []workspace.Op) {
	var verdicts []workspace.Op
	released := map[string]Entry{}
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict && SystemWrite(e) {
			verdicts = append(verdicts, e.Op)
			for _, id := range workspace.VerdictReinstates(e.Op) {
				released[id] = e
			}
		}
	}
	demoted := workspace.Demoted(verdicts)
	pending := map[string]workspace.Op{}
	resolved := map[answer]bool{}
	var order []string
	for _, e := range entries {
		// An operation that waited was accepted when the server released it.
		if r, ok := released[e.Op.ID]; ok {
			e.AcceptedAt, e.Accepted = r.AcceptedAt, r.Accepted
		}
		if e.Op.Kind == workspace.OpGateVerdict {
			if SystemWrite(e) {
				admitted = append(admitted, e)
			}
			continue
		}
		// An operation under the server's mark outside the closed set of
		// system writes (a seed recorded before the server stopped seeding)
		// is nobody's write: it takes no effect and suggests nothing.
		if e.PushedBy.Server && !SystemWrite(e) {
			continue
		}
		// A governed operation takes effect only once its admitted marker
		// names it and no verdict demotes it, whoever stored it.
		refused := demoted[e.Op.ID] || (Governed(e.Op) && !judged[e.Op.ID])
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
			if pending[cause].Kind == e.Op.Kind {
				delete(pending, cause)
			}
			resolved[answer{e.Op.Kind, cause}] = true
		}
	}
	for _, id := range order {
		op, ok := pending[id]
		if !ok {
			continue
		}
		// A keep or a drop that waits as a suggestion of its own is moot once
		// a person decided the suggestion it names.
		if cause, ok := resolves(op); ok && resolved[answer{op.Kind, cause}] {
			continue
		}
		suggestions = append(suggestions, op)
	}
	return admitted, suggestions
}

// answer is a keep or a drop of the suggestion cause by an operation of kind.
// A suggestion is answered by an operation of its own kind, which needed the
// permission its store asks for.
type answer struct{ kind, cause string }

// checkAnswers refuses a keep or a drop among ops, which an append adds to the
// log, that can be no answer: one of another kind than the store write it
// names. A store write that names an operation of the context ledger carries
// out what was decided there, and one that names nothing the log holds answers
// nothing.
func (l *logTx) checkAnswers(ops []workspace.Op) error {
	for _, op := range ops {
		cause, ok := resolves(op)
		if !ok {
			continue
		}
		if named := l.kinds[cause]; gated(named) && named != op.Kind {
			return &contextop.AdmitError{Reason: contextop.RefusedUnreadable, Op: op.ID, Kind: op.Kind,
				Err: fmt.Errorf("it cannot keep or drop the %s operation it refers to", named)}
		}
	}
	return nil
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
	log := &gatedLog{ops: make([]workspace.Op, 0, len(admitted)), r: r, project: projectID}
	for _, e := range admitted {
		log.ops = append(log.ops, e.Op)
	}
	log.sort()
	return log
}

type gatedLog struct {
	ops     []workspace.Op
	r       ObjectReader
	project string
}

// sort puts the operations in log order.
func (m *gatedLog) sort() {
	workspace.SortOps(m.ops)
	for i := range m.ops {
		m.ops[i].Seq = int64(i + 1)
	}
}

func (m *gatedLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	return selectOps(m.ops, q), nil
}

// selectOps answers a query over operations that are in log order.
func selectOps(ops []workspace.Op, q workspace.OpQuery) []workspace.Op {
	var out []workspace.Op
	for _, op := range ops {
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
	return out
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
