package contextop

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/neokapi/neokapi/core/profile"
)

// MergeVoice applies what an edit did to a voice profile to the profile as it
// is held now, field by field, so accepting an edit that waited undoes no
// write made since. base is the profile the edit was made from and wrote the
// one it left; base is nil when the edit created the profile.
//
// A field the edit left alone keeps its held value, and a field only the edit
// changed takes the edit's. Where both the edit and the held profile changed a
// field, the held value stays when heldWins, which a caller sets for a held
// profile written after the edit, and gives way otherwise. A nil held profile
// takes the edit whole.
//
// The merged profile keeps the held one's id and store fields. Its constraints
// are never nil, which a store would read as leaving the held ones in place.
func MergeVoice(base, wrote, held *profile.VoiceProfile, heldWins bool) (*profile.VoiceProfile, error) {
	if wrote == nil {
		return nil, errors.New("voice: no written profile to merge")
	}
	if held == nil {
		out := *wrote
		if out.Constraints == nil {
			out.Constraints = []profile.Constraint{}
		}
		return &out, nil
	}
	var trees [3]any
	for i, p := range []*profile.VoiceProfile{base, wrote, held} {
		tree, err := voiceTree(p)
		if err != nil {
			return nil, err
		}
		// The id names the row a store keeps, and an older store named it
		// another way.
		delete(tree, "id")
		trees[i] = withoutEmpty(tree)
	}
	merged := mergeVoiceTree(trees[0], trees[1], trees[2], heldWins)
	data, err := json.Marshal(merged)
	if err != nil {
		return nil, fmt.Errorf("merge voice profile %s: %w", held.ID, err)
	}
	var out profile.VoiceProfile
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("merge voice profile %s: %w", held.ID, err)
	}
	out.ID, out.Scope, out.Version = held.ID, held.Scope, held.Version
	out.CreatedAt, out.CreatedBy = held.CreatedAt, held.CreatedBy
	if out.Constraints == nil {
		out.Constraints = []profile.Constraint{}
	}
	return &out, nil
}

// withoutEmpty drops the empty values of a tree, so an absent field and an
// empty one compare equal, as voiceValue reads them. Nothing left is nil.
func withoutEmpty(v any) any {
	switch x := v.(type) {
	case string:
		if x == "" {
			return nil
		}
	case []any:
		if len(x) == 0 {
			return nil
		}
		out := make([]any, len(x))
		for i, item := range x {
			// A list keeps its places.
			if out[i] = withoutEmpty(item); out[i] == nil {
				out[i] = item
			}
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			if item = withoutEmpty(item); item != nil {
				out[k] = item
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	return v
}

// mergeVoiceTree merges what turned base into wrote into held. Objects merge
// key by key and lists item by item; anything else is one value.
func mergeVoiceTree(base, wrote, held any, heldWins bool) any {
	switch {
	case reflect.DeepEqual(base, wrote):
		return held
	case reflect.DeepEqual(base, held):
		return wrote
	case reflect.DeepEqual(wrote, held):
		return held
	}
	if bm, wm, hm, ok := asObjects(base, wrote, held); ok {
		out := map[string]any{}
		for _, k := range unionKeys(wm, hm) {
			if v := mergeVoiceTree(bm[k], wm[k], hm[k], heldWins); v != nil {
				out[k] = v
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	if out, ok := mergeVoiceLists(base, wrote, held, heldWins); ok {
		return out
	}
	if heldWins {
		return held
	}
	return wrote
}

// asObjects reads three values as objects. A nil base is an empty object; the
// two sides that changed it must each be one.
func asObjects(base, wrote, held any) (b, w, h map[string]any, ok bool) {
	w, wok := wrote.(map[string]any)
	h, hok := held.(map[string]any)
	b, bok := base.(map[string]any)
	return b, w, h, wok && hok && (bok || base == nil)
}

// mergeVoiceLists merges lists item by item: the held order, then what the
// edit added. ok is false for lists that name one item twice, which have no
// item to merge by.
func mergeVoiceLists(base, wrote, held any, heldWins bool) (any, bool) {
	b, _, bok := listItems(base)
	w, added, wok := listItems(wrote)
	h, order, hok := listItems(held)
	if !bok || !wok || !hok {
		return nil, false
	}
	for _, key := range added {
		if _, inHeld := h[key]; !inHeld {
			order = append(order, key)
		}
	}
	var out []any
	for _, key := range order {
		if v := mergeVoiceTree(b[key], w[key], h[key], heldWins); v != nil {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil, true
	}
	return out, true
}

// listItems indexes a list by what names each item, in the list's order: the
// id of a constraint, the regular expression of a pattern, and the item itself
// for anything else. A nil list has no items.
func listItems(v any) (map[string]any, []string, bool) {
	list, ok := v.([]any)
	if !ok && v != nil {
		return nil, nil, false
	}
	out := make(map[string]any, len(list))
	order := make([]string, 0, len(list))
	for _, item := range list {
		key := itemKey(item)
		if _, twice := out[key]; twice {
			return nil, nil, false
		}
		out[key], order = item, append(order, key)
	}
	return out, order, true
}

func itemKey(item any) string {
	if m, ok := item.(map[string]any); ok {
		for _, field := range []string{"id", "regex"} {
			if v, ok := m[field].(string); ok && v != "" {
				return field + ":" + v
			}
		}
	}
	data, _ := json.Marshal(item)
	return string(data)
}
