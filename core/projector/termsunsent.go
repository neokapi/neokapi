package projector

import (
	"context"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// UnsentTerms is what a checkout changed in the project's terms and has sent
// to nobody: the changes of each concept, and what each relation was before.
// A pull that copies what the venue holds makes these changes in it again
// (Merge, KeepsRelation), so a person's edit outlives a pull that comes before
// its push.
type UnsentTerms struct {
	concepts  map[string]unsentConcept
	relations map[string][]termtypes.ConceptRelation
}

// unsentConcept is the unsent writes of one concept, in log order.
type unsentConcept struct {
	edits []conceptEdit
	// later says that somebody else's write of the concept reached the log
	// after the first of them, and that the last of them stands over it.
	later bool
}

// conceptEdit is one unsent write of a concept: the changes it made, or the
// removal of the concept as it was.
type conceptEdit struct {
	changes []venue.FieldChange
	removed *termtypes.Concept
}

// MergedConcept is the venue's record of a concept with a checkout's unsent
// changes made in it.
type MergedConcept struct {
	Concept termtypes.Concept
	// Removed says that the checkout removed the concept.
	Removed bool
	// BothChanged says that somebody else changed what the checkout changed.
	// The version that stands there is the one the log lets stand, and the
	// venue's where the log holds no write that made it.
	BothChanged bool
}

// Merge returns the venue's record of a concept with the unsent changes made
// in it.
func (u *UnsentTerms) Merge(theirs termtypes.Concept) (MergedConcept, error) {
	out := MergedConcept{Concept: theirs}
	if u == nil {
		return out, nil
	}
	mine := u.concepts[theirs.ID]
	open := venue.OpenConcept(theirs)
	for _, e := range mine.edits {
		if e.removed != nil {
			since, err := venue.ConceptChanges(*e.removed, open.Concept())
			if err != nil {
				return MergedConcept{}, err
			}
			if len(since) > 0 {
				out.BothChanged = true
				if !mine.later {
					continue
				}
			}
			// A concept put again after its removal starts from nothing.
			out.Removed = true
			out.Concept = termtypes.Concept{ID: theirs.ID, CreatedAt: theirs.CreatedAt}
			open = venue.OpenConcept(out.Concept)
			continue
		}
		out.Removed = false
		if err := open.Make(e.changes); err != nil {
			return MergedConcept{}, err
		}
		var err error
		if out.Concept, err = venue.ReplayConcept(out.Concept, e.changes); err != nil {
			return MergedConcept{}, err
		}
	}
	if len(open.Open) > 0 {
		out.BothChanged = true
	}
	if !mine.later {
		out.Concept = open.Concept()
	}
	return out, nil
}

// KeepsRelation reports whether the checkout changed or removed a relation that
// the venue holds as it was before.
func (u *UnsentTerms) KeepsRelation(theirs termtypes.ConceptRelation, same func(a, b termtypes.ConceptRelation) bool) bool {
	return u != nil && slices.ContainsFunc(u.relations[theirs.ID], func(was termtypes.ConceptRelation) bool { return same(was, theirs) })
}

// TermsUnsent returns the terms writes of this checkout that no remote holds.
// pulled names the operations a pull read (workspace.Workspace.PulledOps) and
// known those a remote holds (workspace.Workspace.RemoteOps). A write changed
// what differs from the concept as the log held it when the write was recorded.
func TermsUnsent(ctx context.Context, log LogReader, key workspace.ProjectKey, pulled, known map[string]bool) (*UnsentTerms, error) {
	ops, err := projectOps(ctx, log, key, KindTerms, time.Time{})
	if err != nil {
		return nil, err
	}
	unsent := func(op workspace.Op) bool { return !op.Received && !pulled[op.ID] && !known[op.ID] }
	if !slices.ContainsFunc(ops, unsent) {
		return nil, nil
	}
	out := &UnsentTerms{concepts: map[string]unsentConcept{}, relations: map[string][]termtypes.ConceptRelation{}}
	concepts, relations := versions[termtypes.Concept]{}, versions[termtypes.ConceptRelation]{}
	err = decodeEach(ctx, log, ops, func(op workspace.Op, origin Origin, steps []step) {
		w := write{op: op.ID, seq: op.Seq, mine: unsent(op) && origin.By != OriginPull, theirs: pulled[op.ID]}
		for _, s := range steps {
			for i := range s.PutConcepts {
				c := terms.NormalizedConcept(s.PutConcepts[i])
				concepts.add(c.ID, w, &c)
			}
			for _, id := range s.DeleteConcepts {
				concepts.add(id, w, nil)
			}
			for i := range s.PutRelations {
				relations.add(s.PutRelations[i].ID, w, &s.PutRelations[i])
			}
			for _, id := range s.DeleteRelations {
				relations.add(id, w, nil)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	for id, all := range concepts {
		edits, err := conceptEdits(all)
		if err != nil {
			return nil, err
		}
		if len(edits) > 0 {
			out.concepts[id] = unsentConcept{edits: edits, later: all.mineLater()}
		}
	}
	for id, all := range relations {
		for i, v := range all {
			if was := all.before(i); v.mine && was != nil {
				out.relations[id] = append(out.relations[id], *was)
			}
		}
	}
	return out, nil
}

// conceptEdits are the unsent writes among a concept's versions.
func conceptEdits(all timeline[termtypes.Concept]) ([]conceptEdit, error) {
	var out []conceptEdit
	for i, v := range all {
		if !v.mine {
			continue
		}
		was := all.before(i)
		if v.record == nil {
			if was != nil {
				out = append(out, conceptEdit{removed: was})
			}
			continue
		}
		var from termtypes.Concept
		if was != nil {
			from = *was
		}
		changes, err := venue.ConceptChanges(from, *v.record)
		if err != nil {
			return nil, err
		}
		out = append(out, conceptEdit{changes: changes})
	}
	return out, nil
}

// write is the operation that wrote a version: mine is one no remote holds,
// and theirs one a pull read.
type write struct {
	op           string
	seq          int64
	mine, theirs bool
}

// version is one write of a record, nil for a removal.
type version[T any] struct {
	write
	record *T
}

// timeline holds a record's versions in log order.
type timeline[T any] []version[T]

type versions[T any] map[string]timeline[T]

func (v versions[T]) add(id string, w write, record *T) {
	v[id] = append(v[id], version[T]{write: w, record: record})
}

// mineLater reports whether the log received a write of somebody else after
// the first unsent one, and the last unsent one stands over all of those.
func (h timeline[T]) mineLater() bool {
	first := slices.IndexFunc(h, func(v version[T]) bool { return v.mine })
	if first < 0 {
		return false
	}
	met, later := false, false
	for _, v := range h {
		switch {
		case v.mine:
			later = true
		case v.theirs && v.seq > h[first].seq:
			met, later = true, false
		}
	}
	return met && later
}

// before is the record as the log held it when version i was written: the
// latest version of those the log had received by then.
func (h timeline[T]) before(i int) *T {
	for j, v := range slices.Backward(h) {
		if v.seq < h[i].seq || (j < i && v.op == h[i].op) {
			return v.record
		}
	}
	return nil
}
