package contextop

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/core/workspace/slug"
)

// The kinds of context file an import reads.
const (
	ImportTerms     = "terms"
	ImportMemory    = "memory"
	ImportVoice     = "voice"
	ImportDecisions = "decisions"
)

// ImportSource is the context file an import operation read.
type ImportSource struct {
	// Source is terms, memory, voice or decisions.
	Source string `json:"source"`
	// Path is the file's project-relative path, or the directory of a
	// decision record.
	Path string `json:"path,omitempty"`
	// Count is how many items the file carried: concepts, content-memory
	// entries, decisions, or one voice profile.
	Count int `json:"count,omitempty"`
	// WrittenBy is who wrote the file as its version history records it:
	// the commit that last changed it. Nil when the file is not in a
	// repository, has changes no commit holds, or the history could not be
	// read. A reader then takes the operation's actor as the author.
	WrittenBy *Authorship `json:"written_by,omitempty"`
	// Rows is who wrote single items of the file, where the history says
	// something other than WrittenBy: the commit that last changed the lines
	// an item sits on. It is keyed by an item's text (a term, or a voice
	// pattern's regular expression). An empty Authorship is an item on lines
	// no commit holds yet, written by whoever recorded the operation.
	Rows map[string]Authorship `json:"rows,omitempty"`
	// Attributes marks a record that only says who wrote a file an earlier
	// import read, before imports carried authorship. It read nothing into
	// the store, so it is no item's origin; a reader shows its authorship
	// beside the items the file put, and never decides a keep by it.
	Attributes bool `json:"attributes,omitempty"`
}

// Authorship is who wrote some content, as a commit records it: the commit's
// author, and the AI agent that wrote it with them when the commit names
// one (a Co-Authored-By trailer, a Claude-Session trailer, or a bot author).
type Authorship struct {
	// Commit is the commit's hash.
	Commit string `json:"commit,omitempty"`
	// Name and Email are the commit's author.
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
	// Agent names the AI agent that wrote the content, such as "Claude".
	// Empty for content a person wrote alone.
	Agent string `json:"agent,omitempty"`
	// Session is the agent session the commit names, when it names one.
	Session string `json:"session,omitempty"`
}

// IsZero reports an Authorship that names nobody.
func (a Authorship) IsZero() bool { return a == Authorship{} }

// AuthorshipOf is who wrote the item keys name, as the file's history
// records it: the first key Rows holds, or else the whole file's author. ok
// is false when the history names nobody for the item, and the operation's
// actor is then its author.
func (s ImportSource) AuthorshipOf(keys ...string) (Authorship, bool) {
	for _, k := range keys {
		if a, held := s.Rows[k]; held {
			return a, !a.IsZero()
		}
	}
	if s.WrittenBy == nil || s.WrittenBy.IsZero() {
		return Authorship{}, false
	}
	return *s.WrittenBy, true
}

// importText reads the subject text of an import operation recorded without
// an ImportSource: "terms bundle <path>, 61 concepts", "content-memory bundle
// <path>, 688 entries" and "decision record <path>, 13205 decisions".
var importText = regexp.MustCompile(`^(terms bundle|content-memory bundle|decision record) (.+), ([0-9]+) [a-z-]+$`)

// importTextSource maps the leading words of an import's subject text to the
// kind of source it read.
var importTextSource = map[string]string{
	"terms bundle":          ImportTerms,
	"content-memory bundle": ImportMemory,
	"decision record":       ImportDecisions,
}

// ImportOf is the context file an import operation read, from its
// ImportSource or, for an operation recorded without one, from its subject
// text. ok is false for any other operation.
func (r Record) ImportOf() (ImportSource, bool) {
	if r.Kind != KindImport {
		return ImportSource{}, false
	}
	if r.Import != nil {
		return *r.Import, true
	}
	text := r.Subject.Text
	if m := importText.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[3])
		return ImportSource{Source: importTextSource[m[1]], Path: m[2], Count: n}, true
	}
	if path, ok := strings.CutPrefix(text, "voice profile "); ok {
		return ImportSource{Source: ImportVoice, Path: path, Count: 1}, true
	}
	for _, e := range r.Evidence {
		if e.Path != "" {
			return ImportSource{Path: e.Path}, true
		}
	}
	return ImportSource{}, true
}

// ArrivalNote is the note a pull records when a workspace's terminology
// arrives: "terminology from acme: 67 concepts in the project's terms store".
// The log knows an arrival by these words (arrivalText), so they are written
// here and nowhere else.
func ArrivalNote(from string, concepts int) string {
	noun := "concepts"
	if concepts == 1 {
		noun = "concept"
	}
	return fmt.Sprintf("terminology from %s: %d %s in the project's terms store", from, concepts, noun)
}

// arrivalText matches an ArrivalNote and nothing longer. Its workspace has to
// be a slug besides, so no sentence fits in its place.
var arrivalText = regexp.MustCompile(`^terminology from (\S+): ([0-9]+) concepts? in the project's terms store$`)

// arrivalCount is how many concepts an observation says arrived. ok is false
// for one that is not the note of an arrival. A tool records an arrival, so
// the same words from a person or an agent stay a note of theirs, and so does
// a note that says anything else, whatever import its writer put beside it.
func arrivalCount(kind Kind, by optypes.Actor, subject optypes.Subject) (n int, ok bool) {
	if kind != KindObserve || by.Kind != optypes.ActorTool || subject.Kind != optypes.SubjectNote {
		return 0, false
	}
	m := arrivalText.FindStringSubmatch(subject.Text)
	if m == nil || slug.Check(m[1]) != nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[2])
	return n, err == nil
}

// recorder is who recorded an operation: by, when a venue names someone else as
// who decided it (Record.RecordedBy).
func recorder(actor optypes.Actor, by *optypes.Actor) optypes.Actor {
	if by != nil {
		return *by
	}
	return actor
}

// arrivalOf is what a pull brought in, read from the note it recorded, for a
// record that carries no ImportSource, as kapi 1.3.0-rc1 to 1.5.0-rc9 wrote
// it. It is nil for any other record.
func arrivalOf(kind Kind, by optypes.Actor, subject optypes.Subject) *ImportSource {
	n, ok := arrivalCount(kind, by, subject)
	if !ok {
		return nil
	}
	return &ImportSource{Source: ImportTerms, Count: n}
}

// VoiceWrite reports an edit operation that records a whole voice-profile
// write: one carrying a VoiceEdit, or one recorded without it, whose note
// names the profile.
func (r Record) VoiceWrite() bool {
	if r.Voice != nil {
		return true
	}
	return r.Kind == KindEdit && r.Subject.Kind == optypes.SubjectNote &&
		strings.HasPrefix(r.Subject.Text, "voice profile ")
}

// arrived reports the note a pull records when a workspace's terminology
// arrives. Whoever pushes an operation writes its payload, so the import it
// names is not enough: the words are what a pull writes, and they say nothing
// a rule could.
func (r Record) arrived() bool {
	_, ok := arrivalCount(r.Kind, recorder(r.Actor, r.RecordedBy), r.Subject)
	return ok && r.Import != nil && r.Import.Source == ImportTerms
}

// IsArrival reports an operation of the log that is the note a pull records
// when a workspace's terminology arrives. An operation that does not read is
// none.
func IsArrival(op workspace.Op) bool {
	if op.Kind != OpKindPrefix+string(KindObserve) {
		return false
	}
	r, ok, err := decode(op)
	return err == nil && ok && r.arrived()
}

// Provenance reports a record of where context came from: an import of a
// context file, or the note a pull records when a workspace's terminology
// arrives. It states no rule of its own, so no reader offers it as a
// suggestion to keep.
func (r Record) Provenance() bool {
	return r.Kind == KindImport || r.arrived()
}

// Arrival reports a record of where context came from that is no decision
// either: the note a pull records when a workspace's terminology arrives. Its
// status is suggested, as of any note a tool records, and there is nothing in
// it to keep.
func (r Record) Arrival() bool {
	return r.Provenance() && !r.Established
}

// Bulk reports an operation that records a whole source at once: an import
// of a context file, or a whole voice-profile write. Such an operation states
// no rule of its own to keep or reject; a person reviews the items it brought
// in, one by one.
func (r Record) Bulk() bool {
	return r.Kind == KindImport || r.VoiceWrite()
}
