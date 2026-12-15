package store

import (
	"context"
	"encoding/json"
)

// OverlayStore is the optional capability behind an overlay
// stream (#4487). An overlay starts empty and holds only the items a preview
// push found different from its parent; every other item is read from the
// parent.
type OverlayStore interface {
	// CopyItemsFromParent copies the named items of the overlay's parent
	// into the overlay, with their blocks, translations and decisions, so a
	// preview that changes part of an item keeps the parent's translations of
	// the rest. Items the overlay holds already, or the parent lacks, are
	// skipped.
	CopyItemsFromParent(ctx context.Context, projectID, overlay string, items []string) error
}

// Overlays finds the overlay store behind a content store, looking through
// any decorator that names what it wraps.
func Overlays(cs ContentStore) (OverlayStore, bool) {
	for cs != nil {
		if s, ok := cs.(OverlayStore); ok {
			return s, true
		}
		inner, ok := cs.(interface{ Unwrap() ContentStore })
		if !ok {
			return nil, false
		}
		cs = inner.Unwrap()
	}
	return nil, false
}

// StreamPropertyRemoved is the overlay stream property that lists, as a JSON
// array, the items of the parent the change removes. An overlay holds
// no row for an item it removes, so the list is the record of the removal.
const StreamPropertyRemoved = StreamPropertyOverlayPrefix + "removed"

// StreamPropertyPreviewedAt is the overlay stream property that holds the
// time of its latest preview push, in RFC 3339.
const StreamPropertyPreviewedAt = StreamPropertyOverlayPrefix + "previewed_at"

// OverlayRemoved returns the items of the parent an overlay's change
// removes, as its latest preview recorded them.
func (s *Stream) OverlayRemoved() []string {
	if s == nil || s.Properties == nil {
		return nil
	}
	var removed []string
	if err := json.Unmarshal([]byte(s.Properties[StreamPropertyRemoved]), &removed); err != nil {
		return nil
	}
	return removed
}
