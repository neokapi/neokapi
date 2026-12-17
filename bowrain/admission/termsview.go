package admission

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// termsView reads what the logs of a workspace fold to for the concepts and
// relations a change touches, as the rows hold them (termslog.Log.Fold): each
// project's log through the gate, and of a concept several logs hold, the
// version the server accepted last. It folds only the operations that touch
// what is asked for.
type termsView struct {
	tx      platstore.ContextTx
	batch   []platstore.ContextObject
	project string

	loaded   bool
	projects []*viewProject
}

// viewProject is one project's admitted log, with what each operation
// touches.
type viewProject struct {
	id      string
	key     workspace.ProjectKey
	entries []Entry
	touches map[string]footprint
}

// footprint is the concepts and relations a terms write names.
type footprint struct{ concepts, relations []string }

// termsState is the part of a workspace's terms a change touches.
type termsState struct {
	concepts  map[string]termtypes.Concept
	relations map[string]termtypes.ConceptRelation
	// own names the concepts the project's own log holds. A concept applies
	// in the projects whose logs hold it.
	own map[string]bool
}

func (v *termsView) load(ctx context.Context) error {
	if v.loaded {
		return nil
	}
	projects, err := v.tx.WorkspaceProjects(ctx, v.project)
	if err != nil {
		return err
	}
	for _, p := range projects {
		key := workspace.ProjectKey(p.Key)
		if key == "" {
			continue
		}
		entries, err := ReadProjectLog(ctx, v.tx, p.ID, key)
		if err != nil {
			return err
		}
		judged, err := ReadJudged(ctx, v.tx, p.ID)
		if err != nil {
			return err
		}
		admitted, _ := (&Gate{}).Admit(entries, judged)
		vp := &viewProject{id: p.ID, key: key, entries: admitted, touches: map[string]footprint{}}
		for _, e := range admitted {
			if err := v.index(ctx, vp, e.Op); err != nil {
				return err
			}
		}
		v.projects = append(v.projects, vp)
	}
	v.loaded = true
	return nil
}

// index records what a terms write touches.
func (v *termsView) index(ctx context.Context, p *viewProject, op workspace.Op) error {
	if op.Kind != projector.KindTerms {
		return nil
	}
	change, err := projector.TermsChangeOf(ctx, v.blobs(p.id), op)
	if err != nil {
		return err
	}
	p.touches[op.ID] = footprintOf(change)
	return nil
}

func footprintOf(c projector.TermsChange) footprint {
	var out footprint
	for _, concept := range c.PutConcepts {
		out.concepts = append(out.concepts, concept.ID)
	}
	out.concepts = append(out.concepts, c.DeleteConcepts...)
	for _, r := range c.PutRelations {
		out.relations = append(out.relations, r.ID)
		out.concepts = append(out.concepts, r.SourceID, r.TargetID)
	}
	out.relations = append(out.relations, c.DeleteRelations...)
	return out
}

// own is the project the append lands in.
func (v *termsView) own(ctx context.Context) (*viewProject, error) {
	if err := v.load(ctx); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(v.projects, func(p *viewProject) bool { return p.id == v.project })
	if i < 0 {
		return nil, nil
	}
	return v.projects[i], nil
}

// at folds what the workspace holds of the named concepts and relations once
// the project's log also holds ops, accepted after everything in it.
func (v *termsView) at(ctx context.Context, want footprint, ops []workspace.Op) (termsState, error) {
	out := termsState{concepts: map[string]termtypes.Concept{}, relations: map[string]termtypes.ConceptRelation{}, own: map[string]bool{}}
	if err := v.load(ctx); err != nil {
		return out, err
	}
	concepts, relations := setOf(want.concepts), setOf(want.relations)
	newest := map[string]Entry{}
	for _, p := range v.projects {
		entries := p.entries
		if p.id == v.project {
			entries = withAccepted(entries, ops)
			for _, op := range ops {
				if _, ok := p.touches[op.ID]; !ok {
					if err := v.index(ctx, p, op); err != nil {
						return out, err
					}
				}
			}
		}
		// A relation stands only while its concepts do, so what joins a
		// wanted relation is folded with it.
		joined := maps.Clone(concepts)
		for _, e := range entries {
			if t := p.touches[e.Op.ID]; anyIn(t.relations, relations) {
				for _, id := range t.concepts {
					joined[id] = true
				}
			}
		}
		byID := map[string]Entry{}
		var subset []Entry
		for _, e := range entries {
			// The gate applied the verdicts already. Left in, one that
			// demoted an operation would hide what it changes now that it
			// is sent again.
			if e.Op.Kind == workspace.OpGateVerdict {
				continue
			}
			t, isTerms := p.touches[e.Op.ID]
			if isTerms && !anyIn(t.concepts, joined) && !anyIn(t.relations, relations) {
				continue
			}
			subset = append(subset, e)
			byID[e.Op.ID] = e
		}
		fold, err := projector.FoldTerms(ctx, gatedOn(v.blobs(p.id), subset), p.key, time.Time{}, nil)
		if err != nil {
			return out, err
		}
		for _, c := range fold.Concepts {
			if !joined[c.ID] {
				continue
			}
			if p.id == v.project {
				out.own[c.ID] = true
			}
			e := byID[fold.Revisions[c.ID]]
			if at, ok := newest[c.ID]; !ok || acceptedAfter(e, at) {
				newest[c.ID] = e
				out.concepts[c.ID] = c
			}
		}
		for _, r := range fold.Relations {
			if relations[r.ID] {
				out.relations[r.ID] = r
			}
		}
	}
	return out, nil
}

// withAccepted appends ops to a log's entries, accepted last and in order.
func withAccepted(entries []Entry, ops []workspace.Op) []Entry {
	out := slices.Clone(entries)
	for i, op := range ops {
		out = append(out, Entry{Op: op, AcceptedAt: int64(^uint64(0) >> 1), Accepted: int64(len(entries) + i + 1)})
	}
	return out
}

// acceptedAfter reports whether the server accepted a after b.
func acceptedAfter(a, b Entry) bool {
	if a.AcceptedAt != b.AcceptedAt {
		return a.AcceptedAt > b.AcceptedAt
	}
	return a.Accepted > b.Accepted
}

// undone is what a reset changes: what the operations touch that it sets
// aside, or that it puts back by setting an earlier reset aside.
func (v *termsView) undone(ctx context.Context, reset workspace.Op, ops []workspace.Op) (footprint, error) {
	p, err := v.own(ctx)
	if err != nil || p == nil {
		return footprint{}, err
	}
	var held []workspace.Op
	for _, e := range withAccepted(p.entries, ops) {
		held = append(held, e.Op)
	}
	before := workspace.SetAside(held)
	after := workspace.SetAside(append(slices.Clone(held), reset))
	var out footprint
	for _, op := range held {
		if op.Kind != projector.KindTerms || before[op.ID] == after[op.ID] {
			continue
		}
		t, ok := p.touches[op.ID]
		if !ok {
			if err := v.index(ctx, p, op); err != nil {
				return out, err
			}
			t = p.touches[op.ID]
		}
		out.concepts = append(out.concepts, t.concepts...)
		out.relations = append(out.relations, t.relations...)
	}
	return out, nil
}

// blobs reads the blobs a project's operations name, those the append carries
// included.
func (v *termsView) blobs(projectID string) projector.LogReader {
	return blobReader{&logTx{tx: v.tx, project: Project{ID: projectID}, batch: Batch{Objects: v.batch}}}
}

// foldLog is a log's entries in the order a fold reads them, with the blobs
// they name.
type foldLog struct {
	projector.LogReader
	ops []workspace.Op
}

func gatedOn(blobs projector.LogReader, entries []Entry) projector.LogReader {
	ops := make([]workspace.Op, 0, len(entries))
	for _, e := range entries {
		ops = append(ops, e.Op)
	}
	workspace.SortOps(ops)
	for i := range ops {
		ops[i].Seq = int64(i + 1)
	}
	return foldLog{LogReader: blobs, ops: ops}
}

// Select implements projector.LogReader.
func (l foldLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	return selectOps(l.ops, q), nil
}

func setOf(ids []string) map[string]bool {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out
}

func anyIn(ids []string, set map[string]bool) bool {
	return slices.ContainsFunc(ids, func(id string) bool { return set[id] })
}
