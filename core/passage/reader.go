package passage

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// Reader answers requests for a passage over one source of blocks.
type Reader struct {
	// Source reads the blocks.
	Source Source
	// Markers gather the marks. A kind none of them gathers is reported as
	// not kept.
	Markers []Marker
	// Host names where the component b comes from runs, and reports false
	// when its collection names no such place. Nil is a source with none.
	Host func(ctx context.Context, d Document, b Block) (Host, bool)
	// Rendering is the address the document is served at as its format
	// renders it, in an edition. blocks are the ones the answer shows. With no
	// address it says why: WhyNoRendering, WhyNoCopy or WhyNoTable. Nil is a
	// source whose formats render nothing.
	Rendering func(ctx context.Context, d Document, edition model.EditionKey, blocks []Block) (string, Why)
	// Keyed reports whether a format names its blocks by a key of the file, as
	// JSON and gettext catalogs do. A block of such a document whose reader
	// recorded no role is a string under its key (RoleText). Nil is a source
	// that knows no such format.
	Keyed func(format string) bool
	// Site is the server the project is connected to. The zero Site gives
	// answers with no link.
	Site Site
	// Failed is told of a marker that failed, whose kinds the answer reports
	// as unread. Nil drops the error.
	Failed func(ctx context.Context, kinds []MarkKind, err error)
}

// Host is where a component runs.
type Host struct {
	// Kind is the kind of place, such as storybook.
	Kind string
	URL  string
}

// Read answers q. A refusal is a *change.Error.
func (r *Reader) Read(ctx context.Context, q Request) (*Passage, error) {
	if err := q.Ref.Validate(); err != nil {
		return nil, err
	}
	for _, k := range q.Marks {
		if !slices.Contains(markKinds, k) {
			return nil, invalid("marks", "there is no mark of the kind "+string(k))
		}
	}
	if err := q.Only.validate(q); err != nil {
		return nil, err
	}
	q.Only = q.Only.canonical()
	st, c, err := r.stretch(ctx, q)
	if err != nil {
		return nil, err
	}

	doc := st.Document
	for i, b := range st.Blocks {
		st.Blocks[i] = b.asShown()
	}
	edition := q.Ref.Edition.Canonical()
	if edition.IsZero() {
		edition = st.Edition
	}
	// The document's own language names its own edition, unless the block holds
	// a second edition in that language.
	if edition == model.Variant(model.LocaleID(doc.Language)) && !slices.ContainsFunc(st.Blocks, func(b Block) bool {
		return !b.IsSourceEdition(edition)
	}) {
		edition = model.EditionKey{}
	}
	if edition.IsZero() {
		// Nobody translates a document into its own language.
		if q.Only != nil && q.Only.Standing != "" {
			return nil, noStanding()
		}
		if st.Counts != nil {
			st.Counts = &Counts{All: st.Counts.All}
		}
	}

	p := &Passage{
		Schema: Schema, Document: doc, Container: c, Units: make([]Unit, 0, len(st.Blocks)),
		Ref: Address{
			Ref:   change.Ref{Doc: doc.Doc, Block: q.Ref.Block, Edition: edition},
			Words: q.Ref.Words, Occurrence: q.Ref.Occurrence,
		},
		Only: q.Only, Counts: st.Counts,
	}
	keyed := r.Keyed != nil && r.Keyed(doc.Format)
	for _, b := range st.Blocks {
		p.Units = append(p.Units, unitOf(doc, b, edition, keyed))
	}
	boundSpans(p.Units)
	if st.At >= 0 {
		at := st.Blocks[st.At]
		p.Ref.Block = change.BlockKey(at.Block)
		if q.Ref.Words != "" {
			w := FindWords(runsOf(at, edition), q.Ref.Words, q.Ref.Occurrence)
			p.Words = &w
		}
	}
	if n := len(p.Units); n > 0 {
		if st.MoreBefore {
			p.Before = cursor{side: sideBefore, block: p.Units[0].Ref.Block}.encode()
		}
		if st.MoreAfter {
			p.After = cursor{side: sideAfter, block: p.Units[n-1].Ref.Block}.encode()
		}
	}
	r.climb(ctx, p, st, edition)
	if err := r.mark(ctx, p, st, edition, q.Marks); err != nil {
		return nil, err
	}
	p.Link = r.Site.Link(p.Ref)
	return p, nil
}

// stretch reads the blocks q asks for and says what they are a stretch of. The
// stretch it returns holds the answer's blocks and no others.
func (r *Reader) stretch(ctx context.Context, q Request) (*Stretch, Container, error) {
	limit := q.Limit
	switch {
	case limit <= 0:
		limit = DefaultLimit
	case limit > MaxLimit:
		limit = MaxLimit
	}
	query := Query{Doc: q.Ref.Doc, Block: q.Ref.Block, Edition: q.Ref.Edition, Only: q.Only}

	if q.Cursor != "" {
		cur, err := decodeCursor(q.Cursor)
		if err != nil {
			return nil, Container{}, err
		}
		query.Block = cur.block
		if cur.side == sideBefore {
			query.Before = limit
		} else {
			query.After = limit
		}
		st, err := r.read(ctx, query)
		if e, ok := errors.AsType[*change.Error](err); ok && e.Code == change.CodeNotFound && e.Field == "block" {
			return nil, Container{}, &change.Error{Code: change.CodeStale, Field: "cursor",
				Message: q.Ref.Doc + " no longer contains the block the cursor continues from; read the passage again"}
		}
		if err != nil {
			return nil, Container{}, err
		}
		// The page is what lies beyond the block, which the caller has.
		if cur.side == sideBefore {
			st.Blocks, st.MoreAfter = st.Blocks[:st.At], true
		} else {
			st.Blocks, st.MoreBefore = st.Blocks[st.At+1:], true
		}
		st.At = slices.IndexFunc(st.Blocks, func(b Block) bool { return answersTo(b, q.Ref.Block) })
		return st, page(st), nil
	}

	switch q.Extent {
	case ExtentContainer, "":
		if q.Ref.Block == "" {
			return nil, Container{}, invalid("ref/block", "a container is read around a block; give one, or request the document")
		}
		query.Before, query.After = Reach, Reach
		st, err := r.read(ctx, query)
		if err != nil {
			return nil, Container{}, err
		}
		c, from, to := containerOf(st)
		st.MoreBefore = st.MoreBefore || from > 0
		st.MoreAfter = st.MoreAfter || to < len(st.Blocks)
		st.Blocks, st.At = st.Blocks[from:to], st.At-from
		return st, c, nil
	case ExtentDocument:
		query.Count = true
		if q.Ref.Block == "" {
			query.After = limit
		} else {
			query.Before = (limit - 1) / 2
			query.After = limit - 1 - query.Before
		}
		st, err := r.read(ctx, query)
		if err != nil {
			return nil, Container{}, err
		}
		return st, page(st), nil
	default:
		return nil, Container{}, invalid("extent", "an extent is container or document, not "+string(q.Extent))
	}
}

// page is a stretch as a page of its document.
func page(st *Stretch) Container {
	return Container{Kind: ContainerDocument, Title: st.Document.Title, MoreBefore: st.MoreBefore, MoreAfter: st.MoreAfter}
}

// read asks the source, and holds it to the query: a block asked for is in the
// stretch it returns. A document with no title goes by its file name.
func (r *Reader) read(ctx context.Context, q Query) (*Stretch, error) {
	st, err := r.Source.Stretch(ctx, q)
	if err != nil {
		return nil, err
	}
	if q.Block != "" && (st.At < 0 || st.At >= len(st.Blocks)) {
		return nil, NoBlock(q.Doc, q.Block)
	}
	if q.Only != nil && st.Only == nil {
		return nil, &change.Error{Code: change.CodeUnsupported, Capability: "only", Field: "only",
			Message: "whoever holds the document reads it whole and narrows nothing"}
	}
	st.Document.Title = cmp.Or(st.Document.Title, path.Base(st.Document.Doc))
	return st, nil
}

// NoDocument is the refusal of a document that does not exist or that the
// caller may not see. The two read the same.
func NoDocument(doc string) *change.Error {
	return &change.Error{Code: change.CodeNotFound, Field: "doc", Message: "there is no document " + doc}
}

// NoBlock is the refusal of a block its document no longer holds.
func NoBlock(doc, block string) *change.Error {
	return &change.Error{Code: change.CodeNotFound, Field: "block", Message: doc + " contains no block " + block + "; it has been removed or rewritten"}
}

// NoEdition is the refusal of an edition the project does not write, with the
// ones it does.
func NoEdition(doc string, edition model.EditionKey, writes []model.EditionKey) *change.Error {
	e := &change.Error{Code: change.CodeNotFound, Field: "edition",
		Message: "the project writes no " + change.Ref{Edition: edition}.EditionText() + " edition of " + doc}
	for _, k := range writes {
		e.Candidates = append(e.Candidates, change.Candidate{Key: change.Ref{Edition: k}.EditionText()})
	}
	return e
}

func invalid(field, message string) *change.Error {
	return &change.Error{Code: change.CodeInvalid, Field: field, Message: message}
}

// answersTo reports whether key is one of the keys b answers to.
func answersTo(b Block, key string) bool {
	return key != "" && (key == b.Key || key == b.Name || key == b.Block.ID || key == b.ID)
}

// unitOf is b as an answer shows it. keyed is RoleIn's.
func unitOf(doc Document, b Block, edition model.EditionKey, keyed bool) Unit {
	role, level := RoleIn(b.Block, keyed)
	src, _ := b.Edition(model.EditionKey{})
	u := Unit{
		Ref:    change.Ref{Doc: doc.Doc, Block: change.BlockKey(b.Block)},
		ID:     b.ID,
		Name:   keyName(b.Block, keyed),
		Role:   role,
		Level:  level,
		Cell:   cellOf(b.Block),
		Markup: MarkupOf(doc.Doc, model.RunsText(b.SourceRuns())),
		Fixed:  !b.Translatable, Hidden: b.Visibility() == model.VisibilityHidden, Outside: Outside(b.Block),
		Source: Text{Rev: b.SourceRev, Runs: held(b.SourceRuns()), Status: string(src.Status), Access: b.SourceAccess},
	}
	if role == RoleListItem {
		u.Marker = markerOf(b.Block)
	}
	u.TablesBefore, u.TablesAfter = emptyTables(b.Block)
	u.Pictures = picturesOf(b, u.Cell)
	u.Appearance = AppearanceOf(b.Block)
	if u.Cell != nil {
		u.Cell.Background = b.Appearance().CellBackground
	}
	u.Looks = b.TextLooks()
	if u.Source.Rev == "" {
		u.Source.Rev = sourceRevision(b.Block, model.LocaleID(doc.Language))
	}
	if b.Shows != nil {
		u.Repeats = &change.Ref{Doc: doc.Doc, Block: change.BlockKey(b.Shows)}
	}
	var shown []model.Run
	if !edition.IsZero() {
		t := editionText(b, edition)
		if u.Fixed {
			// Nobody has anything to decide here.
			t.Status, t.Waiting = "", false
		}
		shown = t.Runs
		u.Edition = &t
	}
	if key := b.Properties[messageProperty]; key != "" {
		u.Live = &Live{Key: key}
		if len(shown) > 0 {
			u.Live.Text = model.RenderRunsWithData(shown)
		}
	}
	return u
}

// AppearanceOf is how b looks as a whole, and nil where it looks like the
// document's default.
func AppearanceOf(b *model.Block) *Appearance {
	a := b.Appearance()
	look := Appearance{Align: a.Align, Color: a.Color, Background: a.Background, Size: a.Size}
	if look == (Appearance{}) {
		return nil
	}
	return &look
}

// cellOf is where b sits in its table, and nil where its reader recorded no
// position, or one that no table has. The spans are the file's own claim until
// boundSpans has seen the table.
func cellOf(b *model.Block) *Cell {
	s, ok := b.Structure()
	at := b.TablePlace()
	if !ok || s == nil || s.Cell == nil || at.Row == 0 || at.Column == 0 {
		return nil
	}
	name := ""
	if g, ok := b.Geometry(); ok && g != nil && g.Origin == model.OriginCellGrid {
		// A worksheet records a merged cell's extent in its geometry.
		at = model.LimitPlace(at.Row, at.Column, int(min(g.BBox.W, model.MaxTableColumns)), int(min(g.BBox.H, model.MaxTableRows)))
		name = sheetCell(at.Row, at.Column)
	}
	c := &Cell{Table: s.Cell.Table, Name: name, Row: at.Row, Column: at.Column, Header: s.Role == model.RoleTableHeader,
		RowSpan: at.Rows, ColumnSpan: at.Columns, First: s.Cell.Table == b.Name, Others: max(s.Cell.Others, 0),
		Blanks: model.CheckedBlanks(s.Cell.Blanks)}
	if n := s.Cell.Columns; n >= c.Column && n <= model.MaxTableColumns {
		c.Columns = n
	}
	if n := s.Cell.Rows; n > c.Row && n <= model.MaxTableRows {
		c.Rows = n
	}
	return c
}

// longestMarker is how many characters the number of a list item has at most. A
// document can hold any text there, and a surface draws it beside the item.
const longestMarker = 40

// markerOf is the number the document shows before b, and empty for one that is
// longer than a number can be.
func markerOf(b *model.Block) string {
	marker := b.ListMarker()
	if utf8.RuneCountInString(marker) > longestMarker {
		return ""
	}
	return marker
}

// emptyTables are the tables with no text beside b, without the ones whose size
// no table has.
func emptyTables(b *model.Block) (before, after []TableSize) {
	s, ok := b.Structure()
	if !ok || s == nil {
		return nil, nil
	}
	sizes := func(in []model.TableSize) (out []TableSize) {
		for _, t := range in {
			if t.Exists() {
				out = append(out, TableSize{Rows: t.Rows, Columns: t.Columns, Blanks: model.CheckedBlanks(t.Blanks)})
			}
		}
		return out
	}
	return sizes(s.TablesBefore), sizes(s.TablesAfter)
}

// mostPictures is how many pictures of one place an answer names. A file can put
// any number of them there, and every one is drawn.
const mostPictures = 100

// PicturesAt names the pictures b holds, as an answer names those of a unit, for a
// surface that draws a document from its blocks.
func PicturesAt(b Block) []Picture { return picturesOf(b, cellOf(b.Block)) }

// picturesOf are the pictures at b, which is in cell where it is in a table.
func picturesOf(b Block, cell *Cell) []Picture {
	in := b.Pictures[:min(len(b.Pictures), mostPictures)]
	out := make([]Picture, 0, len(in))
	for _, p := range in {
		pic := Picture{
			ID: p.Part, At: p.At, Code: p.Code, Slide: p.Slide, Text: p.Text, Captioned: p.Captioned,
			Width: p.Width, Height: p.Height, Crop: p.Crop, Linked: p.Part == "",
		}
		if cell != nil && p.At == model.PictureBelow && p.Row > 0 && p.Column > 0 {
			at := model.LimitPlace(p.Row, p.Column, 1, 1)
			if at.Row > 0 && at.Column > 0 {
				pic.Row, pic.Column = at.Row, at.Column
			}
		}
		out = append(out, pic)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// boundSpans holds every merged cell to its table: none reaches past the size
// the table states, or past the last row and column a cell of the table begins
// in where it states none. A file can claim any extent, and a surface lays out
// its grid by the numbers it is given.
func boundSpans(units []Unit) {
	type size struct{ rows, columns int }
	tables := map[string]size{}
	for _, u := range units {
		if c := u.Cell; c != nil {
			t := tables[c.Table]
			tables[c.Table] = size{max(t.rows, c.Row, c.Rows), max(t.columns, c.Column, c.Columns)}
		}
	}
	span := func(n, most int) int {
		if n = min(n, most); n > 1 {
			return n
		}
		return 0
	}
	for _, u := range units {
		if c := u.Cell; c != nil {
			t := tables[c.Table]
			c.RowSpan, c.ColumnSpan = span(c.RowSpan, t.rows-c.Row+1), span(c.ColumnSpan, t.columns-c.Column+1)
		}
	}
}

// sourceRevision is the revision of b's own edition as the change service
// reads it. A source may hold a block that names no language of its own, and
// the service names the edition by the language the document is written in.
func sourceRevision(b *model.Block, language model.LocaleID) string {
	if b.SourceLocale == "" && language != "" {
		return model.RunsRevision(model.Variant(language), b.SourceRuns())
	}
	return model.EditionRevision(b, model.EditionKey{})
}

// held is runs, never nil, so an empty edition is an empty list on the wire.
func held(runs []model.Run) []model.Run {
	if runs == nil {
		return []model.Run{}
	}
	return runs
}

// runsOf is the content of an edition of b, the document's own for the zero
// key.
func runsOf(b Block, edition model.EditionKey) []model.Run {
	e, _ := b.Edition(edition)
	return e.Runs
}

// climb fills the ladder: how each rung is reached, or why it is not.
func (r *Reader) climb(ctx context.Context, p *Passage, st *Stretch, edition model.EditionKey) {
	live := Step{Rung: RungLive, Why: WhyNoComponent}
	structured := p.Container.Kind == ContainerComponent || p.Container.Kind == ContainerSection
	for i, b := range st.Blocks {
		component := b.Properties[componentProperty] != ""
		structured = structured || p.Units[i].Cell != nil ||
			p.Container.Kind == ContainerDocument && (component || p.Units[i].Role == RoleHeading)
	}
	if st.At >= 0 {
		if at := st.Blocks[st.At]; at.Properties[componentProperty] != "" {
			live.Why = WhyNoHost
			if file := at.Properties[fileProperty]; file != "" && r.Host != nil {
				if h, ok := r.Host(ctx, p.Document, at); ok {
					live = Step{Rung: RungLive, Reached: true, Host: h.Kind, URL: h.URL, File: file}
				}
			}
		}
	}
	rendered := Step{Rung: RungRendered, Why: WhyNoRendering}
	if r.Rendering != nil {
		if u, why := r.Rendering(ctx, p.Document, edition, st.Blocks); u != "" {
			rendered = Step{Rung: RungRendered, Reached: true, URL: u}
		} else {
			rendered.Why = why
		}
	}
	laidOut := Step{Rung: RungLaidOut, Reached: structured}
	if !structured {
		laidOut.Why = WhyNoStructure
	}
	p.Ladder = []Step{live, rendered, laidOut, {Rung: RungNeighbours, Reached: true}}
	for _, s := range p.Ladder {
		if s.Reached {
			p.Rung = s.Rung
			break
		}
	}
}

// mark gathers the marks of the kinds asked for, puts them in reading order
// and names the words each sits on.
func (r *Reader) mark(ctx context.Context, p *Passage, st *Stretch, edition model.EditionKey, kinds []MarkKind) error {
	p.Marks = []Mark{}
	if kinds == nil {
		kinds = markKinds
	}
	kept := map[MarkKind]bool{}
	failed := map[MarkKind]bool{}
	index := make(map[string]int, len(p.Units))
	for i, u := range p.Units {
		index[u.Ref.Block] = i
	}
	q := MarkQuery{Document: p.Document, Edition: edition, Blocks: st.Blocks}
	for _, m := range r.Markers {
		var mine []MarkKind
		for _, k := range m.Kinds() {
			if slices.Contains(kinds, k) {
				mine = append(mine, k)
				kept[k] = true
			}
		}
		if len(mine) == 0 {
			continue
		}
		marks, err := m.Marks(ctx, q)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			for _, k := range mine {
				failed[k] = true
			}
			if r.Failed != nil {
				r.Failed(ctx, mine, err)
			}
			continue
		}
		for _, mk := range marks {
			i, ok := index[mk.Ref.Block]
			if !ok || !slices.Contains(mine, mk.Kind) {
				continue
			}
			p.Marks = append(p.Marks, addressed(mk, p.Document.Doc, st.Blocks[i]))
		}
	}
	slices.SortStableFunc(p.Marks, func(a, b Mark) int {
		return cmp.Or(
			cmp.Compare(index[a.Ref.Block], index[b.Ref.Block]),
			// The document's own edition before a translation of it.
			strings.Compare(a.Ref.EditionText(), b.Ref.EditionText()),
			// A mark on the whole edition before the marks on its words.
			compareSpans(a.Span, b.Span),
			cmp.Compare(slices.Index(markKinds, a.Kind), slices.Index(markKinds, b.Kind)),
		)
	})
	for _, k := range kinds {
		switch {
		case !kept[k]:
			p.Unread = append(p.Unread, Unread{Kind: k, Why: UnreadNotKept})
		case failed[k]:
			// What another marker read of the kind is part of the picture, so
			// the kind is unread and shows nothing.
			p.Marks = slices.DeleteFunc(p.Marks, func(m Mark) bool { return m.Kind == k })
			p.Unread = append(p.Unread, Unread{Kind: k, Why: UnreadFailed})
		}
	}
	return nil
}

// addressed completes a mark's address: its document, and the exact words its
// span covers. An edition in the block's own language is the document's own.
func addressed(m Mark, doc string, b Block) Mark {
	m.Ref.Doc = doc
	if b.IsSourceEdition(m.Ref.Edition) {
		m.Ref.Edition = model.EditionKey{}
	}
	m.Ref.Words, m.Ref.Occurrence = "", 0
	if m.Span == nil {
		return m
	}
	if m.Span.Kind == model.AnchorBlock || m.Span.IsZero() {
		m.Span = nil
		return m
	}
	if words, n, ok := WordsAt(runsOf(b, m.Ref.Edition), *m.Span); ok {
		m.Ref.Words, m.Ref.Occurrence = words, n
	}
	return m
}

// compareSpans orders spans by where they start, a missing one first.
func compareSpans(a, b *model.Anchor) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return cmp.Or(cmp.Compare(startRun(a), startRun(b)), cmp.Compare(len(a.Path), len(b.Path)),
		cmp.Compare(a.Start.Run, b.Start.Run), cmp.Compare(a.Start.Offset, b.Start.Offset))
}

// startRun is the top-level run a span starts in.
func startRun(a *model.Anchor) int {
	if len(a.Path) > 0 {
		return a.Path[0].Index
	}
	return a.Start.Run
}

// ── Cursors ────────────────────────────────────────────────────────────────

const (
	sideBefore = "b"
	sideAfter  = "a"
)

// cursor continues a read on one side of a block.
type cursor struct{ side, block string }

// cursorPrefix is the cursor format's version.
const cursorPrefix = "p1"

func (c cursor) encode() string {
	return cursorPrefix + c.side + ":" + base64.RawURLEncoding.EncodeToString([]byte(c.block))
}

func decodeCursor(s string) (cursor, error) {
	head, key, ok := strings.Cut(s, ":")
	side, versioned := strings.CutPrefix(head, cursorPrefix)
	block, err := base64.RawURLEncoding.DecodeString(key)
	if !ok || !versioned || err != nil || len(block) == 0 || side != sideBefore && side != sideAfter {
		return cursor{}, invalid("cursor", "this is no cursor a passage returned")
	}
	return cursor{side: side, block: string(block)}, nil
}
