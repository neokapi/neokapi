package refcache

import (
	"maps"

	"github.com/neokapi/neokapi/core/ref"
)

// Clone returns a copy of the cache that shares nothing with it. A holder
// keeps one as the record of what it read, to tell later which fields it
// changed (Merge).
func (c *Cache) Clone() *Cache {
	if c == nil {
		return nil
	}
	out := *c
	out.Streams = maps.Clone(c.Streams)
	out.DecisionPositions = maps.Clone(c.DecisionPositions)
	return &out
}

// Merge returns the cache a holder saves over the file. The file belongs to
// every holder on the checkout and each saves the whole of it. A holder that
// saved what it loaded would put back a value another one has replaced since.
//
// read is the cache as this holder read it, held is what it holds now, and
// file is what the file holds now, for the same destination. The caller holds
// the lock that orders the file's writers.
//
// A field this holder did not change is saved as the file holds it. A field it
// changed is saved by the field's own rule, given where the field is set
// below.
func Merge(read, held, file *Cache) *Cache {
	if held == nil {
		return file.Clone()
	}
	if read == nil {
		read = &Cache{}
	}
	if file == nil {
		file = &Cache{}
	}
	// The destination is the holder's: Load gives an empty cache for a file
	// that belongs to another one.
	out := &Cache{
		ServerURL:  held.ServerURL,
		ProjectID:  held.ProjectID,
		StoreID:    file.StoreID,
		ObservedAt: file.ObservedAt,
		Streams:    map[string]ref.Ref{},
	}
	// A store id the holder bound names the store its positions describe.
	if held.StoreID != read.StoreID {
		out.StoreID = held.StoreID
	}
	// The time of the last contact only reports: the later of the two.
	if held.ObservedAt.After(out.ObservedAt) {
		out.ObservedAt = held.ObservedAt
	}
	for name := range file.Streams {
		out.Streams[name] = mergeRef(read.Streams[name], held.Streams[name], file.Streams[name])
	}
	for name := range held.Streams {
		out.Streams[name] = mergeRef(read.Streams[name], held.Streams[name], file.Streams[name])
	}
	// A ledger position the holder changed is the holder's, a dropped one
	// included: it is what the holder's own pull read through. Any other is
	// the file's. A position another holder dropped stays dropped, as a
	// content position another holder started again does: it was dropped
	// because the store it described is gone, and the cost of keeping it
	// dropped is one read of the whole ledger.
	positions := maps.Clone(file.DecisionPositions)
	for _, names := range []map[string]int64{read.DecisionPositions, held.DecisionPositions} {
		for name := range names {
			r := read.DecisionPositions[name]
			if r != 0 && file.DecisionPositions[name] == 0 {
				continue
			}
			if h := held.DecisionPositions[name]; h != r {
				if positions == nil {
					positions = map[string]int64{}
				}
				positions[name] = h
				if h == 0 {
					delete(positions, name)
				}
			}
		}
	}
	if len(positions) > 0 {
		out.DecisionPositions = positions
	}
	return out
}

// mergeRef is Merge for one stream's ref.
func mergeRef(read, held, file ref.Ref) ref.Ref {
	out := file
	// A position moves forward: the later of the holder's and the file's.
	// A restart is the exception, and it stands whoever made it. A forced
	// pull and a new store start a stream again, and leave a position below
	// the one that was there. When the holder did that, its position is
	// below the one it read. When another holder did, the file's is: the
	// position this holder moved on then counts in a numbering the venue no
	// longer uses, and saving it would skip every change between the two.
	switch {
	case held.Content == read.Content:
	case held.Content < read.Content:
		out.Content = held.Content
	case file.Content < read.Content:
	default:
		out.Content = max(held.Content, file.Content)
	}
	// An identity the holder changed is the holder's. Identities have no
	// order, so two cannot be ranked, and the holder took its value from its
	// own contact with the venue. A stale one costs a refused push or a
	// repeated pull: the venue compares what a push asserts with what it
	// holds.
	for _, component := range ref.GovernanceComponents() {
		if value := held.Identity(component); value != read.Identity(component) {
			out = out.WithIdentity(component, value)
		}
	}
	return out
}
