package admission

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// txReach works out where a write lands from the logs of the workspace's
// bound projects, as the store's transaction reads them. It never finds a
// write landing in fewer projects than it does. A concept lands in a project
// whose log holds it, as anyone wrote it: every operation is read, suggestions
// included. It also lands wherever it is in force: a removal or a narrowing
// that stands as a suggestion takes it out of nothing.
type txReach struct {
	tx      platstore.ContextTx
	project string
	// logs, when set, are the bound projects' logs, read already, and blobs
	// is where their blobs are read from instead of tx.
	logs  []projectLog
	blobs ObjectReader

	loaded bool
	bound  []string
	// open are the open suggestions of each project's log.
	open map[string][]workspace.Op
	// concepts names the projects each concept applies in, places the
	// coordinates each log last put it at, relations the concepts each
	// relation joins, and holders the projects whose logs hold each relation.
	concepts  map[string][]string
	places    map[string][]map[string]string
	relations map[string][]string
	holders   map[string][]string
}

// load reads the workspace once.
func (r *txReach) load(ctx context.Context) error {
	if r.loaded {
		return nil
	}
	if r.logs == nil {
		listed, err := r.tx.WorkspaceProjects(ctx, r.project)
		if err != nil {
			return err
		}
		if r.logs, err = readLogs(ctx, r.tx, boundProjects(listed)); err != nil {
			return err
		}
	}
	var blobs ObjectReader = r.tx
	if r.blobs != nil {
		blobs = r.blobs
	}
	r.concepts, r.relations, r.holders = map[string][]string{}, map[string][]string{}, map[string][]string{}
	r.places, r.open = map[string][]map[string]string{}, map[string][]workspace.Op{}
	widened := map[string]bool{}
	r.bound = nil
	for _, l := range r.logs {
		p := l.project
		r.bound = append(r.bound, p.ID)
		logs := []projector.LogReader{unjudgedLog{blobs: blobs, project: p.ID, entries: l.entries}}
		admitted, open := (&Gate{}).Admit(l.entries, l.judged)
		r.open[p.ID] = open
		if storeWrites(admitted) != storeWrites(l.entries) {
			logs = append(logs, GatedReader(blobs, p.ID, admitted))
		}
		for n, log := range logs {
			fold, err := projector.FoldTerms(ctx, log, p.Key, time.Time{}, nil)
			if err != nil {
				return err
			}
			if n == 0 {
				WarnUnread(ctx, p.ID, fold.Unread)
			}
			for _, c := range fold.Concepts {
				r.concepts[c.ID] = appendNew(r.concepts[c.ID], p.ID)
				r.places[c.ID] = append(r.places[c.ID], c.Coordinates())
			}
			for id := range fold.Widened {
				widened[id] = true
			}
			for _, rel := range fold.Relations {
				r.addRelation(rel)
				r.holders[rel.ID] = appendNew(r.holders[rel.ID], p.ID)
			}
		}
	}
	for id := range widened {
		r.concepts[id] = slices.Clone(r.bound)
	}
	r.loaded = true
	return nil
}

// boundProjects are the projects whose context is bound to a key.
func boundProjects(listed []platstore.ContextProject) []Project {
	var out []Project
	for _, p := range listed {
		if p.Key != "" {
			out = append(out, Project{ID: p.ID, Key: workspace.ProjectKey(p.Key)})
		}
	}
	return out
}

// Holding returns the bound projects whose logs hold the write op as an open
// suggestion.
func (r *txReach) Holding(ctx context.Context, op workspace.Op) ([]string, error) {
	if err := r.load(ctx); err != nil {
		return nil, err
	}
	var out []string
	for _, p := range r.bound {
		if slices.ContainsFunc(r.open[p], func(o workspace.Op) bool { return sameWrite(o, op) }) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (r *txReach) addRelation(rel termtypes.ConceptRelation) {
	for _, id := range []string{rel.SourceID, rel.TargetID} {
		r.relations[rel.ID] = appendNew(r.relations[rel.ID], id)
	}
}

func appendNew(list []string, id string) []string {
	if slices.Contains(list, id) {
		return list
	}
	return append(list, id)
}

// storeWrites counts the operations that write terms or where they apply.
func storeWrites(entries []Entry) int {
	n := 0
	for _, e := range entries {
		if e.Op.Kind == projector.KindTerms || e.Op.Kind == projector.KindRules {
			n++
		}
	}
	return n
}

// Holdings is what the logs of a workspace's bound projects hold, as a
// store transaction reads them: the projects each concept applies in (every
// bound project for a widened one), and the projects whose logs hold each
// relation.
type Holdings struct {
	Concepts  map[string][]string
	Relations map[string][]string
}

// ConceptIn reports whether the concept applies in the project.
func (h Holdings) ConceptIn(conceptID, projectID string) bool {
	return slices.Contains(h.Concepts[conceptID], projectID)
}

// RelationIn reports whether the project's log holds the relation.
func (h Holdings) RelationIn(relationID, projectID string) bool {
	return slices.Contains(h.Relations[relationID], projectID)
}

// HoldingsOf reads what the logs of projectID's workspace hold, on tx. A
// caller that writes from it holds the workspace's lock
// (ContextTx.LockWorkspace) first, so no append changes it in between.
func HoldingsOf(ctx context.Context, tx platstore.ContextTx, projectID string) (Holdings, error) {
	r := &txReach{tx: tx, project: projectID}
	if err := r.load(ctx); err != nil {
		return Holdings{}, err
	}
	return Holdings{Concepts: r.concepts, Relations: r.holders}, nil
}

// Bound returns the projects of the workspace whose logs are bound.
func (r *txReach) Bound(ctx context.Context) ([]string, error) {
	if err := r.load(ctx); err != nil {
		return nil, err
	}
	return r.bound, nil
}

// ConceptProjects returns the projects a concept applies in, every bound
// project once it is widened. held is false for a concept no project holds.
func (r *txReach) ConceptProjects(ctx context.Context, conceptID string) (projects []string, held bool, err error) {
	if err := r.load(ctx); err != nil {
		return nil, false, err
	}
	projects, held = r.concepts[conceptID]
	return projects, held, nil
}

// conceptPlaces are the coordinates the logs hold a concept at, as anyone
// wrote it. One that no log holds has a single place, the whole project.
func (r *txReach) conceptPlaces(ctx context.Context, conceptID string) ([]map[string]string, error) {
	if err := r.load(ctx); err != nil {
		return nil, err
	}
	if places := r.places[conceptID]; len(places) > 0 {
		return places, nil
	}
	return []map[string]string{nil}, nil
}

// RelationConcepts returns the two concepts a relation joins. held is false for
// a relation no project holds.
func (r *txReach) RelationConcepts(ctx context.Context, relationID string) (concepts []string, held bool, err error) {
	if err := r.load(ctx); err != nil {
		return nil, false, err
	}
	concepts, held = r.relations[relationID]
	return concepts, held, nil
}

// unjudgedLog is a project's log with every operation it holds and no
// verdict, read on the store's transaction (projector.LogReader).
type unjudgedLog struct {
	blobs   ObjectReader
	project string
	entries []Entry
}

func (l unjudgedLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	var out []workspace.Op
	for i, e := range l.entries {
		op := e.Op
		op.Seq = int64(i + 1)
		if op.Kind == workspace.OpGateVerdict || op.Seq <= q.After ||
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

func (l unjudgedLog) Blob(ctx context.Context, digest string) ([]byte, error) {
	return ObjectBlobs{R: l.blobs, ProjectID: l.project}.Blob(ctx, digest)
}
