package projector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/workspace"
)

// A venue that keeps its stores as read models of the log folds each project's
// log through FoldTerms, the fold ConceptsAsOf runs, with two additions a
// checkout has no use for.
//
// A review gate (Admit) decides, operation by operation, whether a write takes
// effect. A write the gate refuses changes nothing in the fold and stands as a
// suggestion until a later write that takes effect keeps or drops it
// (KeepSuggestion, DropSuggestion).
//
// A concept applies in the project whose log holds it, and in every project
// once a person widens it (WidenConcept): a rules.write widening a rule of kind
// RuleKindConcept.

// Admit decides whether an operation takes effect in a fold. Nil admits every
// operation, as a checkout's own projector does.
type Admit func(op workspace.Op) bool

// RuleKindConcept is the kind of widened rule that puts a concept in force
// across the workspace.
const RuleKindConcept = "concept"

// OriginPull is the origin of a write that copied what a venue held into the
// project: its terms, or a translation a pull wrote to its file. The log keeps
// such a write as received, and no push carries it (workspace.Op.Received).
const OriginPull = "pull"

// Origins that resolve a suggestion.
const (
	// OriginKeep re-records a suggestion's steps under the person who kept it.
	OriginKeep = "keep"
	// OriginDrop sets a suggestion aside and writes nothing.
	OriginDrop = "drop"
)

// TermsFold is a project's terms as its log folds them, through a gate.
type TermsFold struct {
	// Concepts are sorted by id, the shadow namespace included.
	Concepts []termtypes.Concept
	// Streams names the stream each concept was last put on.
	Streams map[string]string
	// Revisions names, per concept, the operation that last put it.
	Revisions map[string]string
	// Relations are sorted by id, and RelationStreams names each one's stream.
	Relations       []termtypes.ConceptRelation
	RelationStreams map[string]string
	// Widened holds the concepts a person put in force across the workspace.
	Widened map[string]bool
	// Touched holds every concept an admitted write put or deleted, and
	// TouchedRelations every relation: what the log holds an account of,
	// whether or not the concept stands at the end of it.
	Touched          map[string]bool
	TouchedRelations map[string]bool
	// Rules holds every rule a person put in force across the workspace, by
	// the rule's id, the widened concepts' rules among them.
	Rules map[string]workspace.Rule
	// RemovedConcepts and RemovedRelations hold explicit removals still in
	// force. A relation hidden by the loss of an endpoint can return when
	// the concept does, so it has no entry in RemovedRelations.
	RemovedConcepts  map[string]bool
	RemovedRelations map[string]bool
	// ScopeTouched holds every concept an admitted rules.write widened or
	// narrowed.
	ScopeTouched map[string]bool
	// Suggestions are the writes the gate refused that nothing has kept or
	// dropped since, in log order.
	Suggestions []workspace.Op
	// Unread are the operations nobody can read, or can read in part. One
	// that says it changed something no reader knows puts its record whole.
	// One whose content cannot be read at all is left out.
	Unread []string
}

// conceptRuleID is the widened rule id of a concept.
func conceptRuleID(id string) string { return RuleKindConcept + ":" + id }

// WidenConcept returns the rules.write operation of project key that puts a
// concept in force across the workspace, as recorded at at.
func WidenConcept(key workspace.ProjectKey, at time.Time, origin Origin, conceptID string) (workspace.Op, error) {
	if conceptID == "" {
		return workspace.Op{}, errors.New("projector: widen a concept by its id")
	}
	at = at.UTC()
	s := step{WidenRules: []workspace.Rule{{ID: conceptRuleID(conceptID), Kind: RuleKindConcept, Origin: key, At: at}}}
	return encodeOp(key, KindRules, at, origin, s)
}

// NarrowConcept returns the rules.write operation of project key that takes a
// widened concept back to the projects whose logs hold it.
func NarrowConcept(key workspace.ProjectKey, at time.Time, origin Origin, conceptID string) (workspace.Op, error) {
	if conceptID == "" {
		return workspace.Op{}, errors.New("projector: narrow a concept by its id")
	}
	return encodeOp(key, KindRules, at.UTC(), origin, step{NarrowRules: []string{conceptRuleID(conceptID)}})
}

// KeepSuggestion returns the operation that keeps a suggestion: its steps,
// recorded again with OriginKeep and the suggestion as the cause, so the write
// takes effect under whoever records it.
func KeepSuggestion(ctx context.Context, log LogReader, suggestion workspace.Op, at time.Time) (workspace.Op, error) {
	steps, _, err := decodeSteps(ctx, log, suggestion)
	if err != nil {
		return workspace.Op{}, err
	}
	body, err := json.Marshal(payload{Origin: Origin{By: OriginKeep, Cause: suggestion.ID}, Steps: steps})
	if err != nil {
		return workspace.Op{}, fmt.Errorf("projector: encode %s: %w", suggestion.Kind, err)
	}
	return workspace.Op{Project: suggestion.Project, Kind: suggestion.Kind, Payload: body, At: at.UTC()}, nil
}

// DropSuggestion returns the operation that sets a suggestion aside. It
// carries no steps.
func DropSuggestion(suggestion workspace.Op, at time.Time) (workspace.Op, error) {
	body, err := json.Marshal(payload{Origin: Origin{By: OriginDrop, Cause: suggestion.ID}})
	if err != nil {
		return workspace.Op{}, err
	}
	return workspace.Op{Project: suggestion.Project, Kind: suggestion.Kind, Payload: body, At: at.UTC()}, nil
}

func encodeOp(key workspace.ProjectKey, kind string, at time.Time, origin Origin, s step) (workspace.Op, error) {
	body, err := json.Marshal(payload{Origin: origin, Steps: []step{s}})
	if err != nil {
		return workspace.Op{}, fmt.Errorf("projector: encode %s: %w", kind, err)
	}
	return workspace.Op{Project: key, Kind: kind, Payload: body, At: at}, nil
}

// gatedOps returns a project's operations of the given kinds as a rebuild
// replays them, through an instant, merged in log order, with the ones a
// verdict demoted among them and named in demoted.
func gatedOps(ctx context.Context, log LogReader, key workspace.ProjectKey, at time.Time, kinds ...string) (all []workspace.Op, demoted map[string]bool, err error) {
	demoted = map[string]bool{}
	for _, kind := range kinds {
		ops, refused, err := projectOpsDemoted(ctx, log, key, kind, at)
		if err != nil {
			return nil, nil, err
		}
		all = append(all, ops...)
		for _, op := range refused {
			demoted[op.ID] = true
			all = append(all, op)
		}
	}
	workspace.SortOps(all)
	return all, demoted, nil
}

// resolution is what an admitted operation says about a suggestion. It answers
// one of its own kind alone.
func resolution(origin Origin) (cause string, ok bool) {
	if origin.By == OriginKeep || origin.By == OriginDrop {
		return origin.Cause, origin.Cause != ""
	}
	return "", false
}

// FoldTerms folds a project's terms writes and concept widenings accepted at
// or before an instant, through admit (the zero instant folds the whole log).
// Puts and deletes apply as ConceptsAsOf applies them; relations and widenings
// apply in log order beside them. A write a hosted venue's verdict demoted
// (workspace.OpGateVerdict) is refused as admit refuses one.
func FoldTerms(ctx context.Context, log LogReader, key workspace.ProjectKey, at time.Time, admit Admit) (*TermsFold, error) {
	ops, demoted, err := gatedOps(ctx, log, key, at, KindTerms, KindRules)
	if err != nil {
		return nil, err
	}
	held := map[string]termtypes.Concept{}
	out := &TermsFold{
		Streams: map[string]string{}, Revisions: map[string]string{},
		RelationStreams: map[string]string{}, Widened: map[string]bool{},
		Touched: map[string]bool{}, TouchedRelations: map[string]bool{}, ScopeTouched: map[string]bool{},
		Rules:           map[string]workspace.Rule{},
		RemovedConcepts: map[string]bool{}, RemovedRelations: map[string]bool{},
	}
	rels := map[string]termtypes.ConceptRelation{}
	pending := map[string]workspace.Op{}
	var order []string
	for _, op := range ops {
		steps, origin, err := decodeSteps(ctx, log, op)
		if Unreadable(err) {
			out.Unread = append(out.Unread, op.ID)
			continue
		}
		if err != nil {
			return nil, err
		}
		if unreadIn(steps) {
			out.Unread = append(out.Unread, op.ID)
		}
		if demoted[op.ID] || (admit != nil && !admit(op)) {
			if op.Kind == KindTerms || widensConcepts(steps) {
				pending[op.ID] = op
				order = append(order, op.ID)
			}
			continue
		}
		if cause, ok := resolution(origin); ok && pending[cause].Kind == op.Kind {
			delete(pending, cause)
		}
		for _, s := range steps {
			if op.Kind == KindRules {
				for _, r := range s.WidenRules {
					out.Rules[r.ID] = r
					if id, ok := strings.CutPrefix(r.ID, RuleKindConcept+":"); ok && r.Kind == RuleKindConcept {
						out.Widened[id] = true
						out.ScopeTouched[id] = true
					}
				}
				for _, rid := range s.NarrowRules {
					delete(out.Rules, rid)
					if id, ok := strings.CutPrefix(rid, RuleKindConcept+":"); ok {
						delete(out.Widened, id)
						out.ScopeTouched[id] = true
					}
				}
				continue
			}
			s.stamp(op.At)
			for _, c := range s.PutConcepts {
				var prev *termtypes.Concept
				if at, ok := held[c.ID]; ok {
					prev = &at
				}
				if c, err = s.foldConcept(prev, c); err != nil {
					return nil, fmt.Errorf("projector: read %s %s: %w", op.Kind, workspace.ShortOpID(op.ID), err)
				}
				held[c.ID] = c
				out.Touched[c.ID] = true
				delete(out.RemovedConcepts, c.ID)
				out.Streams[c.ID] = s.Stream
				out.Revisions[c.ID] = op.ID
			}
			for _, id := range s.DeleteConcepts {
				out.Touched[id] = true
				out.RemovedConcepts[id] = true
				delete(held, id)
				delete(out.Streams, id)
				delete(out.Revisions, id)
			}
			for _, r := range s.PutRelations {
				rels[r.ID] = r
				out.TouchedRelations[r.ID] = true
				delete(out.RemovedRelations, r.ID)
				out.RelationStreams[r.ID] = s.Stream
			}
			for _, id := range s.DeleteRelations {
				out.TouchedRelations[id] = true
				out.RemovedRelations[id] = true
				delete(rels, id)
				delete(out.RelationStreams, id)
			}
		}
	}
	for _, c := range held {
		out.Concepts = append(out.Concepts, c)
	}
	sort.Slice(out.Concepts, func(i, j int) bool { return out.Concepts[i].ID < out.Concepts[j].ID })
	for id, r := range rels {
		// A relation stands while both of its concepts do.
		if _, ok := held[r.SourceID]; !ok {
			delete(out.RelationStreams, id)
			continue
		}
		if _, ok := held[r.TargetID]; !ok {
			delete(out.RelationStreams, id)
			continue
		}
		out.Relations = append(out.Relations, r)
	}
	sort.Slice(out.Relations, func(i, j int) bool { return out.Relations[i].ID < out.Relations[j].ID })
	for _, id := range order {
		if op, ok := pending[id]; ok {
			out.Suggestions = append(out.Suggestions, op)
		}
	}
	return out, nil
}

// widensConcepts reports whether a rules.write's steps widen or narrow a
// concept.
func widensConcepts(steps []step) bool {
	for _, s := range steps {
		if slices.ContainsFunc(s.WidenRules, func(r workspace.Rule) bool { return r.Kind == RuleKindConcept }) {
			return true
		}
		if slices.ContainsFunc(s.NarrowRules, func(id string) bool { return strings.HasPrefix(id, RuleKindConcept+":") }) {
			return true
		}
	}
	return false
}

// OriginOf reads what wrote a store write: the Origin its payload carries,
// read without the blob its steps may sit in. A payload that does not decode
// is an error.
func OriginOf(op workspace.Op) (Origin, error) {
	var body struct {
		Origin Origin `json:"origin,omitzero"`
	}
	if len(op.Payload) == 0 {
		return Origin{}, nil
	}
	if err := json.Unmarshal(op.Payload, &body); err != nil {
		return Origin{}, unreadable(op, err)
	}
	return body.Origin, nil
}

// WroteLast reports whether the last write of a concept in the project's history
// has the origin of p: the same writer, which read the same source. It is false
// for a concept that the history does not have.
func (p *Projector) WroteLast(ctx context.Context, conceptID string) (bool, error) {
	if p.log == nil {
		return false, nil
	}
	ops, err := projectOps(ctx, p.log, p.key, KindTerms, time.Time{})
	if err != nil {
		return false, err
	}
	for _, op := range slices.Backward(ops) {
		steps, origin, err := decodeSteps(ctx, p.log, op)
		if err != nil {
			return false, err
		}
		for _, c := range mergeTermsSteps(steps).PutConcepts {
			if c.ID == conceptID {
				return origin.By == p.origin.By && origin.Source == p.origin.Source, nil
			}
		}
	}
	return false, nil
}

// WroteLast is Projector.WroteLast for the origin of the batch.
func (b *Batch) WroteLast(ctx context.Context, conceptID string) (bool, error) {
	return b.p.WroteLast(ctx, conceptID)
}

// TermsChangeOf reads the change a terms.write operation carries, its steps
// merged in order, for a reader that shows a suggestion.
func TermsChangeOf(ctx context.Context, log LogReader, op workspace.Op) (TermsChange, error) {
	steps, _, err := decodeSteps(ctx, log, op)
	if err != nil {
		return TermsChange{}, err
	}
	return mergeTermsSteps(steps), nil
}

// ErrBlobPayload reports an operation whose change sits in a blob, which a
// reader of the payload alone cannot read.
var ErrBlobPayload = errors.New("projector: the operation's change sits in a blob")

// InlineTermsChangeOf is TermsChangeOf for a terms.write whose payload
// carries its change. One whose change sits in a blob is ErrBlobPayload.
func InlineTermsChangeOf(op workspace.Op) (TermsChange, error) {
	var body payload
	if err := json.Unmarshal(op.Payload, &body); err != nil {
		return TermsChange{}, fmt.Errorf("projector: read %s %s: %w", op.Kind, workspace.ShortOpID(op.ID), err)
	}
	if body.Blob != "" {
		return TermsChange{}, ErrBlobPayload
	}
	return mergeTermsSteps(body.Steps), nil
}

// mergeTermsSteps merges a terms write's steps in order.
func mergeTermsSteps(steps []step) TermsChange {
	var out TermsChange
	for _, s := range steps {
		out.Stream = s.Stream
		out.PutConcepts = append(out.PutConcepts, s.PutConcepts...)
		out.DeleteConcepts = append(out.DeleteConcepts, s.DeleteConcepts...)
		out.PutRelations = append(out.PutRelations, s.PutRelations...)
		out.DeleteRelations = append(out.DeleteRelations, s.DeleteRelations...)
	}
	return out
}

// WidenedConceptsOf reads the concepts a rules.write operation puts in force
// across the workspace or takes back from it. others reports that it changes a
// rule of another kind too.
func WidenedConceptsOf(ctx context.Context, log LogReader, op workspace.Op) (concepts []string, others bool, err error) {
	widened, narrowed, err := RulesChangeOf(ctx, log, op)
	if err != nil {
		return nil, false, err
	}
	ids := slices.Clone(narrowed)
	for _, r := range widened {
		if r.Kind == RuleKindConcept {
			ids = append(ids, r.ID)
			continue
		}
		others = true
	}
	for _, id := range ids {
		if concept, ok := strings.CutPrefix(id, RuleKindConcept+":"); ok {
			concepts = append(concepts, concept)
			continue
		}
		others = true
	}
	return concepts, others, nil
}

// RulesChangeOf reads what a rules.write operation widens, and the ids of the
// rules it narrows.
func RulesChangeOf(ctx context.Context, log LogReader, op workspace.Op) (widened []workspace.Rule, narrowed []string, err error) {
	steps, _, err := decodeSteps(ctx, log, op)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range steps {
		widened = append(widened, s.WidenRules...)
		narrowed = append(narrowed, s.NarrowRules...)
	}
	return widened, narrowed, nil
}
