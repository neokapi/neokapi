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

	loaded bool
	bound  []string
	// concepts names the projects each concept applies in, relations the
	// concepts each relation joins, and holders the projects whose logs
	// hold each relation.
	concepts  map[string][]string
	relations map[string][]string
	holders   map[string][]string
}

// load reads the workspace once.
func (r *txReach) load(ctx context.Context) error {
	if r.loaded {
		return nil
	}
	projects, err := r.tx.WorkspaceProjects(ctx, r.project)
	if err != nil {
		return err
	}
	r.concepts, r.relations, r.holders = map[string][]string{}, map[string][]string{}, map[string][]string{}
	widened := map[string]bool{}
	for _, p := range projects {
		if p.Key == "" {
			continue
		}
		r.bound = append(r.bound, p.ID)
		entries, err := ReadProjectLog(ctx, r.tx, p.ID, workspace.ProjectKey(p.Key))
		if err != nil {
			return err
		}
		judged, err := ReadJudged(ctx, r.tx, p.ID)
		if err != nil {
			return err
		}
		logs := []projector.LogReader{unjudgedLog{tx: r.tx, project: p.ID, entries: entries}}
		admitted, _ := (&Gate{}).Admit(entries, judged)
		if storeWrites(admitted) != storeWrites(entries) {
			logs = append(logs, GatedReader(r.tx, p.ID, admitted))
		}
		for _, log := range logs {
			fold, err := projector.FoldTerms(ctx, log, workspace.ProjectKey(p.Key), time.Time{}, nil)
			if err != nil {
				return err
			}
			for _, c := range fold.Concepts {
				r.concepts[c.ID] = appendNew(r.concepts[c.ID], p.ID)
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

// Bound implements Reach.
func (r *txReach) Bound(ctx context.Context) ([]string, error) {
	if err := r.load(ctx); err != nil {
		return nil, err
	}
	return r.bound, nil
}

// ConceptProjects implements Reach.
func (r *txReach) ConceptProjects(ctx context.Context, conceptID string) ([]string, bool, error) {
	if err := r.load(ctx); err != nil {
		return nil, false, err
	}
	projects, ok := r.concepts[conceptID]
	return projects, ok, nil
}

// RelationConcepts implements Reach.
func (r *txReach) RelationConcepts(ctx context.Context, relationID string) ([]string, bool, error) {
	if err := r.load(ctx); err != nil {
		return nil, false, err
	}
	concepts, ok := r.relations[relationID]
	return concepts, ok, nil
}

// unjudgedLog is a project's log with every operation it holds and no
// verdict, read on the store's transaction (projector.LogReader).
type unjudgedLog struct {
	tx      platstore.ContextTx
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
	return blobReader{l: &logTx{tx: l.tx, project: Project{ID: l.project}}}.Blob(ctx, digest)
}
