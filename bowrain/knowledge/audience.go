package knowledge

import (
	"context"
	"fmt"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Audience says who may read a change-set. A change-set belongs to the
// workspace, and what it changes can be limited to projects: a concept applies
// in some of them, a push proposes it from one, a release puts one project's
// context log in force. A reader needs the view of everything it changes.
type Audience struct {
	// OneOf lists the different limits of what the change-set changes, each the
	// projects of one, in order. A reader must be able to view one project of
	// every limit. A change-set without any is for everybody who may view the
	// workspace.
	OneOf [][]string
	// Unknown is set when the change-set names a concept that neither the
	// workspace nor its history holds, or an operation cannot be read. Only a
	// reader of every project reads it.
	Unknown bool
}

// Includes reports whether a reader who may view the projects visible reports,
// and with all set every project there is, may read the change-set.
func (a Audience) Includes(visible func(projectID string) bool, all bool) bool {
	if all {
		return true
	}
	return !a.Unknown && !slices.ContainsFunc(a.OneOf, func(projects []string) bool {
		return !slices.ContainsFunc(projects, visible)
	})
}

// File answers where an entry about the change-set belongs, such as a task or
// an event, and whether it may carry the change-set's name. An entry is read by
// whoever may view its project, so it names the change-set only where they may
// read that too. projectID is the project the entry is about by itself, empty
// for one about the change-set alone.
func (a Audience) File(projectID string) (project string, named bool) {
	if !a.Unknown && len(a.OneOf) == 0 {
		return projectID, true
	}
	only := ""
	if !a.Unknown && len(a.OneOf) == 1 && len(a.OneOf[0]) == 1 {
		only = a.OneOf[0][0]
	}
	if projectID == "" {
		projectID = only
	}
	return projectID, only != "" && only == projectID
}

// audienceOps is how many change-sets' operations one read takes.
const audienceOps = 100

// Audiences answers who may read each of the change-sets, by id.
func (e *Engine) Audiences(ctx context.Context, workspaceID string, sets []*ChangeSet) (map[string]Audience, error) {
	names := make(map[string]*mentions, len(sets))
	for chunk := range slices.Chunk(sets, audienceOps) {
		ids := make([]string, len(chunk))
		for i, cs := range chunk {
			ids[i] = cs.ID
		}
		ops, err := e.store.OpsOf(ctx, workspaceID, ids)
		if err != nil {
			return nil, err
		}
		for _, cs := range chunk {
			if names[cs.ID], err = e.mentionsOf(ctx, *cs, ops[cs.ID]); err != nil {
				return nil, err
			}
		}
	}
	return e.audiences(ctx, workspaceID, names)
}

// AudienceOf is Audiences for one change-set whose operations the caller holds.
func (e *Engine) AudienceOf(ctx context.Context, cs ChangeSet, ops []*ChangeSetOp) (Audience, error) {
	m, err := e.mentionsOf(ctx, cs, ops)
	if err != nil {
		return Audience{}, err
	}
	out, err := e.audiences(ctx, cs.WorkspaceID, map[string]*mentions{cs.ID: m})
	return out[cs.ID], err
}

// mentions are what a change-set names.
type mentions struct {
	// projects are the limits that the change-set states itself.
	projects [][]string
	// concepts are the ids of the concepts it names.
	concepts map[string]bool
	// creates holds the limit of each concept it creates.
	creates map[string][]string
	// unread is set when an operation could not be read.
	unread bool
}

func (e *Engine) mentionsOf(ctx context.Context, cs ChangeSet, ops []*ChangeSetOp) (*mentions, error) {
	m := &mentions{concepts: map[string]bool{}, creates: map[string][]string{}}
	limit := func(projects []string) {
		if len(projects) > 0 {
			m.projects = append(m.projects, projects)
		}
	}
	name := func(ids ...string) {
		for _, id := range ids {
			if id != "" {
				m.concepts[id] = true
			}
		}
	}
	if from, _, _, ok := PushOriginOf(cs.Origin); ok {
		limit([]string{from})
	}
	for _, op := range ops {
		// Every payload spells what it names the same way.
		var p struct {
			ProjectID  string                     `json:"project_id"`
			ConceptID  string                     `json:"concept_id"`
			Properties map[string]string          `json:"properties"`
			Concept    termtypes.Concept          `json:"concept"`
			RelationID string                     `json:"relation_id"`
			Relation   termtypes.ConceptRelation  `json:"relation"`
			Replaces   *termtypes.ConceptRelation `json:"replaces"`
		}
		if decodePayload(*op, &p) != nil {
			m.unread = true
			continue
		}
		if p.ProjectID != "" {
			limit([]string{p.ProjectID})
		}
		limit(platstore.ConceptProjects(termtypes.Concept{Properties: p.Properties}))
		name(p.ConceptID, p.Concept.ID, p.Relation.SourceID, p.Relation.TargetID)
		if p.Concept.ID != "" {
			m.creates[p.Concept.ID] = platstore.ConceptProjects(p.Concept)
		}
		if p.Replaces != nil {
			name(p.Replaces.SourceID, p.Replaces.TargetID)
		}
		if p.RelationID != "" {
			rel, held, err := e.relation(ctx, p.RelationID)
			if err != nil {
				return nil, err
			}
			// A relation that is gone is an id and nothing more.
			if held {
				name(rel.SourceID, rel.TargetID)
			}
		}
	}
	return m, nil
}

func (e *Engine) audiences(ctx context.Context, workspaceID string, sets map[string]*mentions) (map[string]Audience, error) {
	ids := map[string]bool{}
	for _, m := range sets {
		for id := range m.concepts {
			ids[id] = true
		}
	}
	limits, err := e.conceptLimits(ctx, workspaceID, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Audience, len(sets))
	for id, m := range sets {
		a := Audience{OneOf: m.projects, Unknown: m.unread}
		for cid := range m.concepts {
			projects, known := limits[cid]
			if !known {
				projects, known = m.creates[cid]
			}
			a.Unknown = a.Unknown || !known
			if len(projects) > 0 {
				a.OneOf = append(a.OneOf, projects)
			}
		}
		slices.SortFunc(a.OneOf, slices.Compare)
		a.OneOf = slices.CompactFunc(a.OneOf, slices.Equal)
		out[id] = a
	}
	return out, nil
}

// manyConcepts is from how many concepts one read of them all is less work
// than a read of each.
const manyConcepts = 25

// conceptLimits answers the projects each concept is limited to, none for a
// concept of the whole workspace. A concept the workspace no longer holds has
// the limit its history records. One it never held is not in the answer.
func (e *Engine) conceptLimits(ctx context.Context, workspaceID string, ids map[string]bool) (map[string][]string, error) {
	out := make(map[string][]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	all, lists := e.concepts.(interface {
		Concepts(ctx context.Context) ([]termtypes.Concept, error)
	})
	switch {
	case e.concepts == nil:
	case lists && len(ids) >= manyConcepts:
		held, err := all.Concepts(ctx)
		if err != nil {
			return nil, fmt.Errorf("read the concepts: %w", err)
		}
		for _, cp := range held {
			if ids[cp.ID] {
				out[cp.ID] = platstore.ConceptProjects(cp)
			}
		}
	default:
		for id := range ids {
			cp, held, err := e.concepts.GetConcept(ctx, id)
			if err != nil {
				return nil, fmt.Errorf("read concept %q: %w", id, err)
			}
			if held {
				out[id] = platstore.ConceptProjects(cp)
			}
		}
	}

	gone := make([]string, 0, len(ids)-len(out))
	for id := range ids {
		if _, held := out[id]; !held {
			gone = append(gone, id)
		}
	}
	var latest map[string]*ConceptRevision
	if len(gone) >= manyConcepts {
		var err error
		if latest, err = e.store.LatestRevisions(ctx, workspaceID); err != nil {
			return nil, err
		}
	}
	for _, id := range gone {
		if latest != nil {
			rev, recorded := latest[id]
			if !recorded {
				continue
			}
			if projects, known := rev.Scope(); known {
				out[id] = projects
				continue
			}
		}
		revs, err := e.store.ListRevisions(ctx, workspaceID, id)
		if err != nil {
			return nil, err
		}
		if projects, recorded := RecordedScope(revs); recorded {
			out[id] = projects
		}
	}
	return out, nil
}

// RecordedScope is the limit a concept's history records, from its revisions
// in ascending order: the newest one that records any, and none for a concept
// of the whole workspace or a history that records no limit. recorded is false
// for a concept without a history.
func RecordedScope(revs []*ConceptRevision) (projects []string, recorded bool) {
	for _, rev := range slices.Backward(revs) {
		if projects, known := rev.Scope(); known {
			return projects, true
		}
	}
	return nil, len(revs) > 0
}

// relation reads a relation by its id, from a store that finds one so.
func (e *Engine) relation(ctx context.Context, id string) (termtypes.ConceptRelation, bool, error) {
	st, ok := e.concepts.(interface {
		GetRelation(ctx context.Context, id string) (termtypes.ConceptRelation, bool, error)
	})
	if !ok {
		return termtypes.ConceptRelation{}, false, nil
	}
	rel, held, err := st.GetRelation(ctx, id)
	if err != nil {
		return rel, false, fmt.Errorf("read relation %q: %w", id, err)
	}
	return rel, held, nil
}
