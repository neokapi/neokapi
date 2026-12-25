package admission

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Effect is what keeping one suggestion would change now, in every log that
// holds it (Reading.Copies): each concept and each relation of the workspace
// that would read otherwise, and the governed rules in force among them. A kept suggestion is a write of
// its own, accepted last, so one older than an edit undoes the edit.
type Effect struct {
	Concepts  []ConceptEffect
	Relations []RelationEffect
	Rules     []Difference
}

// ConceptEffect is a concept as it stands and as the keep would leave it.
// Before is nil for one the keep adds, and After for one it removes.
type ConceptEffect struct {
	ID            string
	Before, After *WorkspaceConcept
	// Elsewhere marks a concept that the workspace holds and that applies in
	// none of the projects whose logs hold the suggestion.
	Elsewhere bool
}

// RelationEffect is a relation as it stands and as the keep would leave it, as
// ConceptEffect is a concept. Elsewhere marks one that would be rewritten and
// whose two concepts apply together in none of those projects.
type RelationEffect struct {
	ID            string
	Before, After *WorkspaceRelation
	Elsewhere     bool
}

// In reports whether the concept applies in a project.
func (c *WorkspaceConcept) In(projectID string) bool {
	return c != nil && (c.Widened || slices.Contains(c.Projects, projectID))
}

// Placed is the concept limited to where it applies, whatever limit the write
// that put it carried.
func (c *WorkspaceConcept) Placed() termtypes.Concept {
	concept := c.Concept
	if c.Widened {
		termscope.Limit(&concept)
	} else {
		termscope.Limit(&concept, c.Projects...)
	}
	return concept
}

// EffectOf reads what keeping the suggestion op of a project's log would
// change, on tx. An operation that is no open suggestion of the log is
// refused (IsNotWaiting). A caller that records the keep on tx holds the
// workspace's lock first (ContextTx.LockWorkspace), so nothing changes what it
// read before it commits.
func EffectOf(ctx context.Context, tx platstore.ContextTx, project Project, op string) (Effect, error) {
	r, err := ReadWorkspace(ctx, tx, project)
	if err != nil {
		return Effect{}, err
	}
	return r.EffectOf(ctx, project.ID, op)
}

// effectBetween is what a write in the logs of projects changes of a workspace:
// the rules in force before and after it, and the terms they are read from.
func effectBetween(projects []string, before, after InForce, stands, would WorkspaceTerms) Effect {
	out := Effect{Rules: Differ(before, after)}

	was, now := byConcept(stands), byConcept(would)
	for _, id := range sortedKeys(was, now) {
		b, a := was[id], now[id]
		if sameWorkspaceConcept(b, a) {
			continue
		}
		out.Concepts = append(out.Concepts, ConceptEffect{ID: id, Before: b, After: a, Elsewhere: b != nil && !slices.ContainsFunc(projects, b.In)})
	}
	links, linked := byRelation(stands), byRelation(would)
	for _, id := range sortedKeys(links, linked) {
		b, a := links[id], linked[id]
		if b != nil && a != nil && b.Stream == a.Stream && sqlterms.SameRelation(b.Relation, a.Relation) {
			continue
		}
		out.Relations = append(out.Relations, RelationEffect{ID: id, Before: b, After: a,
			Elsewhere: b != nil && a != nil && !slices.ContainsFunc(projects, func(p string) bool {
				return was[b.Relation.SourceID].In(p) && was[b.Relation.TargetID].In(p)
			}),
		})
	}
	return out
}

// Changes reports whether the keep would change any term or relation.
func (e Effect) Changes() bool { return len(e.Concepts) > 0 || len(e.Relations) > 0 }

// Elsewhere reports whether the keep would write over what applies in none of
// the projects whose logs hold the suggestion.
func (e Effect) Elsewhere() bool {
	return slices.ContainsFunc(e.Concepts, func(c ConceptEffect) bool { return c.Elsewhere }) ||
		slices.ContainsFunc(e.Relations, func(r RelationEffect) bool { return r.Elsewhere })
}

// Revision names what the effect was read from and what it would leave: two
// readings share it exactly when the keep would do the same to the same
// versions. It holds no time, since a keep is stamped when it is recorded.
func (e Effect) Revision() (string, error) {
	type state struct {
		Op       string                     `json:"op,omitempty"`
		Stream   string                     `json:"stream,omitempty"`
		Concept  *termtypes.Concept         `json:"concept,omitempty"`
		Relation *termtypes.ConceptRelation `json:"relation,omitempty"`
	}
	concept := func(c *WorkspaceConcept, op bool) *state {
		if c == nil {
			return nil
		}
		text := terms.NormalizedConcept(c.Placed())
		text.CreatedAt, text.UpdatedAt = time.Time{}, time.Time{}
		out := &state{Stream: c.Stream, Concept: &text}
		if op {
			out.Op = c.Op
		}
		return out
	}
	relation := func(r *WorkspaceRelation) *state {
		if r == nil {
			return nil
		}
		text := r.Relation
		text.CreatedAt, text.Validity = time.Time{}, sqlterms.StoredValidity(text.Validity)
		return &state{Stream: r.Stream, Relation: &text}
	}
	type change struct {
		ID            string `json:"id"`
		Before, After *state
	}
	var all []change
	for _, c := range e.Concepts {
		all = append(all, change{c.ID, concept(c.Before, true), concept(c.After, false)})
	}
	for _, r := range e.Relations {
		all = append(all, change{r.ID, relation(r.Before), relation(r.After)})
	}
	data, err := json.Marshal(all)
	if err != nil {
		return "", fmt.Errorf("admission: name what a keep would change: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:12]), nil
}

func sameWorkspaceConcept(a, b *WorkspaceConcept) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Stream == b.Stream && terms.SameConcept(a.Placed(), b.Placed())
}

func byConcept(w WorkspaceTerms) map[string]*WorkspaceConcept {
	out := make(map[string]*WorkspaceConcept, len(w.Concepts))
	for i := range w.Concepts {
		out[w.Concepts[i].Concept.ID] = &w.Concepts[i]
	}
	return out
}

func byRelation(w WorkspaceTerms) map[string]*WorkspaceRelation {
	out := make(map[string]*WorkspaceRelation, len(w.Relations))
	for i := range w.Relations {
		out[w.Relations[i].Relation.ID] = &w.Relations[i]
	}
	return out
}

func sortedKeys[V any](a, b map[string]V) []string {
	keys := make(map[string]bool, len(a)+len(b))
	for id := range a {
		keys[id] = true
	}
	for id := range b {
		keys[id] = true
	}
	return slices.Sorted(maps.Keys(keys))
}
