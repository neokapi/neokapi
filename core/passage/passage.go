package passage

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// Schema is the tag every Passage carries.
const Schema = "kapi.passage/v1"

// Extent is how much of the document a request asks for.
type Extent string

const (
	// ExtentContainer: the component, the section or the stretch of the
	// document a reader meets the block in. It is the default.
	ExtentContainer Extent = "container"
	// ExtentDocument: the whole document, a page at a time.
	ExtentDocument Extent = "document"
)

// DefaultLimit and MaxLimit bound the units of one page of a document.
const (
	DefaultLimit = 100
	MaxLimit     = 500
)

// Request asks for a place in its document.
type Request struct {
	// Ref is the place. A container needs a block; a document may be asked for
	// by name alone.
	Ref Address `json:"ref"`
	// Extent is how much of the document to return, a container when omitted.
	Extent Extent `json:"extent,omitempty"`
	// Marks are the kinds of mark to gather: every kind when omitted, and
	// none for an empty list.
	Marks []MarkKind `json:"marks,omitzero"`
	// Cursor continues from the Before or After cursor of an earlier answer
	// about the same document. It asks for a page of the document.
	Cursor string `json:"cursor,omitempty"`
	// Limit is the most units a page of the document holds: DefaultLimit when
	// zero, and never more than MaxLimit.
	Limit int `json:"limit,omitempty"`
	// Only narrows the document to some of its units. The answer says which
	// (Passage.Only), and a holder that narrows nothing refuses the request.
	Only *Only `json:"only,omitempty"`
}

// UnmarshalJSON reads a request strictly. A field nobody knows, in the request
// or in its address, is an error rather than a part of the question left
// unanswered, and the parts of the address agree (Address.Validate).
func (q *Request) UnmarshalJSON(b []byte) error {
	type plain Request
	w := struct {
		*plain
		Ref strictAddress `json:"ref"`
	}{plain: (*plain)(q)}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return err
	}
	q.Ref = Address(w.Ref)
	return q.Ref.Validate()
}

// Passage is a stretch of a document around a place, with everything known
// about its units.
type Passage struct {
	// Schema is always kapi.passage/v1.
	Schema string `json:"schema"`
	// Ref is the place asked for, by its canonical address: the document and
	// block as the holder of the content names them.
	Ref Address `json:"ref"`
	// Words says where the exact words are, when the address names some.
	Words *Words `json:"words,omitempty"`
	// Document is the document the units belong to.
	Document Document `json:"document"`
	// Container is what the units are a stretch of.
	Container Container `json:"container"`
	// Only is what the units were narrowed to, and nil for the document as it
	// is. The block the address names is among the units all the same.
	Only *Only `json:"only,omitempty"`
	// Counts are how many units of the whole document stand how, of the ones
	// that say Only.Text. A document read from a place carries them, and a
	// page that continues it does not. Without them the holder narrows no
	// document.
	Counts *Counts `json:"counts,omitempty"`
	// Units are the blocks in reading order.
	Units []Unit `json:"units"`
	// Before and After are cursors to the units on either side of these, and
	// empty where the document begins or ends.
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	// Rung is the richest way the units can be drawn, and Ladder says how
	// each way is reached, or why it is not, richest first.
	Rung   Rung   `json:"rung"`
	Ladder []Step `json:"ladder"`
	// Marks are what is recorded about the units, in reading order.
	Marks []Mark `json:"marks"`
	// Unread names the kinds of mark that were asked for and could not be
	// read. A kind left out of Marks and Unread was read and has none.
	Unread []Unread `json:"unread,omitempty"`
	// Link opens the place on the server that holds the project, and is empty
	// for a project that is not connected to one.
	Link string `json:"link,omitempty"`
}

// Document describes the document a passage is from.
type Document struct {
	Doc string `json:"doc"`
	// Title is what to call the document: its title where its format records
	// one, else the last part of its name.
	Title string `json:"title"`
	// Format is the name of the document's format.
	Format string `json:"format,omitempty"`
	// Language is the language the document is written in.
	Language string `json:"language,omitempty"`
	// Collection is the collection the document belongs to: its name, and the
	// id a server gives it.
	Collection   string `json:"collection,omitempty"`
	CollectionID string `json:"collection_id,omitempty"`
	// Owner is where the document's own text is edited, when that is outside
	// the holder of the content. The holder takes no edit of that text then.
	Owner *Owner `json:"owner,omitempty"`
}

// Owner is what a document's own text belongs to outside the holder.
type Owner struct {
	Kind OwnerKind `json:"kind"`
	// Name is what a person calls it, such as a repository's path. Empty where
	// nothing records one.
	Name string `json:"name,omitempty"`
}

// OwnerKind says what kind of place an owner is.
type OwnerKind string

const (
	// OwnerRepository: the text is a file, and a push or a sync brings it.
	OwnerRepository OwnerKind = "repository"
	// OwnerConnector: the text is in another system that a connector reads.
	OwnerConnector OwnerKind = "connector"
	// OwnerUnread: the holder could not read who owns the text. It takes no edit
	// of it until it can.
	OwnerUnread OwnerKind = "unread"
)

// ContainerKind says what a passage's units are a stretch of.
type ContainerKind string

const (
	// ContainerComponent: an interface component's strings, in the order it
	// renders them.
	ContainerComponent ContainerKind = "component"
	// ContainerSection: a section of a document, from the heading at or above
	// the block to the next heading of the same or a higher level.
	ContainerSection ContainerKind = "section"
	// ContainerWindow: the blocks on either side, for a document that
	// records neither components nor headings around the block.
	ContainerWindow ContainerKind = "window"
	// ContainerDocument: a page of the whole document.
	ContainerDocument ContainerKind = "document"
)

// Container is what a passage's units are a stretch of.
type Container struct {
	Kind ContainerKind `json:"kind"`
	// Title names it: the component, the section's heading, or the document.
	Title string `json:"title"`
	// MoreBefore and MoreAfter report that the container itself goes on past
	// the units on that side.
	MoreBefore bool `json:"more_before"`
	MoreAfter  bool `json:"more_after"`
}

// Role is what a unit is to a reader of its document. A surface draws a unit
// by its role and never by its position: the first unit of a passage is often
// a paragraph from the middle of the document.
type Role string

// The roles. A block whose role nothing records is a paragraph, and a text in a
// format that names its blocks by key (Reader.Keyed).
const (
	RoleHeading   Role = "heading"
	RoleParagraph Role = "paragraph"
	RoleListItem  Role = "list_item"
	RoleCell      Role = "cell"
	RoleCaption   Role = "caption"
	RoleCode      Role = "code"
	RoleButton    Role = "button"
	RoleLabel     Role = "label"
	RoleLink      Role = "link"
	RoleText      Role = "text"
)

// Unit is one block of a passage.
type Unit struct {
	// Ref names the block. Its edition is left out: a client adds the one it
	// means, the document's own or the one asked for.
	Ref change.Ref `json:"ref"`
	// ID is the handle the holder's other routes take for the block, where it
	// has one of its own.
	ID string `json:"id,omitempty"`
	// Name is the key path of the text, in a format that names its texts by key.
	// Any other name its reader gave it is a program's address, and left out.
	Name string `json:"name,omitempty"`
	Role Role   `json:"role"`
	// Level is a heading's level, 1 to 6.
	Level int `json:"level,omitempty"`
	// Marker is the number the document shows before a list item, such as "3." or
	// "b)". It is empty for an item with a bullet.
	Marker string `json:"marker,omitempty"`
	// Cell is where the unit sits in a table, when the document's reader
	// recorded it. A unit of any role can sit in a cell: a list item in one is
	// still a list item.
	Cell *Cell `json:"cell,omitempty"`
	// TablesBefore and TablesAfter are the sizes of the tables with no text that
	// stand right before and right after the unit. Such a table has no unit of
	// its own.
	TablesBefore []TableSize `json:"tables_before,omitempty"`
	TablesAfter  []TableSize `json:"tables_after,omitempty"`
	// Pictures are the pictures the document shows at the unit, in its order. A
	// picture has no unit of its own.
	Pictures []Picture `json:"pictures,omitempty"`
	// Markup is the markup language the text is written in, such as markdown,
	// and empty for plain text.
	Markup string `json:"markup,omitempty"`
	// Fixed marks a block nobody translates here: one that stays as it is in
	// every language, such as a code sample, and one that repeats a text of the
	// document.
	Fixed bool `json:"fixed,omitempty"`
	// Repeats is the text the unit shows again. A workbook holds a text once
	// however many cells show it, and it stands at the first of them that is not
	// hidden. The unit has the text's words in both editions, and marks and changes
	// are the text's.
	Repeats *change.Ref `json:"repeats,omitempty"`
	// Hidden marks a unit the document holds and does not show: a cell of a
	// hidden sheet, row or column.
	Hidden bool `json:"hidden,omitempty"`
	// Outside marks a text that is on no page of the document: a property of the
	// file, a comment, a text of a workbook that no cell shows.
	Outside bool `json:"outside,omitempty"`
	// Appearance is how the text looks in the document, in every edition. Looks
	// are the parts of the source text that look different; nothing says which
	// words of a translation they are.
	Appearance *Appearance      `json:"appearance,omitempty"`
	Looks      []model.TextLook `json:"looks,omitempty"`
	// Source is the document's own edition.
	Source Text `json:"source"`
	// Edition is the edition asked for, and nil when that is the document's
	// own. Its rev is "absent" while the block has none.
	Edition *Text `json:"edition,omitempty"`
	// Live is how a running component finds the string, for a block one looks
	// up.
	Live *Live `json:"live,omitempty"`
}

// Appearance is how text looks in its document. What the document leaves at its
// default is left out. A surface draws it so that the text can be read on what
// is behind it, and never as markup of the document's.
type Appearance struct {
	Align      model.Align    `json:"align,omitempty"`
	Color      model.Color    `json:"color,omitzero"`
	Background model.Color    `json:"background,omitzero"`
	Size       model.TextSize `json:"size,omitempty"`
}

// Cell is where a unit sits in its table.
type Cell struct {
	// Table names the table: units with the same one are in the same table. It
	// is a key of the first block read in the table, so a request for the
	// document at that block reaches the table's first row.
	Table string `json:"table"`
	// Name is what a worksheet calls the cell, such as B4. A cell of any other
	// table has no name.
	Name string `json:"name,omitempty"`
	// Row and Column count from 1. An empty cell is no unit, so the units of a
	// table can skip numbers. The units of one cell share both.
	Row    int `json:"row"`
	Column int `json:"column"`
	// Columns is how many columns the table has, the empty ones included. It is
	// left out where the document does not say, as in a worksheet.
	Columns int `json:"columns,omitempty"`
	// Rows is how many rows the table has. It is on the last unit of a table
	// that goes on after it, with rows that hold no text.
	Rows int `json:"rows,omitempty"`
	// First marks the first unit of the table. The rows above it are empty.
	First bool `json:"first,omitempty"`
	// RowSpan and ColumnSpan are how many rows and columns a merged cell
	// covers. They never reach past the size the table states, or past the last
	// row and column the answer's units of it begin in where it states none.
	// Left out, it covers one.
	RowSpan    int `json:"row_span,omitempty"`
	ColumnSpan int `json:"column_span,omitempty"`
	// Header marks a cell that heads its column or row.
	Header bool `json:"header,omitempty"`
	// Others is how many other cells of the document show the same text (Repeats).
	Others int `json:"others,omitempty"`
	// Background is the colour of the cell, and Blanks are the colours of empty
	// cells of the table, which have no unit.
	Background model.Color       `json:"background,omitzero"`
	Blanks     []model.BlankFill `json:"blanks,omitempty"`
}

// TableSize is how many rows and columns a table with no text has.
type TableSize struct {
	Rows    int `json:"rows"`
	Columns int `json:"columns"`
	// Blanks are the colours of its cells.
	Blanks []model.BlankFill `json:"blanks,omitempty"`
}

// Picture is a picture the document shows at a unit. An answer never holds the
// picture itself: a surface asks the holder for it by the document and the id.
type Picture struct {
	// ID names what the document holds of the picture, for whoever loads it. No
	// surface shows it. Two places can show the same picture. It is empty for a
	// picture the document only links to: nobody loads one of those on the
	// document's word.
	ID string `json:"id,omitempty"`
	// At is where it stands to the unit.
	At model.PicturePlace `json:"at"`
	// Code is the id of the inline code it stands for, for one in the text. The code
	// is in the unit's source text, and in a translation that kept it.
	Code string `json:"code,omitempty"`
	// Row and Column are the cell it begins in, in the table the unit is in, and 0
	// for one in no table.
	Row    int `json:"row,omitempty"`
	Column int `json:"column,omitempty"`
	// Slide is the number of the slide it is on, where that slide has no text and so
	// no unit. Any other picture leaves it out.
	Slide int `json:"slide,omitempty"`
	// Text is its alternative text in the document's language, and Captioned says
	// that a unit of the document holds that text as well.
	Text      string `json:"text,omitempty"`
	Captioned bool   `json:"captioned,omitempty"`
	// Width and Height are the size the document shows it at, in pixels of 1/96
	// inch. Both are left out where the document does not say.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// Crop is how much of the picture the document leaves out on each side.
	Crop model.Crop `json:"crop,omitzero"`
	// Linked marks a picture that is outside the document.
	Linked bool `json:"linked,omitempty"`
}

// Text is one edition of a unit.
type Text struct {
	// Rev is the revision an operation on the edition sends as if_match.
	Rev string `json:"rev"`
	// Runs are the content. Draw them through a run projection.
	Runs []model.Run `json:"runs"`
	// Status is where the edition stands on its ladder, and empty where none
	// is recorded.
	Status string `json:"status,omitempty"`
	// Waiting marks a translation that waits for a reviewer: nobody has
	// approved it, and it is not one that waits for a new draft.
	Waiting bool `json:"waiting,omitempty"`
	// Rejected marks a translation whose wording a reviewer rejected. It
	// waits for a new draft. Where it is Waiting too, the draft that came back
	// says the same again, or the source is drafted no more, and a person
	// writes it.
	Rejected bool `json:"rejected,omitempty"`
	// Stale marks an edition made from a source that has changed since.
	Stale bool `json:"stale,omitempty"`
	// Access is who may change the edition, where that is not everybody who
	// may write in its language.
	Access *Access `json:"access,omitempty"`
}

// Access limits who may change a text.
type Access struct {
	State AccessState `json:"state"`
	// Yours reports that the reader may change it all the same.
	Yours bool `json:"yours,omitempty"`
}

// AccessState is how far a text is held back from change.
type AccessState string

const (
	// AccessRestricted is a text its owner and the reviewers of its language
	// change.
	AccessRestricted AccessState = "restricted"
	// AccessPublished is a text only somebody who manages the project
	// changes.
	AccessPublished AccessState = "published"
)

// Live is how a running component finds a string, and what to put there.
type Live struct {
	// Key is the key the component looks the string up by.
	Key string `json:"key"`
	// Text is the edition asked for in the form the component's catalog holds
	// it, inline codes in their native syntax. It goes to the running
	// component and no surface draws it.
	Text string `json:"text,omitempty"`
}

// Rung is one way to draw a passage. The ladder runs from the richest to the
// plainest.
type Rung string

const (
	// RungLive: the component running with the edition in place.
	RungLive Rung = "live"
	// RungRendered: the document as its format renders it, with each block
	// marked.
	RungRendered Rung = "rendered"
	// RungLaidOut: the container drawn from its units by role.
	RungLaidOut Rung = "laid_out"
	// RungNeighbours: the blocks before and after, in order.
	RungNeighbours Rung = "neighbours"
)

// Rungs returns the ladder, richest first.
func Rungs() []Rung {
	return []Rung{RungLive, RungRendered, RungLaidOut, RungNeighbours}
}

// Why is why a rung is not reached.
type Why string

const (
	// WhyNoComponent: the block comes from no interface component.
	WhyNoComponent Why = "no_component"
	// WhyNoHost: the collection names no place where its components run.
	WhyNoHost Why = "no_host"
	// WhyNoRendering: the format renders no document.
	WhyNoRendering Why = "no_rendering"
	// WhyNoCopy: the format renders one, and the holder keeps no copy of it for
	// this document.
	WhyNoCopy Why = "no_copy"
	// WhyNoTable: the units hold a table, and the copy the holder keeps draws
	// its cells one under another.
	WhyNoTable Why = "no_table"
	// WhyNoStructure: nothing records a component, a heading or a table around
	// the block.
	WhyNoStructure Why = "no_structure"
)

// Whys returns every reason a rung is not reached.
func Whys() []Why {
	return []Why{WhyNoComponent, WhyNoHost, WhyNoRendering, WhyNoCopy, WhyNoTable, WhyNoStructure}
}

// Step is one rung of a passage's ladder.
type Step struct {
	Rung    Rung `json:"rung"`
	Reached bool `json:"reached"`
	// Why says why the rung is not reached.
	Why Why `json:"why,omitempty"`
	// Host is the kind of place a live component runs, such as storybook.
	Host string `json:"host,omitempty"`
	// URL is where the rung is served: the place a component runs, or the
	// rendered document in the edition asked for.
	URL string `json:"url,omitempty"`
	// File is the source file of a live component, which names what to open
	// at the host.
	File string `json:"file,omitempty"`
}

// Words is where the exact words of an address are.
type Words struct {
	// Found reports whether the edition says the words, as many times as the
	// address counts. When it does not, the wording has changed and the block
	// is still the place.
	Found bool `json:"found"`
	// Span is where the words are in the edition's runs, when they are found.
	Span *model.Anchor `json:"span,omitempty"`
	// Count is how many times the edition says them.
	Count int `json:"count,omitempty"`
}

// MarkKind is a kind of thing recorded about a unit.
type MarkKind string

const (
	// MarkTerm: a term the wording uses, misses or should avoid.
	MarkTerm MarkKind = "term"
	// MarkFinding: what a check found.
	MarkFinding MarkKind = "finding"
	// MarkVoice: what a voice rule or a voice score found.
	MarkVoice MarkKind = "voice"
	// MarkProposal: a wording somebody has proposed and nobody has decided.
	MarkProposal MarkKind = "proposal"
	// MarkDecision: a recorded decision on an edition.
	MarkDecision MarkKind = "decision"
	// MarkChange: a recorded change of an edition's wording.
	MarkChange MarkKind = "change"
	// MarkNote: what a person or an agent wrote about the block.
	MarkNote MarkKind = "note"
)

// MarkKinds returns every kind of mark.
func MarkKinds() []MarkKind {
	return slices.Clone(markKinds)
}

var markKinds = []MarkKind{MarkTerm, MarkFinding, MarkVoice, MarkProposal, MarkDecision, MarkChange, MarkNote}

// TermState is the state of a term mark: how the wording stands to the term.
type TermState string

const (
	// TermUsed: the wording renders the term as its rule asks.
	TermUsed TermState = "used"
	// TermMissed: the document's own edition uses the term, and the edition
	// shown does not render it. The mark sits on the words that ask for it.
	TermMissed TermState = "missed"
	// TermWanted: the document's own edition uses the term, and nobody has
	// written the edition shown yet.
	TermWanted TermState = "wanted"
	// TermAvoid: the wording uses a word its rule says to avoid.
	TermAvoid TermState = "avoid"
)

// TermStates returns every state of a term mark.
func TermStates() []TermState {
	return []TermState{TermUsed, TermMissed, TermWanted, TermAvoid}
}

// Mark is one thing recorded about a unit. It carries what a surface draws,
// and the id that opens the rest.
type Mark struct {
	Kind MarkKind `json:"kind"`
	// ID opens the thing the mark stands for: the concept of a term, the rule
	// of a finding, a proposal, a decision, a change or a note.
	ID string `json:"id"`
	// Ref is what the mark is about: the block and the edition, with the
	// exact words when the mark sits on some.
	Ref Address `json:"ref"`
	// Span is where those words are in the edition's runs. Absent, the mark
	// is about the whole edition.
	Span *model.Anchor `json:"span,omitempty"`
	// Fails marks a term, finding or voice mark that fails the check. One that
	// does not fail only reports.
	Fails bool `json:"fails,omitempty"`
	// Suggested marks one a rule raised that nobody has established. It never
	// fails.
	Suggested bool `json:"suggested,omitempty"`
	// State is where the thing stands: a TermState; whether a proposal is
	// open; whether a decision approved or rejected the edition, or else the
	// status it gave it; or whether a change added, modified or removed the
	// edition's wording.
	State string `json:"state,omitempty"`
	// Title is the mark in one line.
	Title string `json:"title"`
	// Reasons are the reason codes recorded with a decision, such as
	// wrong_term or tone.
	Reasons []string `json:"reasons,omitempty"`
	// Suggestion is the wording it proposes, for a mark that proposes one.
	Suggestion string `json:"suggestion,omitempty"`
	// Fix is the replace_text that puts right what a term, finding or voice
	// mark reports, where its rule names the words to write instead. A change
	// set carries it as it is. A holder that takes no edit of this wording
	// leaves it out.
	Fix *change.Op `json:"fix,omitempty"`
	// By is who made it and At when (RFC 3339), where they are recorded.
	By string `json:"by,omitempty"`
	At string `json:"at,omitempty"`
}

// Unread is a kind of mark that was asked for and is not in the answer.
type Unread struct {
	Kind MarkKind `json:"kind"`
	// Why says why.
	Why UnreadWhy `json:"why"`
}

// UnreadWhy is why a kind of mark was not read.
type UnreadWhy string

const (
	// UnreadNotKept: the holder of the content keeps none of this kind.
	UnreadNotKept UnreadWhy = "not_kept"
	// UnreadFailed: reading them failed. The units are complete, and a later
	// read may bring the marks.
	UnreadFailed UnreadWhy = "failed"
)

// UnreadWhys returns every reason a kind of mark was not read.
func UnreadWhys() []UnreadWhy {
	return []UnreadWhy{UnreadNotKept, UnreadFailed}
}
