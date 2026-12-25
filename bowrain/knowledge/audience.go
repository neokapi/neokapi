package knowledge

import (
	"context"
	"fmt"
	"maps"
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
	// creates holds each concept it creates.
	creates map[string]termtypes.Concept
	// moved holds, for each operation that writes a concept's properties, the
	// concept with them, which say where it applies.
	moved []termtypes.Concept
	// gone is set when it names a relation nobody holds, and unread when an
	// operation could not be read.
	gone, unread bool
}

func (e *Engine) mentionsOf(ctx context.Context, cs ChangeSet, ops []*ChangeSetOp) (*mentions, error) {
	m := &mentions{concepts: map[string]bool{}, creates: map[string]termtypes.Concept{}}
	if from, _, _, ok := PushOriginOf(cs.Origin); ok {
		m.limit([]string{from})
	}
	for _, op := range ops {
		removes, read := m.read(*op)
		if !read {
			m.unread = true
			continue
		}
		if removes == "" {
			continue
		}
		rel, held, err := e.relation(ctx, removes)
		if err != nil {
			return nil, err
		}
		// Of a relation that is gone only what the operation says is known.
		if held {
			m.name(rel.SourceID, rel.TargetID)
		}
		m.gone = m.gone || !held
	}
	return m, nil
}

// limit adds a limit that the change-set states, none for no projects.
func (m *mentions) limit(projects []string) {
	if len(projects) > 0 {
		m.projects = append(m.projects, projects)
	}
}

func (m *mentions) name(ids ...string) {
	for _, id := range ids {
		if id != "" {
			m.concepts[id] = true
		}
	}
}

// read adds what an operation names, from the payload of its type, as the
// merge reads it: a field that belongs to another type names nothing. removes
// is the id of a relation it removes. ok is false for an operation that cannot
// be read, or whose type is unknown.
func (m *mentions) read(op ChangeSetOp) (removes string, ok bool) {
	var err error
	switch op.Op {
	case OpConceptCreate:
		var p ConceptCreatePayload
		err = decodePayload(op, &p)
		m.name(p.Concept.ID)
		if p.Concept.ID != "" {
			m.creates[p.Concept.ID] = p.Concept
		}
	case OpConceptUpdate:
		var p ConceptUpdatePayload
		err = decodePayload(op, &p)
		m.name(p.ConceptID)
		if p.Properties != nil {
			to := termtypes.Concept{ID: p.ConceptID, Properties: p.Properties}
			m.limit(platstore.ConceptProjects(to))
			m.moved = append(m.moved, to)
		}
	case OpConceptDelete, OpTermAdd, OpTermUpdate, OpTermRemove, OpTermStatus:
		var p struct {
			ConceptID string `json:"concept_id"`
		}
		err = decodePayload(op, &p)
		m.name(p.ConceptID)
	case OpRelationAdd:
		var p RelationAddPayload
		err = decodePayload(op, &p)
		m.name(p.Relation.SourceID, p.Relation.TargetID)
		if p.Replaces != nil {
			m.name(p.Replaces.SourceID, p.Replaces.TargetID)
		}
	case OpRelationRemove:
		var p RelationRemovePayload
		err = decodePayload(op, &p)
		removes = p.RelationID
		if p.Relation != nil {
			m.name(p.Relation.SourceID, p.Relation.TargetID)
		}
	case OpLogRelease:
		var p LogReleasePayload
		err = decodePayload(op, &p)
		if p.ProjectID != "" {
			m.limit([]string{p.ProjectID})
		}
	default:
		return "", false
	}
	return removes, err == nil
}

// Edit is one edit of a change-set: an operation, or one of the waiting
// operations that a release puts in force.
type Edit struct {
	// Concepts are the concepts it edits: each as the workspace holds it, as
	// the change-set creates it, and as the operation writes where it applies.
	Concepts []termtypes.Concept
	// Unknown is set when the workspace holds one of the concepts no longer.
	Unknown bool
	// Unread is set when the operation cannot be read, or its type is unknown.
	// What it edits is unknown too, so nobody may make it.
	Unread bool
	// Waiting is the operation of the context log of Project that it puts in
	// force, for an edit of a release.
	Project, Waiting string
}

// EditsOf answers what each change-set edits, one by one in the order of its
// operations.
func (e *Engine) EditsOf(ctx context.Context, sets ...[]ChangeSetOp) ([][]Edit, error) {
	out, named := make([][]Edit, len(sets)), make([][]*mentions, len(sets))
	creates, ids := make([]map[string]termtypes.Concept, len(sets)), map[string]bool{}
	for i, ops := range sets {
		creates[i] = map[string]termtypes.Concept{}
		for j := range ops {
			if ops[j].Op == OpLogRelease {
				var p LogReleasePayload
				if err := decodePayload(ops[j], &p); err != nil {
					return nil, err
				}
				for _, waiting := range p.Ops {
					out[i], named[i] = append(out[i], Edit{Project: p.ProjectID, Waiting: waiting}), append(named[i], nil)
				}
				continue
			}
			m, err := e.mentionsOf(ctx, ChangeSet{}, []*ChangeSetOp{&ops[j]})
			if err != nil {
				return nil, err
			}
			out[i], named[i] = append(out[i], Edit{}), append(named[i], m)
			maps.Copy(creates[i], m.creates)
			maps.Copy(ids, m.concepts)
		}
	}
	held, err := e.heldConcepts(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range sets {
		for j, m := range named[i] {
			if m == nil {
				continue
			}
			edit := &out[i][j]
			edit.Unknown, edit.Unread = m.gone, m.unread
			for id := range m.concepts {
				cp, holds := held[id]
				created, made := creates[i][id]
				if holds {
					edit.Concepts = append(edit.Concepts, cp)
				}
				if made {
					edit.Concepts = append(edit.Concepts, created)
				}
				edit.Unknown = edit.Unknown || !holds && !made
			}
			edit.Concepts = append(edit.Concepts, m.moved...)
		}
	}
	return out, nil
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
				var created termtypes.Concept
				created, known = m.creates[cid]
				projects = platstore.ConceptProjects(created)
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

// heldConcepts reads those of the concepts ids that the workspace holds.
func (e *Engine) heldConcepts(ctx context.Context, ids map[string]bool) (map[string]termtypes.Concept, error) {
	out := make(map[string]termtypes.Concept, len(ids))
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
				out[cp.ID] = cp
			}
		}
	default:
		for id := range ids {
			cp, held, err := e.concepts.GetConcept(ctx, id)
			if err != nil {
				return nil, fmt.Errorf("read concept %q: %w", id, err)
			}
			if held {
				out[id] = cp
			}
		}
	}
	return out, nil
}

// conceptLimits answers the projects each concept is limited to, none for a
// concept of the whole workspace. A concept the workspace no longer holds has
// the limit its history records. One it never held is not in the answer.
func (e *Engine) conceptLimits(ctx context.Context, workspaceID string, ids map[string]bool) (map[string][]string, error) {
	out := make(map[string][]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	held, err := e.heldConcepts(ctx, ids)
	if err != nil {
		return nil, err
	}
	for id, cp := range held {
		out[id] = platstore.ConceptProjects(cp)
	}

	gone := make([]string, 0, len(ids)-len(out))
	for id := range ids {
		if _, held := out[id]; !held {
			gone = append(gone, id)
		}
	}
	var latest map[string]*ConceptRevision
	if len(gone) >= manyConcepts {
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
