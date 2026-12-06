// Package pinned holds a project's pinned collections: named sets of context
// nodes (blocks, concepts, points, documents, decisions) a team keeps at hand
// while it works through the project.
//
// Every collection is shared with the project's team: anyone who can read the
// project sees all of them.
//
// Pinned collections are project settings (core/projectdb), so they are a
// projection of the operation log: every change is a settings.write written
// through core/projector, and every machine holding the same operations reads
// the same collections. A hosted venue keeps the namespace to its own routes,
// which record the signed-in member as each write's author, and attributes a
// collection and each item to the author of the write that created it.
//
// A collection is stored as one setting for its header and one per item, so
// two people adding items to one collection at once both keep theirs, and a
// rename never touches the items:
//
//	pinned.<id>                  the header (Header, as JSON)
//	pinned.<id>.item.<kind:id>   one item (Item, as JSON)
package pinned

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/id"
)

// Prefix is the setting-name prefix every pinned collection is stored under.
const Prefix = "pinned."

const itemInfix = ".item."

// Header is what a collection says about itself. CreatedBy, UpdatedBy and an
// item's AddedBy are what the writer recorded; a venue that attributes writes
// answers with the attributed author in their place.
type Header struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedBy   string    `json:"updated_by,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Item is one pinned node.
type Item struct {
	Ref     contextnav.Ref `json:"ref"`
	Note    string         `json:"note,omitempty"`
	AddedBy string         `json:"added_by"`
	AddedAt time.Time      `json:"added_at"`
}

// Collection is a header and its items, oldest item first.
type Collection struct {
	Header
	Items []Item `json:"items"`
}

// NewID mints a collection id.
func NewID() string { return id.New() }

func headerKey(id string) string                   { return Prefix + id }
func itemKey(id string, ref contextnav.Ref) string { return Prefix + id + itemInfix + ref.String() }

// HeaderKey is the setting a collection's header is stored under.
func HeaderKey(id string) string { return headerKey(id) }

// ItemKey is the setting one item of a collection is stored under.
func ItemKey(id string, ref contextnav.Ref) string { return itemKey(id, ref) }

// FromSettings reads the pinned collections out of a project's settings,
// sorted by name and then id. A value that does not decode is skipped, and an
// item whose header is gone belongs to no collection.
func FromSettings(settings map[string]string) []Collection {
	byID := map[string]*Collection{}
	items := map[string][]Item{}
	for name, value := range settings {
		rest, ok := strings.CutPrefix(name, Prefix)
		if !ok {
			continue
		}
		if cid, _, isItem := strings.Cut(rest, itemInfix); isItem {
			var it Item
			if json.Unmarshal([]byte(value), &it) == nil {
				items[cid] = append(items[cid], it)
			}
			continue
		}
		var h Header
		if json.Unmarshal([]byte(value), &h) == nil && h.ID == rest {
			byID[rest] = &Collection{Header: h}
		}
	}
	out := make([]Collection, 0, len(byID))
	for cid, c := range byID {
		c.Items = items[cid]
		slices.SortFunc(c.Items, func(a, b Item) int {
			if n := a.AddedAt.Compare(b.AddedAt); n != 0 {
				return n
			}
			return strings.Compare(a.Ref.String(), b.Ref.String())
		})
		if c.Items == nil {
			c.Items = []Item{}
		}
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b Collection) int {
		if n := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// Find returns the collection with id among settings.
func Find(settings map[string]string, cid string) (Collection, bool) {
	for _, c := range FromSettings(settings) {
		if c.ID == cid {
			return c, true
		}
	}
	return Collection{}, false
}

// Change is the settings a change to pinned collections puts and removes, the
// arguments of a settings write.
type Change struct {
	Put    map[string]string
	Remove []string
}

// PutHeader is the change that writes a collection's header.
func PutHeader(h Header) (Change, error) {
	if h.ID == "" || strings.Contains(h.ID, ".") {
		return Change{}, fmt.Errorf("pinned: %q is not a collection id", h.ID)
	}
	if strings.TrimSpace(h.Name) == "" {
		return Change{}, errors.New("pinned: a collection has a name")
	}
	data, err := json.Marshal(h)
	if err != nil {
		return Change{}, err
	}
	return Change{Put: map[string]string{headerKey(h.ID): string(data)}}, nil
}

// AddItems is the change that pins items to collection cid. An item already
// pinned is written again with what it now says.
func AddItems(cid string, items []Item) (Change, error) {
	ch := Change{Put: map[string]string{}}
	for _, it := range items {
		if it.Ref.Kind == "" || it.Ref.ID == "" && it.Ref.Kind != contextnav.KindPoint {
			return Change{}, fmt.Errorf("pinned: %q is not a node", it.Ref.String())
		}
		data, err := json.Marshal(it)
		if err != nil {
			return Change{}, err
		}
		ch.Put[itemKey(cid, it.Ref)] = string(data)
	}
	return ch, nil
}

// RemoveItems is the change that unpins refs from collection cid.
func RemoveItems(cid string, refs []contextnav.Ref) Change {
	ch := Change{}
	for _, ref := range refs {
		ch.Remove = append(ch.Remove, itemKey(cid, ref))
	}
	return ch
}

// Delete is the change that removes collection cid and every item of it that
// settings holds.
func Delete(settings map[string]string, cid string) Change {
	ch := Change{Remove: []string{headerKey(cid)}}
	for name := range settings {
		if strings.HasPrefix(name, headerKey(cid)+itemInfix) {
			ch.Remove = append(ch.Remove, name)
		}
	}
	slices.Sort(ch.Remove)
	return ch
}

// Merge combines changes into one, in order: a later put or removal of a name
// wins over an earlier one.
func Merge(changes ...Change) Change {
	out := Change{Put: map[string]string{}}
	removed := map[string]bool{}
	for _, ch := range changes {
		for k, v := range ch.Put {
			out.Put[k] = v
			delete(removed, k)
		}
		for _, k := range ch.Remove {
			delete(out.Put, k)
			removed[k] = true
		}
	}
	for k := range removed {
		out.Remove = append(out.Remove, k)
	}
	slices.Sort(out.Remove)
	return out
}
