package admission

import (
	"context"
	"slices"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A term rule is in force in three places: the concept it is written to, the
// context ledger that established it, and the workspace's widened rules. The
// ledger's record and the widened rule govern content too, so an operation
// that puts one in force or takes one out waits as the concept does.

// rulesInForce is the term rules a project's log has in force beside its
// concepts: the ledger operations that state an established one, and the ids
// of the widened ones.
type rulesInForce struct {
	ledger  map[string]bool
	widened map[string]bool
}

// ruled says why an operation on the ledger or the widened rules waits, ""
// for one that leaves the term rules in force as they are. A keep that waits
// is decided in the project's context review, or with the terms write that
// names it as its cause.
func (r *review) ruled(ctx context.Context, op workspace.Op, byID map[string]workspace.Op) (string, error) {
	rule, err := contextop.RuleOf(op.Kind)
	if err != nil {
		return "", err
	}
	if op.Kind != projector.KindRules && !rule.Context() {
		return "", nil
	}
	if err := r.loadRules(ctx, byID); err != nil {
		return "", err
	}
	governed := false
	switch {
	case op.Kind == projector.KindRules:
		widened, narrowed, err := projector.RulesChangeOf(ctx, r.view.blobs(r.view.project), op)
		if err != nil {
			return "", err
		}
		// Setting a rule aside narrows it whether or not it was widened.
		governed = len(widened) > 0 || slices.ContainsFunc(narrowed, func(id string) bool { return r.rules.widened[id] })
	case op.Kind == workspace.OpContextReset:
		governed, err = r.resetsRule(ctx, op, byID)
	default:
		states, bearer := ledgerRule(op, byID)
		if bearer != "" {
			r.noteBearer(op.ID, byID[bearer])
		}
		governed = states || (bearer != "" && liftsRule(op.Kind) && r.rules.ledger[bearer])
	}
	if err != nil || !governed {
		return "", err
	}
	return ReviewWhy, nil
}

// loadRules reads the rules in force before the append.
func (r *review) loadRules(ctx context.Context, byID map[string]workspace.Op) error {
	if r.rules != nil {
		return nil
	}
	p, err := r.view.own(ctx)
	if err != nil {
		return err
	}
	r.rules = &rulesInForce{ledger: map[string]bool{}, widened: map[string]bool{}}
	if p == nil {
		return nil
	}
	for _, e := range p.entries {
		if states, bearer := ledgerRule(e.Op, byID); states {
			r.rules.ledger[bearer] = true
		}
		if e.Op.Kind != projector.KindRules {
			continue
		}
		widened, _, err := projector.RulesChangeOf(ctx, r.view.blobs(p.id), e.Op)
		if err != nil {
			return err
		}
		for _, w := range widened {
			r.rules.widened[w.ID] = true
		}
	}
	return nil
}

// ledgerRule reports whether a context operation puts a term rule in force,
// and the operation that states the rule, "" for one about something else.
func ledgerRule(op workspace.Op, byID map[string]workspace.Op) (states bool, bearer string) {
	if rule, err := contextop.RuleOf(op.Kind); err != nil || !rule.Context() {
		return false, ""
	}
	subject, bearer, err := contextop.BearerOf(op, byID)
	if err != nil || subject != optypes.SubjectTerm {
		return false, ""
	}
	switch op.Kind {
	case kindOf(contextop.KindImport), kindOf(contextop.KindEdit), kindOf(contextop.KindKeep),
		kindOf(contextop.KindEstablish), kindOf(contextop.KindWiden):
		return true, bearer
	}
	return false, bearer
}

// liftsRule reports the kinds that take an established rule out of force.
func liftsRule(kind string) bool {
	return kind == kindOf(contextop.KindDrop) || kind == kindOf(contextop.KindWithdraw)
}

func kindOf(k contextop.Kind) string { return contextop.OpKindPrefix + string(k) }

// resetsRule reports whether a reset sets aside, or puts back, an operation
// that puts a term rule in force in the ledger or widens one.
func (r *review) resetsRule(ctx context.Context, reset workspace.Op, byID map[string]workspace.Op) (bool, error) {
	p, err := r.view.own(ctx)
	if err != nil || p == nil {
		return false, err
	}
	var ops []workspace.Op
	for _, e := range withAccepted(p.entries, r.applied) {
		ops = append(ops, e.Op)
	}
	before, after := workspace.SetAside(ops), workspace.SetAside(append(slices.Clone(ops), reset))
	for _, op := range ops {
		if before[op.ID] == after[op.ID] {
			continue
		}
		if states, _ := ledgerRule(op, byID); states {
			return true, nil
		}
		if op.Kind == projector.KindRules {
			widened, narrowed, err := projector.RulesChangeOf(ctx, r.view.blobs(p.id), op)
			if err != nil || len(widened)+len(narrowed) > 0 {
				return true, err
			}
		}
	}
	return false, nil
}
