package admission

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// ProjectTerms is one project's terms as its admitted log folds them, with
// where the server accepted the write that last put each concept.
type ProjectTerms struct {
	Project string
	Fold    *projector.TermsFold
	// Put is the entry of each concept's last put, by concept.
	Put map[string]Entry
}

// TermsOf is fold, read from the admitted entries of project's log.
func TermsOf(project string, fold *projector.TermsFold, admitted []Entry) ProjectTerms {
	byOp := make(map[string]Entry, len(admitted))
	for _, e := range admitted {
		byOp[e.Op.ID] = e
	}
	out := ProjectTerms{Project: project, Fold: fold, Put: make(map[string]Entry, len(fold.Concepts))}
	for _, c := range fold.Concepts {
		out.Put[c.ID] = byOp[fold.Revisions[c.ID]]
	}
	return out
}

// WorkspaceTerms is a workspace's terms as the logs of its bound projects
// hold them, sorted by id.
type WorkspaceTerms struct {
	Concepts  []WorkspaceConcept
	Relations []WorkspaceRelation
}

// WorkspaceConcept is the version of a concept that stands in a workspace.
type WorkspaceConcept struct {
	Concept termtypes.Concept
	// Stream is the stream the version was put on, and Op the operation that
	// put it.
	Stream string
	Op     string
	// Projects are the projects whose logs hold the concept, sorted. Widened
	// reports one in force in every project.
	Projects []string
	Widened  bool
}

// WorkspaceRelation is a relation with the stream it was put on.
type WorkspaceRelation struct {
	Relation termtypes.ConceptRelation
	Stream   string
}

// MergeTerms merges the folds of a workspace's projects. A concept applies in
// the projects whose logs hold it, and in every project once widened. Of the
// versions several logs hold, the one the server accepted last stands, never
// the one with the highest operation id, which a client chose. A relation
// stands while both of its concepts do. The order folds arrive in changes
// nothing.
func MergeTerms(folds []ProjectTerms) WorkspaceTerms {
	folds = slices.SortedFunc(slices.Values(folds), func(a, b ProjectTerms) int { return strings.Compare(a.Project, b.Project) })
	type version struct {
		project string
		concept termtypes.Concept
		stream  string
		entry   Entry
	}
	versions := map[string][]version{}
	widened := map[string]bool{}
	relations := map[string]WorkspaceRelation{}
	for _, f := range folds {
		for _, c := range f.Fold.Concepts {
			versions[c.ID] = append(versions[c.ID], version{f.Project, c, f.Fold.Streams[c.ID], f.Put[c.ID]})
		}
		maps.Copy(widened, f.Fold.Widened)
		for _, r := range f.Fold.Relations {
			relations[r.ID] = WorkspaceRelation{Relation: r, Stream: f.Fold.RelationStreams[r.ID]}
		}
	}
	var out WorkspaceTerms
	for _, id := range slices.Sorted(maps.Keys(versions)) {
		vs := versions[id]
		newest := slices.MaxFunc(vs, func(a, b version) int {
			if a.entry.AcceptedAt != b.entry.AcceptedAt {
				return cmp.Compare(a.entry.AcceptedAt, b.entry.AcceptedAt)
			}
			if a.entry.Accepted != b.entry.Accepted {
				return cmp.Compare(a.entry.Accepted, b.entry.Accepted)
			}
			return strings.Compare(a.project, b.project)
		})
		projects := make([]string, 0, len(vs))
		for _, v := range vs {
			projects = append(projects, v.project)
		}
		slices.Sort(projects)
		out.Concepts = append(out.Concepts, WorkspaceConcept{
			Concept: newest.concept, Stream: newest.stream, Op: newest.entry.Op.ID,
			Projects: slices.Compact(projects), Widened: widened[id],
		})
	}
	for _, id := range slices.Sorted(maps.Keys(relations)) {
		r := relations[id]
		if len(versions[r.Relation.SourceID]) > 0 && len(versions[r.Relation.TargetID]) > 0 {
			out.Relations = append(out.Relations, r)
		}
	}
	return out
}
