package termslog

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/admission"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// waitingTerms compares writes of terms with the suggestions that wait in the logs
// of a workspace, so that a file imported again adds none a second time.
type waitingTerms struct {
	logs *admission.Shared
	in   map[string]*waitingIn
}

// waitingIn are the suggestions of one project's log that are about concepts.
type waitingIn struct {
	// puts are the ids of the concepts that a suggestion puts, by their content
	// (contentOf).
	puts map[string][]string
	// widened and narrowed are the concepts, by id, that a suggestion puts in force
	// for the whole workspace or takes back from it.
	widened, narrowed map[string]bool
}

// contain reports whether the suggestions that wait in a project's log have the
// content of ops, the operations that one write of the concept conceptID has in
// that log. A concept that is new there is compared without its id, because some
// writers give it a new one each time.
func (w waitingTerms) contain(ctx context.Context, r admission.ObjectReader, projectID, conceptID string, ops []workspace.Op) (bool, error) {
	if len(ops) == 0 || len(w.logs.Suggestions(projectID)) == 0 {
		return false, nil
	}
	log := admission.ObjectBlobs{R: r, ProjectID: projectID}
	at := w.waiting(ctx, log, projectID)
	// ids are the concepts that wait with the content of the one that is written.
	ids := []string{conceptID}
	put := slices.IndexFunc(ops, func(op workspace.Op) bool { return op.Kind == projector.KindTerms })
	if put >= 0 {
		content, _, ok, err := w.contentOf(projectID, ops[put])
		if err != nil || !ok {
			return false, err
		}
		ids = at.puts[content]
	}
	for i, op := range ops {
		if i == put {
			continue
		}
		widened, narrowed, err := conceptsScoped(ctx, log, op)
		if err != nil {
			return false, err
		}
		ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
			return len(widened) > 0 && !at.widened[id] || len(narrowed) > 0 && !at.narrowed[id]
		})
	}
	return len(ids) > 0, nil
}

// waiting reads the suggestions of a project's log, once. One that cannot be read
// is compared with nothing.
func (w waitingTerms) waiting(ctx context.Context, log projector.LogReader, projectID string) *waitingIn {
	if at, ok := w.in[projectID]; ok {
		return at
	}
	at := &waitingIn{puts: map[string][]string{}, widened: map[string]bool{}, narrowed: map[string]bool{}}
	for _, op := range w.logs.Suggestions(projectID) {
		switch op.Kind {
		case projector.KindTerms:
			if content, id, ok, err := w.contentOf(projectID, op); err == nil && ok {
				at.puts[content] = append(at.puts[content], id)
			}
		case projector.KindRules:
			widened, narrowed, err := conceptsScoped(ctx, log, op)
			if err != nil {
				continue
			}
			for _, id := range widened {
				at.widened[id] = true
			}
			for _, id := range narrowed {
				at.narrowed[id] = true
			}
		}
	}
	w.in[projectID] = at
	return at
}

// contentOf is the content of the concept that a write leaves over what the
// project's log has in force, as a text that two such concepts share when they are
// the same, and the concept's id. The text includes the id of a concept in force,
// and never the times and the record of the import. ok is false for a write that
// does anything other than put one concept.
func (w waitingTerms) contentOf(projectID string, op workspace.Op) (content, id string, ok bool, err error) {
	inForce := w.logs.Concepts(projectID)
	stored := false
	c, stream, ok, err := projector.PutConceptOf(op, func(id string) *termtypes.Concept {
		c, held := inForce[id]
		if stored = held; !held {
			return nil
		}
		return &c
	})
	if err != nil || !ok {
		return "", "", false, err
	}
	id = c.ID
	c = terms.NormalizedConcept(c)
	if !stored {
		c.ID = ""
	}
	if c.Source == "" {
		c.Source = termtypes.TermSourceTerminology
	}
	c.CreatedAt, c.UpdatedAt = time.Time{}, time.Time{}
	c.Properties = maps.Clone(c.Properties)
	delete(c.Properties, sqlterms.ImportIDProperty)
	delete(c.Properties, sqlterms.ImportFingerprintProperty)
	raw, err := json.Marshal(struct {
		Stream  string
		Concept termtypes.Concept
	}{stream, c})
	return string(raw), id, err == nil, err
}

// conceptsScoped are the concepts, by id, that a rules.write puts in force for the
// whole workspace, and those it takes back from it.
func conceptsScoped(ctx context.Context, log projector.LogReader, op workspace.Op) (widened, narrowed []string, err error) {
	rules, taken, err := projector.RulesChangeOf(ctx, log, op)
	if err != nil {
		return nil, nil, err
	}
	const prefix = projector.RuleKindConcept + ":"
	for _, rule := range rules {
		if id, ok := strings.CutPrefix(rule.ID, prefix); ok && rule.Kind == projector.RuleKindConcept {
			widened = append(widened, id)
		}
	}
	for _, rule := range taken {
		if id, ok := strings.CutPrefix(rule, prefix); ok {
			narrowed = append(narrowed, id)
		}
	}
	return widened, narrowed, nil
}
