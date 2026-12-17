package knowledge

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"

	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// CombineOps joins the ops of two change-sets into one. Where both change the
// same thing, such as the status of one term, the newer op takes the older
// one's place. A concept's creation in newer holds the whole concept, so it
// replaces every older op on it, and so does its deletion. Creations come
// first and relations last, so each op finds what it builds on.
func CombineOps(older, newer []ChangeSetOp) ([]ChangeSetOp, error) {
	replaced, whole, touched := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, op := range newer {
		key, err := changeKey(op)
		if err != nil {
			return nil, err
		}
		replaced[key] = true
		id := conceptIDOf(op)
		touched[id] = true
		if op.Op == OpConceptCreate || op.Op == OpConceptDelete {
			whole[id] = true
		}
	}
	out := make([]ChangeSetOp, 0, len(older)+len(newer))
	for _, op := range older {
		key, err := changeKey(op)
		if err != nil {
			return nil, err
		}
		id := conceptIDOf(op)
		if replaced[key] || (id != "" && whole[id]) || (op.Op == OpConceptDelete && touched[id]) {
			continue
		}
		out = append(out, op)
	}
	out = append(out, newer...)
	slices.SortStableFunc(out, func(a, b ChangeSetOp) int { return cmp.Compare(opRank(a.Op), opRank(b.Op)) })
	return out, nil
}

func opRank(t OpType) int {
	switch t {
	case OpConceptCreate:
		return 0
	case OpRelationAdd, OpRelationRemove:
		return 2
	case OpConceptDelete:
		return 3
	}
	return 1
}

// changeKey names what an op changes: a concept, one of its terms or its
// fields, or a relation.
func changeKey(op ChangeSetOp) (string, error) {
	var body struct {
		Locale     string                    `json:"locale"`
		Text       string                    `json:"text"`
		Term       termtypes.Term            `json:"term"`
		Relation   termtypes.ConceptRelation `json:"relation"`
		RelationID string                    `json:"relation_id"`
	}
	if err := decodePayload(op, &body); err != nil {
		return "", err
	}
	id := conceptIDOf(op)
	switch op.Op {
	case OpTermAdd:
		return partjoin.NUL("term", id, string(body.Term.Locale), body.Term.Text), nil
	case OpTermUpdate, OpTermRemove, OpTermStatus:
		return partjoin.NUL("term", id, body.Locale, body.Text), nil
	case OpRelationAdd:
		return partjoin.NUL("relation", body.Relation.ID), nil
	case OpRelationRemove:
		return partjoin.NUL("relation", body.RelationID), nil
	case OpConceptUpdate:
		return partjoin.NUL("fields", id), nil
	}
	return partjoin.NUL("concept", id), nil
}

// SameChange reports whether two ops make the same change. When each was
// recorded, and which version of a concept a deletion was pinned to, do not
// count.
func SameChange(a, b ChangeSetOp) bool {
	return a.Op == b.Op && canonicalJSONEqual(timeless(a), timeless(b))
}

func timeless(op ChangeSetOp) json.RawMessage {
	var body map[string]any
	if json.Unmarshal(op.Payload, &body) != nil {
		return op.Payload
	}
	delete(body, "revision")
	for _, key := range []string{"concept", "relation"} {
		if inner, ok := body[key].(map[string]any); ok {
			delete(inner, "created_at")
			delete(inner, "updated_at")
		}
	}
	out, err := json.Marshal(body)
	if err != nil {
		return op.Payload
	}
	return out
}

// InProposal runs fn while no other proposal of origin is being written, on
// one transaction where the stores offer one.
func (e *Engine) InProposal(ctx context.Context, workspaceID, origin string, fn func(*Engine, Store) error) error {
	return e.withGovernanceTransaction(ctx, e.store, func(engine *Engine, st Store) error {
		if kg, ok := st.(*PostgresKnowledgeStore); ok {
			if err := kg.lockProposalOrigin(ctx, workspaceID, origin); err != nil {
				return err
			}
		}
		return fn(engine, st)
	})
}
