package server

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/registry"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
)

// A passage of a stream: a block, or a page of its document, with what is
// recorded about it (core/passage). The reader there works out the container,
// the roles, the ladder and the cursors. This file provides what it reads
// from: the blocks of one item (streamPassages), and one marker for each place
// the server keeps something about a block.
//
// Every read is bounded by the blocks the answer can hold, and each marker
// asks the store one question about all of them.

// streamPassages is the passage.Source of one stream of a project.
type streamPassages struct {
	s      *Server
	proj   *store.Project
	stream string
	// slug is the workspace's, which the addresses in an answer name.
	slug string
	// translatable leaves out the text that stays the same in every language.
	translatable bool
	// anyEdition shows an edition in a language the project does not write,
	// as one nobody has written.
	anyEdition bool
	// reader is who reads, for the texts not everybody may change. Without
	// one, an answer says nothing about those.
	reader *passageReaderOf

	// What the last Stretch read, for the markers and the ladder: the item,
	// its collection, the rows by id, the decisions on them, and the draft
	// marks that some of those need.
	item       *store.Item
	collection *store.Collection
	rows       map[string]*venue.StoredBlock
	decisions  map[decisionOn]venue.UnitDecision
	marks      draftedSince
	decided    error
	// owner is where the source is edited, when that is not here.
	owner *passage.Owner
}

// passageReaderOf is the member a passage is read for, and what they hold.
type passageReaderOf struct {
	userID string
	holds  permissionTo
}

// decisionOn names the decision on one edition of a unit.
type decisionOn struct{ unit, variant string }

var _ passage.Source = (*streamPassages)(nil)

// Stretch reads the blocks q asks for.
func (p *streamPassages) Stretch(ctx context.Context, q passage.Query) (*passage.Stretch, error) {
	item, err := p.document(ctx, q.Doc)
	if err != nil {
		return nil, err
	}
	p.item = item
	doc := passage.Document{Doc: item.Name, Format: item.Format, Language: string(p.proj.DefaultSourceLanguage), CollectionID: item.CollectionID}
	if item.CollectionID != "" {
		if p.collection, err = p.s.ContentStore.GetCollection(ctx, p.proj.ID, item.CollectionID); err != nil {
			return nil, err
		}
		if p.collection != nil {
			doc.Collection = p.collection.Name
		}
	}
	synced, err := p.s.sourceSyncedFrom(ctx, p.proj.WorkspaceID, p.proj.ID, p.collection)
	if err != nil {
		slog.WarnContext(ctx, "passage: who owns the document's source could not be read",
			"project", p.proj.ID, "item", item.Name, "error", err)
		p.owner = &passage.Owner{Kind: passage.OwnerUnread}
	} else {
		p.owner = synced.owner()
	}
	doc.Owner = p.owner
	if !p.anyEdition && !p.writes(q.Edition) {
		return nil, passage.NoEdition(item.Name, q.Edition, editionsOf(p.proj))
	}

	st := &passage.Stretch{Document: doc}
	rows, err := p.around(ctx, item.Name, q, st)
	if err != nil {
		return nil, err
	}
	p.readDecisions(ctx, item.Name, rows, q.Edition)
	awaits, err := p.awaitingDraft(ctx, rows, q.Edition)
	if err != nil {
		return nil, err
	}
	limited, err := p.limited(ctx, rows)
	if err != nil {
		return nil, err
	}
	repeated, err := repeatedTexts(ctx, p.s.ContentStore, p.proj.ID, p.stream, item.Name, rows)
	if err != nil {
		return nil, err
	}
	st.Blocks = make([]passage.Block, 0, len(rows))
	p.rows = make(map[string]*venue.StoredBlock, len(rows))
	for _, sb := range rows {
		if sb.Block.SourceLocale == "" {
			// No row keeps the language its source is in.
			sb.Block.SourceLocale = p.proj.DefaultSourceLanguage
		}
		p.rows[sb.Block.ID] = sb
		st.Blocks = append(st.Blocks, passage.Block{
			Block: sb.Block, ID: sb.Block.ID, Stale: p.stale(sb, q.Edition),
			Rejected: awaits[sb.Block.ID] || p.rejected(sb, q.Edition), AwaitsDraft: awaits[sb.Block.ID],
			Access:       p.access(limited[sb.Block.ID], q.Edition.Locale),
			SourceAccess: p.access(limited[sb.Block.ID], p.proj.DefaultSourceLanguage),
			Shows:        repeated[sb.Block.RepeatedText()],
		})
	}
	return st, nil
}

// repeatedTexts is the texts that rows of an item show again
// (model.Block.RepeatedText), by name. The names come from whoever pushed the
// document, so they are looked up in the same item of the same stream, and one that
// names no text there is left out.
func repeatedTexts(ctx context.Context, cs store.ContentStore, projectID, stream, item string, rows []*venue.StoredBlock) (map[string]*model.Block, error) {
	texts := map[string]*model.Block{}
	add := func(rows []*venue.StoredBlock) {
		for _, sb := range rows {
			if sb != nil && sb.Block != nil && sb.Block.Name != "" && sb.Block.Translatable && texts[sb.Block.Name] == nil {
				texts[sb.Block.Name] = sb.Block
			}
		}
	}
	add(rows)
	var names []string
	for _, sb := range rows {
		if name := sb.Block.RepeatedText(); name != "" && texts[name] == nil && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	keyed, ok := cs.(store.BlockWriteStore)
	if len(names) == 0 || !ok {
		return texts, nil
	}
	found, err := keyed.ItemBlocks(ctx, projectID, stream, item, names)
	if err != nil {
		return nil, err
	}
	add(found)
	return texts, nil
}

// limited reads which of rows not everybody may change.
func (p *streamPassages) limited(ctx context.Context, rows []*venue.StoredBlock) (map[string]store.BlockAccess, error) {
	as, ok := store.Capability[store.BlockAccessStore](p.s.ContentStore)
	if p.reader == nil || !ok || len(rows) == 0 {
		return nil, nil
	}
	ids := make([]string, len(rows))
	for i, sb := range rows {
		ids[i] = sb.Block.ID
	}
	return as.LimitedBlocks(ctx, p.proj.ID, p.stream, ids)
}

// access is a held-back block's state as the reader of a text in locale meets
// it, and nil for an open block.
func (p *streamPassages) access(a store.BlockAccess, locale model.LocaleID) *passage.Access {
	if a.State == "" {
		return nil
	}
	return &passage.Access{State: passage.AccessState(a.State),
		Yours: accessPermits(a.State, a.OwnerID, p.reader.userID, string(locale), p.reader.holds)}
}

// document reads the item doc names. A generated item answers to its source
// file too (itemFor), so that a link printed in a checkout opens it.
func (p *streamPassages) document(ctx context.Context, doc string) (*store.Item, error) {
	item, err := p.s.ContentStore.GetItem(ctx, p.proj.ID, p.stream, doc)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if item != nil && err == nil {
		return item, nil
	}
	items, err := p.s.ContentStore.ListItems(ctx, p.proj.ID, p.stream)
	if err != nil {
		return nil, err
	}
	if item = itemFor(items, doc); item == nil {
		return nil, passage.NoDocument(doc)
	}
	return item, nil
}

// around reads the rows of item q asks for. It writes to st the index of the
// block q names among them, whether the item goes on past them on either side,
// and how the item's blocks stand.
func (p *streamPassages) around(ctx context.Context, item string, q passage.Query, st *passage.Stretch) ([]*venue.StoredBlock, error) {
	read := func(bq store.BlockQuery) ([]*venue.StoredBlock, error) {
		bq.ProjectID, bq.Stream, bq.ItemName = p.proj.ID, p.stream, item
		if p.translatable {
			bq.Translatable = &p.translatable
		}
		got, err := p.s.ContentStore.GetBlocks(ctx, bq)
		return slices.DeleteFunc(got, func(sb *venue.StoredBlock) bool { return sb == nil || sb.Block == nil }), err
	}
	st.At = -1
	var anchor []*venue.StoredBlock
	var id string
	if q.Block != "" {
		sb, err := p.block(ctx, item, q.Block)
		if err != nil {
			return nil, err
		}
		anchor, id = []*venue.StoredBlock{sb}, sb.Block.ID
	}
	// A row more than wanted is read on each side to know whether the item goes
	// on there.
	before := store.BlockQuery{DocumentBefore: id, Limit: q.Before + 1}
	after := store.BlockQuery{DocumentAfter: id, Limit: q.After + 1}
	if id == "" {
		q.Before, after = 0, store.BlockQuery{Order: store.BlockOrderDocument, Limit: q.After + 1}
	}
	if q.Only != nil || q.Count {
		narrowed, ok, err := p.narrow(ctx, item, id, q)
		if err != nil {
			return nil, err
		}
		if ok && q.Count {
			st.Counts = &narrowed.Counts
		}
		if ok && q.Only != nil {
			st.Only = q.Only
			before = store.BlockQuery{IDs: narrowed.Before, Order: store.BlockOrderDocument}
			after = store.BlockQuery{IDs: narrowed.After, Order: store.BlockOrderDocument}
			// No id is every row to a query.
			q.Before, q.After = min(q.Before, len(narrowed.Before)), min(q.After, len(narrowed.After))
		}
	}
	// Both sides arrive in document order: the one before with its nearest row
	// last, and the one after with its nearest row first.
	var head, tail []*venue.StoredBlock
	var err error
	if q.Before > 0 {
		if head, err = read(before); err != nil {
			return nil, err
		}
		if n := len(head) - q.Before; n > 0 {
			head, st.MoreBefore = head[n:], true
		}
	}
	if q.After > 0 {
		if tail, err = read(after); err != nil {
			return nil, err
		}
		if len(tail) > q.After {
			tail, st.MoreAfter = tail[:q.After], true
		}
	}
	if anchor != nil {
		st.At = len(head)
	}
	return slices.Concat(head, anchor, tail), nil
}

// narrow asks the store which blocks of item q.Only keeps around the block id
// names, and how the item's blocks stand. It reports false for a store that
// reads an item whole.
func (p *streamPassages) narrow(ctx context.Context, item, id string, q passage.Query) (store.NarrowedItem, bool, error) {
	narrower, ok := store.Capability[store.ItemNarrower](p.s.ContentStore)
	if !ok {
		return store.NarrowedItem{}, false, nil
	}
	ask := store.ItemNarrowing{ProjectID: p.proj.ID, Stream: p.stream, ItemName: item, Block: id}
	if !q.Edition.IsZero() {
		ask.Locale = bstore.VariantKeyText(q.Edition)
		held, gate, err := p.verdicts(ctx)
		if err != nil {
			return store.NarrowedItem{}, false, err
		}
		if held != nil {
			ask.Gate = held.GateFor(gate.collectionOf(item))
		}
	}
	if q.Only != nil {
		ask.Only = *q.Only
		if q.Before > 0 {
			ask.Before = q.Before + 1
		}
		if q.After > 0 {
			ask.After = q.After + 1
		}
	}
	got, err := narrower.NarrowItem(ctx, ask)
	return got, true, err
}

// verdicts are the verdicts that hold for the stream's translations (verdictsHeld).
func (p *streamPassages) verdicts(ctx context.Context) (*store.ShipGateQuery, *termGate, error) {
	collections, err := p.s.ContentStore.ListCollections(ctx, p.proj.ID, p.stream)
	if err != nil {
		return nil, nil, err
	}
	var sourceOnly []string
	for _, c := range collections {
		if c.SourceOnly() {
			sourceOnly = append(sourceOnly, c.ID)
		}
	}
	return p.s.verdictsHeld(ctx, p.proj, p.stream, sourceOnly)
}

// block reads the block key names in item: by its durable key, then by its row
// id, then by the name its format gives it, which two blocks can share.
func (p *streamPassages) block(ctx context.Context, item, key string) (*venue.StoredBlock, error) {
	keyed, ok := p.s.ContentStore.(store.BlockWriteStore)
	if !ok {
		return nil, &change.Error{Code: change.CodeUnsupported, Capability: "stream", Message: "the content store reads no block by its key"}
	}
	found, err := keyed.ItemBlocks(ctx, p.proj.ID, p.stream, item, []string{key})
	if err != nil {
		return nil, err
	}
	for _, is := range []func(*venue.StoredBlock) bool{
		func(sb *venue.StoredBlock) bool { return sb.SourceID == key },
		func(sb *venue.StoredBlock) bool { return sb.Block.ID == key },
		func(sb *venue.StoredBlock) bool { return sb.Block.Name == key },
	} {
		for _, sb := range found {
			if sb != nil && sb.Block != nil && is(sb) {
				return sb, nil
			}
		}
	}
	return nil, passage.NoBlock(item, key)
}

// writes reports whether the project writes an edition in k's language.
func (p *streamPassages) writes(k model.EditionKey) bool {
	if k.IsZero() {
		return true
	}
	locale := model.NormalizeLocale(k.Locale)
	return locale == model.NormalizeLocale(p.proj.DefaultSourceLanguage) ||
		slices.ContainsFunc(p.proj.TargetLanguages, func(l model.LocaleID) bool { return model.NormalizeLocale(l) == locale })
}

// editionsOf are the translations a project writes.
func editionsOf(proj *store.Project) []model.EditionKey {
	out := make([]model.EditionKey, 0, len(proj.TargetLanguages))
	for _, l := range proj.TargetLanguages {
		out = append(out, model.Variant(l))
	}
	return out
}

// readDecisions reads the decisions on rows, for the document's own edition and
// the one shown. They say whether a translation that records no source of its
// own is out of date, and they are the decision marks. A failed read is kept
// for the marks to report.
func (p *streamPassages) readDecisions(ctx context.Context, item string, rows []*venue.StoredBlock, shown model.EditionKey) {
	p.decisions, p.decided = map[decisionOn]venue.UnitDecision{}, nil
	reader, ok := p.s.ContentStore.(store.BlockRecordsReader)
	if !ok {
		p.decided = errors.New("the content store reads no decisions of a set of blocks")
		return
	}
	variants := []string{string(p.proj.DefaultSourceLanguage)}
	if !shown.IsZero() {
		variants = append(variants, bstore.VariantKeyText(shown))
	}
	units := make([]string, 0, len(rows))
	for _, sb := range rows {
		if sb.SourceID != "" {
			units = append(units, sb.SourceID)
		}
	}
	found, err := reader.DecisionsOn(ctx, p.proj.ID, p.stream, item, units, variants)
	if err != nil {
		p.decided = err
		return
	}
	if p.marks, p.decided = readDraftedSince(ctx, p.s.ContentStore, p.proj.ID, p.stream, found); p.decided != nil {
		return
	}
	for _, d := range found {
		p.decisions[decisionOn{d.Unit, d.Variant}] = d
	}
}

// awaitingDraft reports, by block, the rows whose translation shown is
// rejected and waits for a new draft.
func (p *streamPassages) awaitingDraft(ctx context.Context, rows []*venue.StoredBlock, shown model.EditionKey) (map[string]bool, error) {
	if shown.IsZero() || len(rows) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(rows))
	for _, sb := range rows {
		ids = append(ids, sb.Block.ID)
	}
	rejected, err := rejectedAwaitingDraft(ctx, p.s.ContentStore, p.proj.ID, p.stream, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for ref := range rejected {
		if ref.Locale == bstore.VariantKeyText(shown) {
			out[ref.BlockID] = true
		}
	}
	return out, nil
}

// rejected reports whether the decision on record rejects the edition shown in
// the wording it has.
func (p *streamPassages) rejected(sb *venue.StoredBlock, k model.EditionKey) bool {
	return !k.IsZero() && p.marks.rejects(p.decisions[decisionOn{sb.SourceID, bstore.VariantKeyText(k)}], sb, k)
}

// stale reports whether the edition shown was made from a source that has
// changed (venue.TranslationStale).
func (p *streamPassages) stale(sb *venue.StoredBlock, k model.EditionKey) bool {
	decision := p.decisions[decisionOn{sb.SourceID, bstore.VariantKeyText(k)}]
	return venue.TranslationStale(sb.Block, k, decision, sb.SourceRevision)
}

// host names where a component of the item's collection runs.
func (p *streamPassages) host(context.Context, passage.Document, passage.Block) (passage.Host, bool) {
	if p.collection == nil || p.collection.PreviewKind == "" || p.collection.PreviewURL == "" {
		return passage.Host{}, false
	}
	return passage.Host{Kind: p.collection.PreviewKind, URL: p.collection.PreviewURL}, true
}

// rendering is the address of the document as its format renders it
// (HandleRenderDocumentPreview). A listing of the blocks is no rendering, and
// one that draws the table of the answer as a list of its cells shows less than
// the units do.
func (p *streamPassages) rendering(ctx context.Context, d passage.Document, k model.EditionKey, blocks []passage.Block) (string, passage.Why) {
	var drawn string
	if p.item != nil {
		var err error
		if drawn, err = p.s.ContentStore.FormatPreview(ctx, p.proj.ID, p.stream, p.item.Name); err != nil {
			slog.WarnContext(ctx, "passage: the document's preview could not be read",
				"project", p.proj.ID, "item", p.item.Name, "error", err)
		}
	}
	switch {
	case drawn == "":
		if p.s.rendersDocuments(d.Format) {
			return "", passage.WhyNoCopy
		}
		return "", passage.WhyNoRendering
	case !drawsTables(drawn, blocks):
		return "", passage.WhyNoTable
	}
	q := url.Values{"item": {d.Doc}}
	if !k.IsZero() {
		q.Set("locale", change.Ref{Edition: k}.EditionText())
	}
	return "/api/v1/" + url.PathEscape(p.slug) + "/" + url.PathEscape(p.proj.ID) +
		"/preview/" + url.PathEscape(cmp.Or(p.stream, passage.MainStream)) + "?" + q.Encode(), ""
}

// rendersDocuments reports whether the reader of a format renders a document.
func (s *Server) rendersDocuments(name string) bool {
	if s.FormatRegistry == nil || name == "" {
		return false
	}
	r, err := s.FormatRegistry.NewReader(registry.FormatID(name))
	if err != nil {
		return false
	}
	_, ok := r.(format.PreviewBuilder)
	return ok
}

// namesBlocksByKey reports whether a format names its blocks by a key of the
// file.
func (s *Server) namesBlocksByKey(name string) bool {
	return s.FormatRegistry != nil && s.FormatRegistry.NamesBlocksByKey(registry.FormatID(name))
}

// drawsTables reports whether a stored preview draws the cells among blocks as
// cells of a table. A renderer treats every cell alike, so the first answers
// for them all.
func drawsTables(preview string, blocks []passage.Block) bool {
	for _, b := range blocks {
		if s, ok := b.Structure(); ok && s != nil && s.Cell != nil {
			return editor.PreviewDrawsCell(preview, change.BlockKey(b.Block))
		}
	}
	return true
}

// passageReader answers requests for passages of one stream of proj, with the
// marks the server keeps. slug is the workspace's, and by who reads.
func (s *Server) passageReader(ctx context.Context, proj *store.Project, stream, slug string, by *passageReaderOf, q passage.Request) *passage.Reader {
	src := &streamPassages{s: s, proj: proj, stream: stream, slug: slug, reader: by}
	wording := &wordingChecks{src: src, points: s.newPointChecks(ctx, proj, stream)}
	names := &actorNames{s: s, workspaceID: proj.WorkspaceID}
	markers := []passage.Marker{
		&termMarker{wording: wording},
		&findingMarker{wording: wording},
		&voiceMarker{wording: wording},
		&decisionMarker{src: src, names: names},
		&noteMarker{names: names},
	}
	if s.SourceProposalStore != nil {
		markers = append(markers, &proposalMarker{src: src, names: names})
	}
	// The stream records the changes of a translation and none of the source,
	// so an answer with no translation says it keeps none.
	if k := q.Ref.Edition; !k.IsZero() && k.Canonical() != model.Variant(proj.DefaultSourceLanguage).Canonical() {
		markers = append(markers, &changeMarker{src: src, names: names})
	}
	return &passage.Reader{
		Source: src, Markers: markers, Host: src.host, Rendering: src.rendering, Keyed: s.namesBlocksByKey,
		Site: passage.Site{Server: s.Config.AppPublicURL, Workspace: slug, Project: proj.ID, Stream: stream},
		Failed: func(ctx context.Context, kinds []passage.MarkKind, err error) {
			slog.WarnContext(ctx, "passage: marks not read", "project", proj.ID, "stream", stream, "kinds", kinds, "error", err)
		},
	}
}

// ── Marks ──────────────────────────────────────────────────────────────────

// wordingChecks holds the wording of an answer to the rules at the item's
// point, once for the markers that report what it finds.
type wordingChecks struct {
	src    *streamPassages
	points *derivePointChecks

	done  bool
	found []wordingFinding
	err   error

	held   *termGate
	opened bool
}

// gate is the ship gate over the translations the answer shows, resolved once
// for the markers that report what it says. Review and approve-passing decide by
// the same gate.
func (w *wordingChecks) gate(ctx context.Context, locale model.LocaleID) (*termGate, error) {
	if w.opened {
		return w.held, nil
	}
	gate, err := w.src.s.resolveTermGate(ctx, w.src.proj, w.src.stream, w.src.proj.WorkspaceID, []model.LocaleID{locale})
	if err != nil {
		return nil, err
	}
	w.held, w.opened = gate, true
	return gate, nil
}

// wordingFinding is a finding on the wording of one edition of a block.
type wordingFinding struct {
	at      change.Ref
	family  string
	finding check.Finding
	fix     *change.Op
}

// eachShown calls fn with each edition of b the answer shows and somebody has
// written, and the language it is in.
func eachShown(q passage.MarkQuery, b passage.Block, fn func(at change.Ref, runs []model.Run, locale model.LocaleID)) {
	key := change.BlockKey(b.Block)
	fn(change.Ref{Block: key}, b.SourceRuns(), model.LocaleID(q.Document.Language))
	if q.Edition.IsZero() {
		return
	}
	if e, ok := b.Edition(q.Edition); ok && len(e.Runs) > 0 {
		fn(change.Ref{Block: key, Edition: q.Edition}, e.Runs, q.Edition.Locale)
	}
}

// findings are what the voice and the word rules find in the editions shown.
func (w *wordingChecks) findings(ctx context.Context, q passage.MarkQuery) ([]wordingFinding, error) {
	if w.done {
		return w.found, w.err
	}
	w.done = true
	for _, b := range q.Blocks {
		if !b.Translatable {
			continue
		}
		eachShown(q, b, func(at change.Ref, runs []model.Run, locale model.LocaleID) {
			if w.err != nil {
				return
			}
			checks, err := w.points.resolve(ctx, q.Document.Doc, locale)
			if err != nil {
				w.err = err
				return
			}
			found, err := jobs.WordingFindings(ctx, runs, locale, checks)
			if err != nil {
				w.err = err
				return
			}
			for _, f := range found {
				w.found = append(w.found, wordingFinding{
					at: at, family: jobs.VoiceFamily(f), finding: f, fix: w.fix(q.Document.Doc, b.Block, at, runs, f),
				})
			}
		})
	}
	return w.found, w.err
}

// fix is the operation that writes what f asks for (check.Fix), where the
// stream takes it. The words of a translation are found by their text, and
// words that stand there twice name no place.
func (w *wordingChecks) fix(doc string, b *model.Block, at change.Ref, runs []model.Run, f check.Finding) *change.Op {
	at.Doc = doc
	rev := check.SourceRevision(b, w.src.proj.DefaultSourceLanguage)
	if !at.Edition.IsZero() {
		if strings.Count(model.RunsText(runs), f.OriginalText) != 1 {
			return nil
		}
		rev = model.EditionRevision(b, at.Edition)
	}
	op := check.Fix(f, runs, at, rev)
	if op == nil || at.Edition.IsZero() && w.src.owner != nil {
		return nil
	}
	return op
}

// marks are the findings of one family as marks.
func (w *wordingChecks) marks(ctx context.Context, q passage.MarkQuery, family string) ([]passage.Mark, error) {
	found, err := w.findings(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []passage.Mark
	for _, f := range found {
		if f.family == family {
			d := check.DiagnosticFrom(f.finding, family, check.Location{})
			d.Fix = f.fix
			out = append(out, check.PassageMarks(f.at, []check.Diagnostic{d})...)
		}
	}
	return out, nil
}

// The families of a wording finding, as `kapi check` names them.
const (
	familyTerms = "terms"
	familyVoice = "voice"
)

// termMarker marks the terms: those the source uses, with how the translation
// renders each, and the words a rule says to avoid.
type termMarker struct{ wording *wordingChecks }

func (*termMarker) Kinds() []passage.MarkKind { return []passage.MarkKind{passage.MarkTerm} }

func (m *termMarker) Marks(ctx context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	out, err := m.wording.marks(ctx, q, familyTerms)
	if err != nil {
		return nil, err
	}
	if q.Edition.IsZero() {
		used, err := m.used(ctx, q)
		return append(out, used...), err
	}
	gate, err := m.wording.gate(ctx, q.Edition.Locale)
	if err != nil {
		return nil, err
	}
	cfg := gate.termCheckConfig(q.Edition.Locale)
	if cfg == nil {
		return out, nil
	}
	for _, b := range q.Blocks {
		if !b.Translatable {
			continue
		}
		e, _ := b.Edition(q.Edition)
		out = append(out, passage.TermMarks(change.BlockKey(b.Block), q.Edition, len(e.Runs) > 0,
			coretools.TermCheckOverlays(cfg, b.SourceRuns(), e.Runs))...)
	}
	return out, nil
}

// used marks where the document's own edition uses a term the project keeps
// and may use.
func (m *termMarker) used(ctx context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	locale := model.LocaleID(q.Document.Language)
	checks, err := m.wording.points.resolve(ctx, q.Document.Doc, locale)
	if err != nil || checks.Terms == nil {
		return nil, err
	}
	var out []passage.Mark
	for _, b := range q.Blocks {
		if !b.Translatable {
			continue
		}
		runs := b.SourceRuns()
		found, err := terms.Locate(ctx, terms.LocateRequest{Text: model.RunsText(runs), Runs: runs, Store: checks.Terms, Locale: locale})
		if err != nil {
			return nil, err
		}
		for _, o := range found {
			usable := o.Status == model.TermPreferred || o.Status == model.TermApproved || o.Status == model.TermAdmitted
			if o.Competitor || !usable {
				continue
			}
			mk := passage.Mark{
				Kind: passage.MarkTerm, ID: cmp.Or(o.ConceptID, o.Term), State: string(passage.TermUsed), Title: o.Term,
				Ref: passage.Address{Ref: change.Ref{Block: change.BlockKey(b.Block)}},
			}
			if !o.Spelled {
				mk.Span = &o.Anchor
			}
			out = append(out, mk)
		}
	}
	return out, nil
}

// findingMarker marks what the standard checks find: placeholders, protected
// words and length.
type findingMarker struct{ wording *wordingChecks }

func (*findingMarker) Kinds() []passage.MarkKind { return []passage.MarkKind{passage.MarkFinding} }

func (m *findingMarker) Marks(ctx context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	var out []passage.Mark
	for _, b := range q.Blocks {
		if !b.Translatable {
			continue
		}
		var failed error
		eachShown(q, b, func(at change.Ref, _ []model.Run, locale model.LocaleID) {
			if failed != nil {
				return
			}
			checks, err := m.wording.points.resolve(ctx, q.Document.Doc, locale)
			if err != nil {
				failed = err
				return
			}
			found, err := jobs.StandardFindings(ctx, b.Block, checks)
			if err != nil {
				failed = err
				return
			}
			for _, f := range found {
				about := at
				if !f.Position.IsZero() {
					// A checker places a finding over the source's runs.
					about.Edition = model.EditionKey{}
				}
				out = append(out, check.PassageMarks(about, []check.Diagnostic{check.DiagnosticFrom(f, "", check.Location{})})...)
			}
		})
		if failed != nil {
			return nil, failed
		}
	}
	return out, nil
}

// voiceMarker marks what the voice's rules find in the wording, and a
// translation that scores under the voice's bar.
type voiceMarker struct{ wording *wordingChecks }

func (*voiceMarker) Kinds() []passage.MarkKind { return []passage.MarkKind{passage.MarkVoice} }

func (m *voiceMarker) Marks(ctx context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	locale := q.Edition.Locale
	if q.Edition.IsZero() {
		locale = model.LocaleID(q.Document.Language)
	}
	checks, err := m.wording.points.resolve(ctx, q.Document.Doc, locale)
	if err != nil {
		return nil, err
	}
	if checks.VoiceUnresolved != "" {
		return nil, errors.New(checks.VoiceUnresolved)
	}
	out, err := m.wording.marks(ctx, q, familyVoice)
	if err != nil {
		return nil, err
	}
	below, err := m.belowBar(ctx, q)
	return append(out, below...), err
}

// belowBar marks each translation whose present words score under the bar of
// the voice in force, which is what keeps it from being approved in bulk.
func (m *voiceMarker) belowBar(ctx context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	loc := q.Edition.Locale
	if q.Edition.IsZero() || q.Edition.Canonical() != model.Variant(loc).Canonical() {
		return nil, nil
	}
	gate, err := m.wording.gate(ctx, loc)
	if err != nil {
		return nil, err
	}
	var out []passage.Mark
	for _, b := range q.Blocks {
		if !b.Translatable {
			continue
		}
		score, bar := gate.voiceShown(b.Block, q.Document.Doc, loc)
		if score == nil || *score >= *bar {
			continue
		}
		out = append(out, passage.Mark{
			Kind: passage.MarkVoice, ID: "voice.score", Fails: true,
			Ref:   passage.Address{Ref: change.Ref{Block: change.BlockKey(b.Block), Edition: q.Edition}},
			Title: "The voice score is " + strconv.Itoa(*score) + ", and the voice asks for " + strconv.Itoa(*bar),
		})
	}
	return out, nil
}

// decisionMarker marks the decisions on record for the editions shown.
type decisionMarker struct {
	src   *streamPassages
	names *actorNames
}

func (*decisionMarker) Kinds() []passage.MarkKind { return []passage.MarkKind{passage.MarkDecision} }

func (m *decisionMarker) Marks(ctx context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	if m.src.decided != nil {
		return nil, m.src.decided
	}
	var out []passage.Mark
	for _, b := range q.Blocks {
		sb := m.src.rows[b.ID]
		if sb == nil {
			continue
		}
		add := func(k model.EditionKey, variant string) {
			d, ok := m.src.decisions[decisionOn{sb.SourceID, variant}]
			if !ok || !k.IsZero() && d.Revision == "" && d.ReviewState != venue.ReviewStateRejected {
				return // no decision, or one on no known translation
			}
			title := decisionTitle(d, !k.IsZero() && !m.src.marks.inForce(d, sb, k))
			if title == "" {
				return
			}
			at := change.Ref{Doc: q.Document.Doc, Block: change.BlockKey(b.Block), Edition: k}
			said := venue.SplitNote(d)
			if note := firstLine(said.Note); note != "" {
				title += ": " + note
			}
			out = append(out, passage.Mark{
				Kind: passage.MarkDecision, ID: at.String(), Ref: passage.Address{Ref: at},
				State: cmp.Or(d.ReviewState, d.Status), Title: title, Reasons: d.Reasons,
				By: m.names.of(ctx, d.DecidedBy), At: d.DecidedAt,
			})
		}
		add(model.EditionKey{}, string(m.src.proj.DefaultSourceLanguage))
		if !q.Edition.IsZero() {
			add(q.Edition, bstore.VariantKeyText(q.Edition))
		}
	}
	return out, nil
}

// decisionTitle is a decision in a word or two; moved says that the text has
// another wording by now. It is empty for a record that decides nothing on the
// text: what a push leaves of a verdict that was refused, which names no time,
// and a decision that was taken back before the text was rewritten.
func decisionTitle(d venue.UnitDecision, moved bool) string {
	var title string
	switch {
	case d.ReviewState == venue.ReviewStateRejected:
		title = "Rejected"
	case d.CarriesVerdict():
		title = "Approved"
	case d.DecidedAt != "" && !moved:
		return "Decision taken back"
	default:
		return ""
	}
	if moved {
		title += ", in another wording"
	}
	return title
}

// changeMarker marks the latest recorded change of each block's shown edition.
type changeMarker struct {
	src   *streamPassages
	names *actorNames
}

func (*changeMarker) Kinds() []passage.MarkKind { return []passage.MarkKind{passage.MarkChange} }

func (m *changeMarker) Marks(ctx context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	reader, ok := m.src.s.ContentStore.(store.BlockRecordsReader)
	if !ok {
		return nil, errors.New("the content store reads no changes of a set of blocks")
	}
	ids := make([]string, 0, len(q.Blocks))
	for _, b := range q.Blocks {
		ids = append(ids, b.ID)
	}
	latest, err := reader.LatestContentChanges(ctx, m.src.proj.ID, m.src.stream, ids, bstore.VariantKeyText(q.Edition))
	if err != nil {
		return nil, err
	}
	var out []passage.Mark
	for _, b := range q.Blocks {
		e, ok := latest[b.ID]
		if !ok {
			continue
		}
		title := map[string]string{
			bstore.HistoryTargetAdded: "Written", bstore.HistoryTargetModified: "Rewritten", bstore.HistoryTargetRemoved: "Removed",
		}[e.ChangeType]
		// target_modified leaves the state modified.
		_, state, _ := strings.Cut(e.ChangeType, "_")
		if reason := firstLine(e.EditReason); reason != "" {
			title += ": " + reason
		}
		out = append(out, passage.Mark{
			Kind: passage.MarkChange, ID: strconv.FormatInt(e.Seq, 10), State: state, Title: title,
			Ref: passage.Address{Ref: change.Ref{Block: change.BlockKey(b.Block), Edition: q.Edition}},
			By:  m.names.of(ctx, e.Author), At: e.Timestamp.UTC().Format(timeLayout),
		})
	}
	return out, nil
}

// proposalMarker marks the changes of the source somebody proposed and nobody
// has decided.
type proposalMarker struct {
	src   *streamPassages
	names *actorNames
}

func (*proposalMarker) Kinds() []passage.MarkKind { return []passage.MarkKind{passage.MarkProposal} }

func (m *proposalMarker) Marks(ctx context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	keys := make(map[string]string, len(q.Blocks))
	ids := make([]string, 0, len(q.Blocks))
	for _, b := range q.Blocks {
		keys[b.ID] = change.BlockKey(b.Block)
		ids = append(ids, b.ID)
	}
	open, err := m.src.s.SourceProposalStore.ListOpenOn(ctx, m.src.proj.ID, m.src.stream, ids)
	if err != nil {
		return nil, err
	}
	out := make([]passage.Mark, 0, len(open))
	for _, p := range open {
		mk := passage.Mark{
			Kind: passage.MarkProposal, ID: p.ID, Ref: passage.Address{Ref: change.Ref{Block: keys[p.BlockID]}},
			State: string(p.Status), By: m.names.of(ctx, p.FinderUser), At: p.CreatedAt.UTC().Format(timeLayout),
		}
		switch p.Kind {
		case bstore.SourceProposalApprove:
			mk.Title = "Approve this wording"
		case bstore.SourceProposalMarkDNT:
			mk.Title = "Keep these words in every language"
		default:
			mk.Title = "Change this wording"
		}
		if why := firstLine(p.Rationale); why != "" {
			mk.Title += ": " + why
		}
		if p.ProposedSource != p.OriginalSource {
			mk.Suggestion = proposedWords(&p)
		}
		out = append(out, mk)
	}
	return out, nil
}

// noteMarker marks the notes on a block, which are about its own edition.
type noteMarker struct{ names *actorNames }

func (*noteMarker) Kinds() []passage.MarkKind { return []passage.MarkKind{passage.MarkNote} }

func (m *noteMarker) Marks(ctx context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	var out []passage.Mark
	for _, b := range q.Blocks {
		for _, n := range m.names.notes(ctx, b.Block) {
			out = append(out, passage.Mark{
				Kind: passage.MarkNote, ID: n.ID, Ref: passage.Address{Ref: change.Ref{Block: change.BlockKey(b.Block)}},
				Title: firstLine(n.Text), By: n.Author, At: n.CreatedAt,
			})
		}
	}
	return out, nil
}

// timeLayout is how a mark writes a time.
const timeLayout = "2006-01-02T15:04:05Z07:00"

// firstLine is the first line of s that says something.
func firstLine(s string) string {
	for line := range strings.Lines(s) {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// actorNames names who acted, as the records of an answer say it: a user id, an
// email address or the identity of a tool. Each is resolved once.
type actorNames struct {
	s           *Server
	workspaceID string

	member func(userID string) string
	names  map[string]string
}

// of is the name to show for actor. A tool names itself. A person goes by the
// name of their account when they are a member of the workspace, and is left
// out when not: a recorded email address reaches nobody. On a server without
// accounts anything but an address stands as recorded.
func (n *actorNames) of(ctx context.Context, actor string) string {
	if actor == "" || strings.HasPrefix(actor, "ai/") || platauth.IsMachineIdentity(actor) {
		return actor
	}
	if n.s.AuthStore == nil && !strings.Contains(actor, "@") {
		return actor
	}
	name, ok := n.names[actor]
	if !ok {
		if n.names == nil {
			n.names, n.member = map[string]string{}, n.s.feedMemberNames(ctx, n.workspaceID)
		}
		name = n.member(n.s.userIDForDecider(ctx, actor))
		n.names[actor] = name
	}
	return name
}
