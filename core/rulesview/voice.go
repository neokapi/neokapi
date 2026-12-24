package rulesview

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

// Suggested edits of a voice.
//
// An agent, a tool or a colleague who may not write the voice suggests a write
// of it. The log then holds the edit, which says what the write changed, and
// beside it the write itself, which carries the whole profile. A person is
// asked whether to accept the change to the voice, with each field as it reads
// now and as the edit writes it.
//
// The change is read against the voice as the project holds it now. A field a
// later write replaced, or one that says it already, is no longer part of the
// question, and an edit with nothing left to change is not asked about.

// Voices are the voice profiles suggested edits are read against. A caller
// loads them when AsksVoice says a suggested edit waits.
type Voices struct {
	// Held are the profiles the project's store holds, as far as the person
	// who is asked may read them.
	Held []*profile.VoiceProfile
	// Partial reports that the person may not read every voice. An edit of one
	// that Held lacks is then shown as it was suggested, and says neither how
	// the voice reads now nor whether there is one.
	Partial bool
	// Writes are the voice writes that wait beside suggested edits.
	Writes []VoiceWrite
}

// VoiceWrite is one voice write nobody has accepted: the profiles it puts and
// the ids of the ones it removes.
type VoiceWrite struct {
	ID     string
	At     time.Time
	Put    []*profile.VoiceProfile
	Remove []string
}

// VoiceQuestion is what accepting a suggested edit of a voice does now.
type VoiceQuestion struct {
	// Name is the voice's name. It is empty for a voice nothing names, and
	// the question then says so.
	Name string `json:"name,omitempty"`
	// Creates and Removes report an edit that adds the voice or takes it
	// away.
	Creates bool `json:"creates,omitempty"`
	Removes bool `json:"removes,omitempty"`
	// Missing reports an edit of a voice the project does not hold.
	Missing bool `json:"missing,omitempty"`
	// Changes are all the fields accepting it changes, each value whole, as
	// the voice reads now and as it then does. Of a change that cannot be
	// accepted they can be fewer and shorter, as its record keeps them, and
	// Omitted counts the ones the record left out.
	Changes []contextop.VoiceChange `json:"changes"`
	Omitted int                     `json:"omitted,omitempty"`
	// Refused says why the change cannot be accepted, and is empty for one
	// that can.
	Refused string `json:"refused,omitempty"`
	// Revision names what the question says: the voice now, the voice as
	// accepting the change leaves it, and what the answer settles. A person
	// accepts the revision they were shown (ErrChanged).
	Revision string `json:"revision"`

	// Held is the voice as it is now, nil when there is none, and After the
	// voice as accepting the change leaves it, nil when that removes it.
	Held  *profile.VoiceProfile `json:"-"`
	After *profile.VoiceProfile `json:"-"`
	// Writes are the waiting writes an answer settles.
	Writes []string `json:"-"`
}

// errSettled is why a suggested edit nobody is asked about is not accepted.
var errSettled = errors.New("this suggestion has nothing left to change: the voice already reads as it says, a later write replaced it, or it was recorded without its changes")

// Accept is what accepting a suggested edit of a voice writes: After, or the
// removal of Held when After is nil, and the waiting Writes it settles. ok is
// false for a record that suggests something else. An edit that cannot be
// accepted answers with why.
func (w Waiting) Accept(r contextop.Record) (q *VoiceQuestion, ok bool, err error) {
	if !r.VoiceWrite() || r.Established {
		return nil, false, nil
	}
	s := w.Of(r.ID)
	if s == nil || s.Voice == nil {
		return nil, true, errSettled
	}
	if s.Voice.Refused != "" {
		return nil, true, errors.New(s.Voice.Refused)
	}
	return s.Voice, true, nil
}

// ErrChanged refuses an answer that accepts a revision of a question that no
// longer stands.
var ErrChanged = errors.New("the question changed, read it again")

const (
	// refusedNoWrite is why an edit that arrived without its write cannot be
	// accepted: the record's changes are shortened for reading.
	refusedNoWrite = "This suggestion came without the full text of its change. The values shown are shortened, so it cannot be accepted. Make the change in the voice instead, and then set the suggestion aside."
	// refusedUnread is why a person who may not read every voice cannot accept
	// an edit of one they do not see. It says the same whether or not there is
	// such a voice.
	refusedUnread = "Only a person who may read every voice of the workspace can accept this change. What the change would replace is not shown."
)

// AsksVoice reports whether a suggested edit of a voice waits in a project,
// so its voices are needed to read the questions (Voices).
func AsksVoice(records []contextop.Record, project workspace.ProjectKey) bool {
	return slices.ContainsFunc(records, func(r contextop.Record) bool {
		return waits(r, project) && editsVoice(r)
	})
}

// editsVoice reports a record that says what a write did to a voice. A write
// recorded without its changes says nothing a person could decide.
func editsVoice(r contextop.Record) bool {
	return r.Voice != nil && (len(r.Voice.Changes) > 0 || r.Voice.Omitted > 0 || r.Voice.Wrote == "")
}

// question reads one suggested edit as what accepting it does now. ok is
// false for an edit with nothing left to decide. records are the log's, newest
// first.
func (v Voices) question(r contextop.Record, records []contextop.Record) (q VoiceQuestion, ok bool) {
	if !editsVoice(r) {
		return VoiceQuestion{}, false
	}
	edit := r.Voice
	base, readable := previousOf(edit)
	wrote, writes := v.writeOf(r, records)
	held := v.held(edit.Profile, base, wrote)
	if held == nil && v.Partial {
		return unread(edit, base, wrote, readable, writes)
	}
	replaced := writtenSince(r, records)

	q = VoiceQuestion{Held: held, Writes: writes, Changes: []contextop.VoiceChange{}}
	for _, p := range []*profile.VoiceProfile{held, wrote, base} {
		if p != nil && q.Name == "" {
			q.Name = p.Name
		}
	}
	if edit.Wrote == "" {
		q.Removes = true
		return q, held != nil && !replaced
	}
	if held == nil {
		if replaced {
			return VoiceQuestion{}, false
		}
		q.Creates, q.Missing = true, edit.Previous != ""
	}
	if wrote == nil || !readable {
		q.Refused = refusedNoWrite
		q.Changes, q.Omitted = stillOpen(edit, base, held, replaced), edit.Omitted
		return q, len(q.Changes) > 0
	}
	after, err := contextop.MergeVoice(base, wrote, held, replaced)
	if err == nil {
		if held == nil {
			after.ID = profile.Slug(after.Name)
		}
		var changes []contextop.VoiceChange
		if changes, err = contextop.VoiceDiff(held, after); err == nil {
			q.After = after
			q.Changes = withoutRow(changes)
			return q, len(q.Changes) > 0
		}
	}
	q.Refused = refusedNoWrite
	q.Changes, q.Omitted = stillOpen(edit, base, held, replaced), edit.Omitted
	return q, len(q.Changes) > 0
}

// unread is the question about an edit of a voice the person may not read,
// from the suggestion alone.
func unread(edit *contextop.VoiceEdit, base, wrote *profile.VoiceProfile, readable bool, writes []string) (q VoiceQuestion, ok bool) {
	q = VoiceQuestion{Writes: writes, Refused: refusedUnread, Removes: edit.Wrote == "", Changes: []contextop.VoiceChange{}}
	q.Creates = edit.Previous == "" && !q.Removes
	for _, p := range []*profile.VoiceProfile{wrote, base} {
		if p != nil && q.Name == "" {
			q.Name = p.Name
		}
	}
	if q.Removes {
		return q, true
	}
	changes, omitted := edit.Changes, edit.Omitted
	if wrote != nil && readable {
		if whole, err := contextop.VoiceDiff(base, wrote); err == nil {
			changes, omitted = whole, 0
		}
	}
	q.Changes, q.Omitted = withoutRow(changes), omitted
	for i := range q.Changes {
		q.Changes[i].From = ""
	}
	return q, len(q.Changes) > 0
}

// revise names what the question says, once every record the answer settles is
// known. A question that cannot be named has no revision, and nobody accepts
// it.
func (q *VoiceQuestion) revise(records []string) {
	parts := []string{"", ""}
	for i, p := range []*profile.VoiceProfile{q.Held, q.After} {
		if p == nil {
			continue
		}
		var err error
		if parts[i], err = contextop.VoiceFingerprint(p); err != nil {
			return
		}
	}
	parts = append(parts, slices.Sorted(slices.Values(slices.Concat(records, q.Writes)))...)
	sum := sha256.Sum256([]byte(partjoin.NUL(parts...)))
	q.Revision = hex.EncodeToString(sum[:12])
}

// Shown refuses to accept the change as revision: ErrChanged when the question
// says something else by now, and the reason of a change that cannot be
// accepted.
func (q *VoiceQuestion) Shown(revision string) error {
	switch {
	case q.Refused != "":
		return errors.New(q.Refused)
	case revision == "" || revision != q.Revision:
		return ErrChanged
	}
	return nil
}

// previousOf is the profile an edit was made from, nil when the edit created
// it. readable is false for one that does not parse.
func previousOf(edit *contextop.VoiceEdit) (p *profile.VoiceProfile, readable bool) {
	if edit.Previous == "" {
		return nil, true
	}
	p, err := profile.LoadProfileYAML(strings.NewReader(edit.Previous))
	return p, err == nil
}

// writeOf is the profile a suggested edit wrote, and the ids of the waiting
// writes that carry it. A write is recorded with its edit or just before it,
// so of two edits that wrote the same profile each has the writes nearest
// before its own record.
func (v Voices) writeOf(r contextop.Record, records []contextop.Record) (*profile.VoiceProfile, []string) {
	var wrote *profile.VoiceProfile
	var ids []string
	for _, w := range v.Writes {
		p, carries := w.carries(r.Voice)
		if !carries {
			continue
		}
		if p != nil {
			wrote = p
		}
		if beside(w, records) == r.ID {
			ids = append(ids, w.ID)
		}
	}
	return wrote, ids
}

// beside is the id of the edit a write was recorded with: the first waiting
// edit of what it wrote at or after it, or the last before it when there is
// none. records are newest first.
func beside(w VoiceWrite, records []contextop.Record) string {
	id := ""
	for _, r := range records {
		if r.Voice == nil || r.Established || !r.Status.Answers() {
			continue
		}
		if _, carries := w.carries(r.Voice); !carries {
			continue
		}
		if id == "" || !r.At.Before(w.At) {
			id = r.ID
		}
	}
	return id
}

// carries reports whether a write is the one an edit records, and the profile
// it puts. A checkout and a server name one profile by different ids, so what
// it says is compared under the edit's.
func (w VoiceWrite) carries(edit *contextop.VoiceEdit) (*profile.VoiceProfile, bool) {
	if edit.Wrote == "" {
		removed, _ := previousOf(edit)
		return nil, slices.ContainsFunc(w.Remove, func(id string) bool {
			return sameVoice(id, edit.Profile) || (removed != nil && sameVoice(id, removed.Name))
		})
	}
	for _, p := range w.Put {
		named := *p
		named.ID = edit.Profile
		if wrote, err := contextop.VoiceFingerprint(&named); err == nil && wrote == edit.Wrote {
			return p, true
		}
	}
	return nil, false
}

// held is the profile the project holds that an edit is about: the one with
// its id, or the one with the name the edit found or wrote. A store that kept
// profiles under ids of its own left those ids in the log.
func (v Voices) held(id string, about ...*profile.VoiceProfile) *profile.VoiceProfile {
	for _, p := range v.Held {
		if p.ID == id {
			return p
		}
	}
	for _, p := range v.Held {
		if sameVoice(id, p.Name) || slices.ContainsFunc(about, func(a *profile.VoiceProfile) bool { return a != nil && sameVoice(a.Name, p.Name) }) {
			return p
		}
	}
	return nil
}

// sameVoice compares two spellings of a voice's id or name the way a project
// spells the id from the name.
func sameVoice(a, b string) bool {
	return a == b || (profile.Slug(a) != "" && profile.Slug(a) == profile.Slug(b))
}

// writtenSince reports a write of the same voice that took effect after a
// suggested edit of it. records are newest first.
func writtenSince(r contextop.Record, records []contextop.Record) bool {
	for _, later := range records {
		if later.ID == r.ID {
			return false
		}
		if later.Voice != nil && later.Project == r.Project && later.Established && later.Status.Answers() && sameVoice(later.Voice.Profile, r.Voice.Profile) {
			return true
		}
	}
	return false
}

// stillOpen are the changes a record lists that the held profile does not say
// and no later write replaced, for an edit whose write is not at hand.
func stillOpen(edit *contextop.VoiceEdit, base, held *profile.VoiceProfile, replaced bool) []contextop.VoiceChange {
	out := []contextop.VoiceChange{}
	var since []contextop.VoiceChange
	if held != nil {
		if moved, err := contextop.NewVoiceEdit(base, held); err == nil {
			since = moved.Changes
		}
	}
	for _, c := range withoutRow(edit.Changes) {
		i := slices.IndexFunc(since, func(s contextop.VoiceChange) bool { return overlaps(s.Field, c.Field) })
		if i >= 0 {
			if replaced || since[i].To == c.To {
				continue
			}
			c.From = since[i].To
		}
		out = append(out, c)
	}
	return out
}

// overlaps reports two field paths of which one is the other or holds it.
func overlaps(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	rest, ok := strings.CutPrefix(b, a)
	return ok && (rest == "" || rest[0] == '.' || rest[0] == '[')
}

// rowFields are what a store keeps about a profile's row, which say nothing
// about how to write.
var rowFields = []string{"id", "version", "version_note", "workspace_id", "created_at", "created_by", "updated_at", "updated_by"}

// withoutRow drops the changes of a profile's row fields.
func withoutRow(changes []contextop.VoiceChange) []contextop.VoiceChange {
	out := make([]contextop.VoiceChange, 0, len(changes))
	for _, c := range changes {
		if !slices.Contains(rowFields, c.Field) {
			out = append(out, c)
		}
	}
	return out
}

// ask is the question a person answers about the change.
func (q VoiceQuestion) ask() string {
	switch {
	case q.Name == "":
		return "Accept this change to a voice this project does not hold?"
	case q.Removes:
		return "Remove the voice " + quoted(q.Name) + "?"
	case q.Creates && !q.Missing:
		return "Add the voice " + quoted(q.Name) + "?"
	}
	return "Accept this change to the voice " + quoted(q.Name) + "?"
}

// Sentence says the change in one line: `Edit the voice "Docs": tone, style`.
// A voice the project does not hold is named by what the edit calls it, and
// never by an id.
func (q VoiceQuestion) Sentence() string {
	switch {
	case q.Removes:
		return "Remove the voice " + quoted(q.Name)
	case q.Creates && !q.Missing && q.Name == "":
		return "Add a voice without a name"
	case q.Creates && !q.Missing:
		return "Add the voice " + quoted(q.Name)
	}
	what := "Edit the voice " + quoted(q.Name)
	switch {
	case q.Missing && q.Name == "":
		what = "Edit a voice this project does not hold"
	case q.Missing:
		what += ", which this project does not hold"
	}
	// Accepting an edit of a voice the project lacks adds the voice, and its
	// changes are then every field of it.
	if fields := (&contextop.VoiceEdit{Changes: q.Changes}).Phrase(); fields != "" && !(q.Missing && q.After != nil) {
		what += ": " + fields
	}
	return what
}

// consequence says what accepting the change does.
func (q VoiceQuestion) consequence() string {
	switch {
	case q.Refused != "":
		return q.Refused
	case q.Removes:
		return "If you accept it: the project no longer holds this voice."
	case q.Creates:
		return "If you accept it: the project holds this voice, and content follows it where the recipe names it."
	}
	return "If you accept it: the voice reads as shown here, and drafts and checks that use it follow."
}

func quoted(name string) string { return `"` + name + `"` }
