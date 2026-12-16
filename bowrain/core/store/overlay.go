package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/neokapi/neokapi/core/venue"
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

	// ListOverlays returns every overlay stream of every project, for the
	// idle sweep.
	ListOverlays(ctx context.Context) ([]*Stream, error)

	// SetStreamProperties sets and removes the named overlay_ properties of
	// a stream in one statement, leaving every other property as stored.
	// UpdateStream keeps the stored overlay_ properties, so this is the
	// one way to change them after the overlay is created, and no read,
	// modify and write of the whole map can undo a change made here.
	SetStreamProperties(ctx context.Context, projectID, stream string, set map[string]string, unset []string) error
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

// OverlayIdleAfter is how long an overlay is kept after its latest preview.
// An overlay whose change was abandoned without its origin closing it is
// deleted once this has passed (#4487).
const OverlayIdleAfter = 14 * 24 * time.Hour

// LastPreviewed returns the time of an overlay's latest preview push, or its
// creation when no preview recorded one.
func (s *Stream) LastPreviewed() time.Time {
	if s == nil {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, s.Properties[StreamPropertyPreviewedAt]); err == nil {
		return t
	}
	return s.CreatedAt
}

// The overlay stream properties of its drafting opt-in (#4487).
//
//   - DraftingBy names who turned drafting on: "member:<user id>" for a member
//     through the stream API, or "github:<login>" for a pull request label.
//   - DraftingAt holds when, in RFC 3339.
//   - DraftingHead holds the commit whose content was approved: the pull
//     request head the label was added at, or the overlay's content head
//     when a member turned drafting on.
//   - DraftingSuspended says why a fork's new head drafts nothing, for the
//     pull request check to show. It is a message; Drafts decides.
//   - ContentHead holds the commit the overlay's content was built from, as
//     the latest preview push named it. A preview clears it before its
//     content lands and records it once the content has landed.
//   - SameRepository is "true" once a forge event has shown that the pull
//     request's head is in the base repository, whose pushers have write
//     access.
//   - DraftingLabelBy holds the forge login of the member whose label
//     turned drafting on, for the pull request check to name them.
//   - DraftingRefusedBy holds the forge login of a person whose label turned
//     nothing on, because they are not a member who manages the project, so
//     the check can say why drafting stays off.
const (
	StreamPropertyDraftingBy        = StreamPropertyOverlayPrefix + "drafting_by"
	StreamPropertyDraftingAt        = StreamPropertyOverlayPrefix + "drafting_at"
	StreamPropertyDraftingHead      = StreamPropertyOverlayPrefix + "drafting_head"
	StreamPropertyDraftingSuspended = StreamPropertyOverlayPrefix + "drafting_suspended"
	StreamPropertyContentHead       = StreamPropertyOverlayPrefix + "content_head"
	StreamPropertySameRepository    = StreamPropertyOverlayPrefix + "same_repository"
	StreamPropertyDraftingLabelBy   = StreamPropertyOverlayPrefix + "drafting_label_by"
	StreamPropertyDraftingRefusedBy = StreamPropertyOverlayPrefix + "drafting_refused_by"
)

// property returns one of an overlay's properties, or "" for a stream that
// is not an overlay.
func (s *Stream) property(key string) string {
	if !s.IsOverlay() || s.Properties == nil {
		return ""
	}
	return s.Properties[key]
}

// DraftingBy returns who turned drafting on in an overlay, or "" while it is
// off.
func (s *Stream) DraftingBy() string { return s.property(StreamPropertyDraftingBy) }

// DraftingHead returns the commit whose content drafting was approved for,
// or "".
func (s *Stream) DraftingHead() string { return s.property(StreamPropertyDraftingHead) }

// DraftingSuspended returns why a fork's new head drafts nothing, or "".
func (s *Stream) DraftingSuspended() string { return s.property(StreamPropertyDraftingSuspended) }

// DraftingLabelBy returns the forge login whose label turned drafting on, or
// "".
func (s *Stream) DraftingLabelBy() string { return s.property(StreamPropertyDraftingLabelBy) }

// DraftingRefusedBy returns the forge login whose label turned nothing on, or
// "".
func (s *Stream) DraftingRefusedBy() string { return s.property(StreamPropertyDraftingRefusedBy) }

// ContentHead returns the commit the overlay's content was built from, or ""
// when the latest preview named none or its content is still landing.
func (s *Stream) ContentHead() string { return s.property(StreamPropertyContentHead) }

// Drafts reports whether AI drafts in a stream. Every stream but an overlay
// drafts. An overlay drafts once someone turned drafting on, and, when it
// is a forge's change from a repository other than the base one, only while
// its content is the content of the head that was approved: the overlay's
// content head equals its drafting head. Anything else, including a missing
// value, drafts nothing, so a fork's push after approval drafts nothing
// whatever else fails.
func (s *Stream) Drafts() bool {
	if s == nil {
		return false
	}
	if !s.IsOverlay() {
		return true
	}
	if s.DraftingBy() == "" || s.DraftingSuspended() != "" {
		return false
	}
	if s.Origin().Kind == venue.OriginPreview || s.property(StreamPropertySameRepository) == "true" {
		return true
	}
	head := s.DraftingHead()
	return head != "" && s.ContentHead() == head
}

// DraftingChange returns the property changes that turn an overlay's
// drafting on, as by, for the content of head, at a time, or off when by is
// "". Either way they end a suspension, and forget whose label set or was
// refused the earlier state.
func DraftingChange(by, head string, at time.Time) (set map[string]string, unset []string) {
	unset = []string{StreamPropertyDraftingSuspended, StreamPropertyDraftingLabelBy, StreamPropertyDraftingRefusedBy}
	if by == "" {
		return nil, append(unset, StreamPropertyDraftingBy, StreamPropertyDraftingAt, StreamPropertyDraftingHead)
	}
	set = map[string]string{
		StreamPropertyDraftingBy: by,
		StreamPropertyDraftingAt: at.UTC().Format(time.RFC3339),
	}
	if head == "" {
		unset = append(unset, StreamPropertyDraftingHead)
	} else {
		set[StreamPropertyDraftingHead] = head
	}
	return set, unset
}
