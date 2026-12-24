package contextop

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/yamledit"
)

// VoiceEdit is what a whole-profile write did to a voice profile, carried by
// the edit operation that records it. It is what a reader drills into, and what
// dropping the edit restores.
type VoiceEdit struct {
	// Profile is the id of the voice profile that was written.
	Profile string `json:"profile"`
	// Changes are the fields that differ between the profile as it stood and
	// as it was written, in the order the authored document lists them.
	// Omitted lists the changes past the cap a record keeps.
	Changes []VoiceChange `json:"changes,omitempty"`
	Omitted int           `json:"omitted,omitempty"`
	// Previous is the profile as it stood before the write, as the YAML a
	// project authors. Empty when the write created the profile.
	Previous string `json:"previous,omitempty"`
	// Wrote fingerprints the profile as the write left it, so dropping the
	// edit restores Previous only while nothing has written the profile since.
	Wrote string `json:"wrote,omitempty"`
}

// VoiceChange is one field a voice-profile write changed. From is empty for a
// field the write added, and To for one it removed.
type VoiceChange struct {
	// Field is the field's path in the authored document: "tone.formality",
	// "constraints[no-passive].statement".
	Field string `json:"field"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
}

// What a whole-profile write changed, kept on the edit operation that records
// it: the fields that differ, the profile as it stood, and a fingerprint of
// what the write left, so dropping the edit can put the profile back.

// voiceChangeCap bounds the changes one record keeps, and voiceValueCap the
// length of one value as a change shows it. The record keeps the previous
// profile whole, so nothing a restore needs is lost to either cap.
const (
	voiceChangeCap = 40
	voiceValueCap  = 240
)

// NewVoiceEdit compares the profile as it stood with the profile the store now
// holds. before is nil when the write created the profile, and after is nil
// when the write removed it.
func NewVoiceEdit(before, after *profile.VoiceProfile) (*VoiceEdit, error) {
	if before == nil && after == nil {
		return nil, errors.New("voice: no profile to compare")
	}
	edit := &VoiceEdit{}
	if after != nil {
		edit.Profile = after.ID
		wrote, err := VoiceFingerprint(after)
		if err != nil {
			return nil, err
		}
		edit.Wrote = wrote
	} else {
		edit.Profile = before.ID
	}
	left, err := voiceTree(before)
	if err != nil {
		return nil, err
	}
	right, err := voiceTree(after)
	if err != nil {
		return nil, err
	}
	var d voiceDiff
	d.walk("", left, right)
	if len(d.changes) > voiceChangeCap {
		edit.Omitted = len(d.changes) - voiceChangeCap
		d.changes = d.changes[:voiceChangeCap]
	}
	edit.Changes = d.changes
	if before != nil {
		prev, err := yamledit.Marshal(nil, profile.Authored(before))
		if err != nil {
			return nil, fmt.Errorf("render voice profile %s: %w", before.ID, err)
		}
		edit.Previous = string(prev)
	}
	return edit, nil
}

// VoiceDiff lists every field in which two profiles differ, each value whole:
// what a person reads before they accept a change. A VoiceEdit lists fewer and
// shorter ones, which is enough for a record. before is nil for a profile the
// change creates, and after for one it removes.
func VoiceDiff(before, after *profile.VoiceProfile) ([]VoiceChange, error) {
	left, err := voiceTree(before)
	if err != nil {
		return nil, err
	}
	right, err := voiceTree(after)
	if err != nil {
		return nil, err
	}
	d := voiceDiff{full: true}
	d.walk("", left, right)
	return d.changes, nil
}

// voiceContent is a profile as its content: what it authors, without the
// version the store increments on every write.
func voiceContent(p *profile.VoiceProfile) *profile.VoiceProfile {
	out := profile.Authored(p)
	if out != nil {
		out.Version = 0
	}
	return out
}

// VoiceFingerprint identifies a profile's content: the same authored profile
// has the same fingerprint whatever version, timestamps or partition key the
// store gave it. A VoiceEdit's Wrote is the fingerprint of what it wrote.
func VoiceFingerprint(p *profile.VoiceProfile) (string, error) {
	doc, err := yamledit.Marshal(nil, voiceContent(p))
	if err != nil {
		return "", fmt.Errorf("fingerprint voice profile %s: %w", p.ID, err)
	}
	sum := sha256.Sum256(doc)
	return hex.EncodeToString(sum[:]), nil
}

// voiceTree is a profile's content as a generic tree, for comparing field by
// field. A nil profile is an empty tree.
func voiceTree(p *profile.VoiceProfile) (map[string]any, error) {
	out := map[string]any{}
	if p == nil {
		return out, nil
	}
	data, err := json.Marshal(voiceContent(p))
	if err != nil {
		return nil, fmt.Errorf("compare voice profile %s: %w", p.ID, err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("compare voice profile %s: %w", p.ID, err)
	}
	return out, nil
}

// voiceDiff collects the fields in which two profiles differ.
type voiceDiff struct {
	// full lists every field of an item one side lacks, and every value whole.
	// Without it an item reads as its own words and a long value is shortened.
	full    bool
	changes []VoiceChange
}

// walk adds a change for each leaf that differs between a and b. Objects are
// compared key by key; a list whose every item carries an id (the constraints)
// is compared item by item under that id; anything else is compared whole.
func (d *voiceDiff) walk(path string, a, b any) {
	if reflect.DeepEqual(a, b) {
		return
	}
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	// In a record, an object one side lacks is one change, shown whole, except
	// at the top of a profile the write created, where each field is listed.
	whole := !d.full && path != "" && (a == nil || b == nil)
	if !whole && (aok || a == nil) && (bok || b == nil) && (aok || bok) {
		for _, k := range unionKeys(am, bm) {
			d.walk(joinField(path, k), am[k], bm[k])
		}
		return
	}
	if al, aids, ok := voiceIDList(a); ok {
		if bl, bids, ok := voiceIDList(b); ok {
			for _, id := range unionKeys(al, bl) {
				d.walk(path+"["+id+"]", al[id], bl[id])
			}
			if d.full {
				d.order(path, aids, bids)
			}
			return
		}
	}
	// A list of objects with no ids (patterns, examples) is compared by
	// position, so an edited description is one field rather than the list.
	if al, ok := objectList(a); ok {
		if bl, ok := objectList(b); ok {
			for i := range max(len(al), len(bl)) {
				var x, y any
				if i < len(al) {
					x = al[i]
				}
				if i < len(bl) {
					y = bl[i]
				}
				d.walk(fmt.Sprintf("%s[%d]", path, i+1), x, y)
			}
			return
		}
	}
	from, to := d.value(a), d.value(b)
	if from == to {
		return
	}
	d.changes = append(d.changes, VoiceChange{Field: path, From: from, To: to})
}

// order adds a change for a list whose items stay and change places.
func (d *voiceDiff) order(path string, a, b []string) {
	in := func(ids, other []string) string {
		return strings.Join(slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !slices.Contains(other, id) }), ", ")
	}
	if from, to := in(a, b), in(b, a); from != to {
		d.changes = append(d.changes, VoiceChange{Field: path, From: from, To: to})
	}
}

// value renders one value of a change.
func (d *voiceDiff) value(v any) string {
	if !d.full {
		return voiceValue(v)
	}
	list, ok := v.([]any)
	if !ok {
		return voiceText(v)
	}
	// Words are joined with commas, which reads as the list only when no word
	// holds one.
	for _, item := range list {
		if w, ok := item.(string); !ok || w == "" || strings.ContainsAny(w, ",\n") {
			data, _ := json.Marshal(v)
			return string(data)
		}
	}
	return voiceText(v)
}

// voiceIDList indexes a list by the id each item carries, and lists the ids in
// order. ok is false for anything else, and for a list that uses one id twice.
// A nil list indexes as empty, so a list added whole is compared item by item
// against nothing.
func voiceIDList(v any) (byID map[string]any, ids []string, ok bool) {
	list, ok := v.([]any)
	if !ok && v != nil {
		return nil, nil, false
	}
	byID = make(map[string]any, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, nil, false
		}
		id, ok := m["id"].(string)
		if !ok || id == "" {
			return nil, nil, false
		}
		if _, twice := byID[id]; twice {
			return nil, nil, false
		}
		byID[id], ids = item, append(ids, id)
	}
	return byID, ids, true
}

// objectList reports a list whose every item is an object. A nil list is an
// empty one.
func objectList(v any) ([]any, bool) {
	list, ok := v.([]any)
	if !ok {
		return nil, v == nil
	}
	for _, item := range list {
		if _, ok := item.(map[string]any); !ok {
			return nil, false
		}
	}
	return list, true
}

func unionKeys(a, b map[string]any) []string {
	keys := make([]string, 0, len(a)+len(b))
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

func joinField(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// voiceValue renders one value the way a record's change shows it: voiceText,
// shortened.
func voiceValue(v any) string {
	s := voiceText(v)
	if r := []rune(s); len(r) > voiceValueCap {
		s = string(r[:voiceValueCap-1]) + "…"
	}
	return s
}

// voiceText renders one value: text as itself, a list of words joined, an item
// as its own words, anything larger as compact JSON. An empty value renders
// empty, so an absent field and an empty one compare equal.
func voiceText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool, float64:
		return fmt.Sprint(x)
	case []any:
		words := make([]string, 0, len(x))
		for _, item := range x {
			w, ok := item.(string)
			if !ok {
				words = nil
				break
			}
			words = append(words, w)
		}
		if words != nil {
			return strings.Join(words, ", ")
		}
		data, _ := json.Marshal(x)
		return string(data)
	case map[string]any:
		if len(x) == 0 {
			return ""
		}
		// An item reads as its own words: a constraint's statement, a
		// pattern's description, an example's corrected text.
		if label := itemLabel(x); label != "" {
			return label
		}
		data, _ := json.Marshal(x)
		return string(data)
	}
	return fmt.Sprint(v)
}

// itemLabel is the field an object in a profile list reads as, empty when it
// carries none of them.
func itemLabel(m map[string]any) string {
	for _, key := range []string{"statement", "description", "after", "name", "text"} {
		if v, ok := m[key].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// Phrase names what an edit changed for the record's one line: the top-level
// fields, "tone, constraints". Empty when nothing is listed.
func (edit *VoiceEdit) Phrase() string {
	if edit == nil {
		return ""
	}
	var fields []string
	for _, c := range edit.Changes {
		top, _, _ := strings.Cut(c.Field, ".")
		top, _, _ = strings.Cut(top, "[")
		if !slices.Contains(fields, top) {
			fields = append(fields, top)
		}
	}
	return strings.Join(fields, ", ")
}
