package jobs

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// sourceMerge is what one push does to the sources that changed on the server
// since their files last pushed them.
//
// The stream records the version each block's file held in the last push
// (store.PushedVersion): the base. The base is what the FILE held, never what
// the server holds, or a file that is merely behind would read as an edited
// one. A push is settled from the file's source, the stored one and the base:
//
//	the file sends      the stream stores   the source afterwards
//	the stored text     anything            the stored text, now the base too
//	anything            the base            the file's text, now the base too
//	the base            another text        the stored text
//	another text        another text        the stored text, and a conflict
//
// A producer that names the stored version as the one it edited (a block's
// expected hash) states its own base, so its text lands. The block's name,
// type, properties and place always follow the file.
type sourceMerge struct {
	// source is the language the revisions are taken under.
	source model.LocaleID
	// stored are the stream's blocks of the staged items, by row id.
	stored map[string]*model.Block

	// records is what each block's file holds after this push. fresh are the
	// pushed blocks the stream held no row of, recorded once they have one.
	records []store.PushedVersion
	fresh   []*model.Block
	// conflicts are the clashes this push leaves open, and ended the blocks
	// whose open conflict it closes.
	conflicts []store.PushConflict
	ended     []string
	// keep names, by item, the blocks the prune leaves although the declared
	// tree no longer lists them.
	keep map[string][]string
	// texts are the two source texts of each block whose stored source stays,
	// by the unit the push names it by.
	texts map[unitRef]textPair
	// replaced are the words of each pushed translation the stream's own
	// stands in for, and of that one.
	replaced map[unitVariantRef]textPair

	// kept and open are the report: the blocks whose source stayed the
	// server's, and those with an open conflict, by row id.
	kept []venue.MergedUnit
	open []openConflict
}

// textPair is the revision of a text in the file and in the stream.
type textPair struct{ file, stored string }

// openConflict is one block with an open conflict, for the report. id is empty
// for one this push opens.
type openConflict struct {
	block string
	unit  venue.ConflictUnit
}

// sentSource is one block of a staged group whose item the stream holds a row
// of it in.
type sentSource struct {
	item     string
	block    *model.Block
	held     *store.HeldSource
	revision string
	// named is set when the producer named the stored version as the one it
	// edited (checkExpectedHashes has compared the two).
	named bool
}

// mergeSources settles which source each block of the push keeps. A block
// whose stored source stays has it put into the staged block, so everything
// that judges and writes the push afterwards sees the source the stream will
// hold. rows are the stored rows of each staged item (checkStoredRows).
//
// It reads the stream once whatever the number of blocks, and only the rows
// that may need a decision: a row that is neither sent nor returned by
// HeldSources holds what its file last pushed, and stays or is pruned as it
// is. The history and the settled conflicts of the blocks that need them take
// one statement each.
func mergeSources(
	ctx context.Context,
	tx store.PushApplier,
	projectID, stream string,
	source model.LocaleID,
	staged []stagedGroup,
	rows map[string][]*venue.StoredBlock,
	declared venue.Tree,
) (*sourceMerge, error) {
	m := &sourceMerge{source: source, stored: map[string]*model.Block{}, keep: map[string][]string{}, texts: map[unitRef]textPair{}, replaced: map[unitVariantRef]textPair{}}
	items := changedItems(staged, declared, nil, nil)
	if len(items) == 0 {
		return m, nil
	}
	for item, list := range rows {
		if item == "" {
			continue
		}
		for _, row := range list {
			m.stored[row.ID] = row.Block
		}
	}
	list, err := tx.HeldSources(ctx, projectID, stream, items, sentRows(staged, rows))
	if err != nil {
		return nil, err
	}
	held := indexHeld(list)

	sent := m.sentSources(staged, held)
	dropped := droppedSources(declared, held)

	// A block with no base was stored before the server kept one. The history
	// tells whether a person changed it since; if not, the stored text is what
	// a push left, and so the base.
	var unknown []string
	for _, s := range sent {
		if s.held.Pushed == nil && s.revision != s.held.SourceRevision && !s.named {
			unknown = append(unknown, s.held.ID)
		}
	}
	for _, h := range dropped {
		if h.Pushed == nil {
			unknown = append(unknown, h.ID)
		}
	}
	edited, err := tx.EditedOnServer(ctx, projectID, stream, unknown)
	if err != nil {
		return nil, err
	}
	for _, id := range unknown {
		if h := held.byID[id]; !edited[id] {
			base := h.Stored()
			h.Pushed = &base
		}
	}

	var clashes []sentSource
	for _, s := range sent {
		switch {
		case s.revision == s.held.SourceRevision || s.named:
			m.agree(s.held)
		case s.held.Pushed != nil && s.revision == s.held.Pushed.SourceRevision:
			if err := m.stay(s); err != nil {
				return nil, err
			}
			m.behind(s.held, *s.held.Pushed)
		case landsOver(s.held):
			m.agree(s.held)
		default:
			clashes = append(clashes, s)
		}
	}
	if err := m.settleClashes(ctx, tx, projectID, stream, clashes); err != nil {
		return nil, err
	}
	m.unsent(declared, held, sent)
	m.dropped(dropped)
	return m, nil
}

// sentRows are the ids of the stored rows the staged blocks may be written to,
// by either of the two names sentSources finds a row by. A row left out here
// would be read as a block the stream does not hold.
func sentRows(staged []stagedGroup, rows map[string][]*venue.StoredBlock) []string {
	named := map[unitRef]bool{}
	for _, g := range staged {
		for _, b := range g.Blocks {
			named[unitRef{item: g.ItemName, unit: b.ID}] = true
			named[unitRef{item: g.ItemName, unit: convergence.BlockKey(b)}] = true
		}
	}
	var out []string
	for item, list := range rows {
		for _, row := range list {
			if item != "" && (named[unitRef{item: item, unit: row.ID}] || named[unitRef{item: item, unit: row.SourceID}]) {
				out = append(out, row.ID)
			}
		}
	}
	return out
}

// heldSources is what the stream holds of the push's items that may need a
// decision (store.PushMergeStore.HeldSources), by item and key and by row id.
type heldSources struct {
	byKey map[unitRef]*store.HeldSource
	byID  map[string]*store.HeldSource
	all   []*store.HeldSource
}

func indexHeld(list []store.HeldSource) heldSources {
	out := heldSources{byKey: map[unitRef]*store.HeldSource{}, byID: map[string]*store.HeldSource{}}
	for i := range list {
		h := &list[i]
		out.byKey[unitRef{item: h.ItemName, unit: h.Key()}] = h
		out.byID[h.ID] = h
		out.all = append(out.all, h)
	}
	return out
}

// sentSources pairs each staged block of an item with the row it is written
// to, found as the store finds it: by the row's id, then by its key. A block
// of no item comes from an editor and from no file, so it is written as it is
// and says nothing about what a file holds.
func (m *sourceMerge) sentSources(staged []stagedGroup, held heldSources) []sentSource {
	var out []sentSource
	for _, g := range staged {
		if g.ItemName == "" {
			continue
		}
		namedID, namedKey := map[string]bool{}, map[string]bool{}
		for _, e := range g.expected {
			namedID[e.rowID], namedKey[e.key] = true, e.key != ""
		}
		for _, b := range g.Blocks {
			h := held.byID[b.ID]
			if h == nil || h.ItemName != g.ItemName {
				h = held.byKey[unitRef{item: g.ItemName, unit: convergence.BlockKey(b)}]
			}
			if h == nil {
				m.fresh = append(m.fresh, b)
				continue
			}
			out = append(out, sentSource{
				item: g.ItemName, block: b, held: h, revision: venue.SourceRevision(b, m.source),
				named: namedID[h.ID] || namedKey[h.Key()],
			})
		}
	}
	return out
}

// droppedSources are the held rows of the declared items the declared tree does
// not list: what the prune would remove. A row HeldSources leaves out is not
// among them, and needs no answer: it holds what its file last pushed, so the
// prune removes it (landsOver).
func droppedSources(declared venue.Tree, held heldSources) []*store.HeldSource {
	keys := map[unitRef]bool{}
	for item, ti := range declared {
		for _, k := range ti.Keys {
			keys[unitRef{item: item, unit: k}] = true
		}
	}
	var out []*store.HeldSource
	for _, h := range held.all {
		if _, read := declared[h.ItemName]; read && !keys[unitRef{item: h.ItemName, unit: h.Key()}] {
			out = append(out, h)
		}
	}
	return out
}

// landsOver reports whether the stored source may be replaced: it is the text
// a push left, or, on an overlay, the text it copied from the stream below. A
// correction made there meets the change when the change itself is pushed.
func landsOver(h *store.HeldSource) bool {
	return (h.Pushed != nil && h.SourceRevision == h.Pushed.SourceRevision) ||
		(h.ParentRevision != "" && h.SourceRevision == h.ParentRevision)
}

// agree records that the file and the stream hold one source once the push has
// landed.
func (m *sourceMerge) agree(h *store.HeldSource) {
	m.records = append(m.records, store.PushedVersion{BlockID: h.ID, Stored: true})
	m.end(h)
}

// behind records that the file holds base while the stream keeps a source of
// its own.
func (m *sourceMerge) behind(h *store.HeldSource, base store.BlockVersion) {
	m.records = append(m.records, store.PushedVersion{
		BlockID: h.ID, ContentHash: base.ContentHash, SourceRevision: base.SourceRevision,
	})
	m.kept = append(m.kept, venue.MergedUnit{Item: h.ItemName, Unit: h.Key()})
	m.end(h)
}

// end closes the block's open conflict, if it has one.
func (m *sourceMerge) end(h *store.HeldSource) {
	if h.Conflict != "" {
		m.ended = append(m.ended, h.ID)
	}
}

// settleClashes keeps the stored source of each block that changed on both
// sides, and opens a conflict unless a person settled the same two texts for
// the server before.
func (m *sourceMerge) settleClashes(
	ctx context.Context,
	tx store.PushApplier,
	projectID, stream string,
	clashes []sentSource,
) error {
	ids := make([]string, len(clashes))
	for i, s := range clashes {
		ids[i] = s.held.ID
	}
	answered, err := tx.AnsweredConflicts(ctx, projectID, stream, ids)
	if err != nil {
		return err
	}
	for _, s := range clashes {
		h := s.held
		file := store.BlockVersion{ContentHash: model.ComputeContentHash(s.block.SourceText()), SourceRevision: s.revision}
		pushed := s.block.SourceRuns()
		if err := m.stay(s); err != nil {
			return err
		}
		if answered[store.AnsweredConflict{BlockID: h.ID, ServerRevision: h.SourceRevision, PushedRevision: s.revision}] {
			m.behind(h, file)
			continue
		}
		m.conflicts = append(m.conflicts, store.PushConflict{
			BlockID: h.ID, Field: store.ConflictSource, ServerRevision: h.SourceRevision,
			PushedRevision: file.SourceRevision, PushedContentHash: file.ContentHash, PushedSource: pushed,
		})
		m.report(h, store.ConflictSource)
		// The base stays what it was: the file's change is not settled yet.
		if h.Pushed != nil {
			m.records = append(m.records, store.PushedVersion{
				BlockID: h.ID, ContentHash: h.Pushed.ContentHash, SourceRevision: h.Pushed.SourceRevision,
			})
		}
	}
	return nil
}

func (m *sourceMerge) report(h *store.HeldSource, field string) {
	m.open = append(m.open, openConflict{block: h.ID, unit: venue.ConflictUnit{
		MergedUnit: venue.MergedUnit{Item: h.ItemName, Unit: h.Key()}, ID: h.Conflict, Field: field,
	}})
}

// unsent settles the declared blocks the push did not send because the stream
// lists the version the file holds. The declaration carries the hash of each
// block's text, which tells the stored version from the base unless the two
// differ in an inline code alone. Such a file is read as holding the base, so
// the server's version stays and is reported as kept.
func (m *sourceMerge) unsent(declared venue.Tree, held heldSources, sent []sentSource) {
	settled := make(map[string]bool, len(sent))
	for _, s := range sent {
		settled[s.held.ID] = true
	}
	for _, item := range slices.Sorted(maps.Keys(declared)) {
		ti := declared[item]
		for i, key := range ti.Keys {
			h := held.byKey[unitRef{item: item, unit: key}]
			if h == nil || i >= len(ti.Content) || settled[h.ID] {
				continue
			}
			settled[h.ID] = true
			unchanged := h.Pushed != nil && h.SourceRevision == h.Pushed.SourceRevision
			switch file := ti.Content[i]; {
			case unchanged && !h.Gone:
				// Nobody changed it on the server.
			case h.Pushed != nil && !unchanged && file == h.Pushed.ContentHash:
				m.behind(h, *h.Pushed)
				m.texts[unitRef{item: item, unit: key}] = textPair{file: h.Pushed.SourceRevision, stored: h.SourceRevision}
			case file == h.ContentHash:
				m.agree(h)
			}
		}
	}
}

// dropped settles the rows the declared tree no longer lists. The prune
// removes one that still holds what its file last pushed. One somebody changed
// on the server stays, marked, and a person is asked once whether it goes.
func (m *sourceMerge) dropped(rows []*store.HeldSource) {
	for _, h := range rows {
		if landsOver(h) {
			continue
		}
		m.keep[h.ItemName] = append(m.keep[h.ItemName], h.Key())
		if h.Gone {
			if h.Conflict != "" {
				m.report(h, store.ConflictRemoved)
			}
			continue
		}
		record := store.PushedVersion{BlockID: h.ID, Gone: true}
		if h.Pushed != nil {
			record.ContentHash, record.SourceRevision = h.Pushed.ContentHash, h.Pushed.SourceRevision
		}
		m.records = append(m.records, record)
		m.conflicts = append(m.conflicts, store.PushConflict{
			BlockID: h.ID, Field: store.ConflictRemoved, ServerRevision: h.SourceRevision,
		})
		m.report(h, store.ConflictRemoved)
	}
}

// stay puts the stored source into the staged block: its text, its status and
// origin, and the marks that point into the text. The block's translations are
// then settled against it (stayTranslations).
func (m *sourceMerge) stay(s sentSource) error {
	stored, b := m.stored[s.held.ID], s.block
	if stored == nil {
		return fmt.Errorf("the stored row of block %s of %s was not read", s.held.ID, s.item)
	}

	source, _ := stored.Edition(model.EditionKey{})
	b.SetSourceRuns(source.Runs)
	b.SetEditionStatus(model.EditionKey{}, source.Status)
	if origin, ok := stored.SourceOrigin(); ok {
		b.SetSourceOrigin(origin)
	} else {
		b.DelAnno(model.AnnoSourceOrigin)
	}
	overlays := slices.DeleteFunc(slices.Clone(b.Overlays), func(o model.Overlay) bool { return o.OnSource() })
	for _, o := range stored.Overlays {
		if o.OnSource() {
			overlays = append(overlays, o)
		}
	}
	b.Overlays = overlays

	m.stayTranslations(s, stored)
	m.texts[unitRef{item: s.item, unit: convergence.BlockKey(b)}] = textPair{file: s.revision, stored: s.held.SourceRevision}
	return nil
}

// stayTranslations settles the pushed translations of a block whose stored
// source stays. They were made and approved beside the file's text, so none
// may read as made or approved for the stored one.
//
// The stream's own translation stands in for the pushed one when it was made
// for the stored source, when it stands approved (the store lowers an approval
// when the source moves away from it), or when it has the same words. Any
// other pushed translation lands as made for the file's text and with no
// approval, so the next run drafts it again.
func (m *sourceMerge) stayTranslations(s sentSource, stored *model.Block) {
	b, unit := s.block, convergence.BlockKey(s.block)
	sourceKey := b.EditionKeyOf(model.EditionKey{})
	for _, k := range b.EditionKeys() {
		if k == sourceKey {
			continue
		}
		pushed, _ := b.Edition(k)
		revision := model.RunsRevision(k, pushed.Runs)
		if ours, ok := stored.Edition(k); ok {
			words := model.RunsRevision(k, ours.Runs)
			approved := model.TargetStatus(ours.Status).Rank() > model.TargetStatusTranslated.Rank()
			if words == revision || approved || stored.DerivationStanding(k) == model.StandingCurrent {
				b.RemoveEdition(k)
				m.replaced[unitVariantRef{item: s.item, unit: unit, variant: variantText(k)}] = textPair{file: revision, stored: words}
				continue
			}
		}
		if pushed.Derived == nil || pushed.Derived.Rev == "" {
			b.SetDerivation(k, &model.Derivation{From: model.Variant(m.source), Rev: s.revision})
		}
		if model.TargetStatus(pushed.Status).Rank() > model.TargetStatusTranslated.Rank() {
			b.SetEditionStatus(k, model.Status(refusedRung(pushed.Runs, "")))
		}
	}
}

// settleRecords returns the decisions and edition writes that stand once each
// block's source is settled. ledger is what the stream has decided.
//
// A record of a block whose file holds another text than the stream speaks of
// the file's text, unless it names the stream's. One that names no source gets
// the file's as its basis. It is left out when it would replace a verdict on
// the stored text, and when its words are not the ones the stream keeps. A
// decision on the source itself is left out: the stream does not hold the text
// it approves.
func (m *sourceMerge) settleRecords(ledger, decisions []venue.UnitDecision, writes []venue.EditionWrite) ([]venue.UnitDecision, []venue.EditionWrite) {
	if len(m.texts) == 0 {
		return decisions, writes
	}
	onStored := map[unitVariantRef]bool{}
	for _, d := range ledger {
		text, stays := m.texts[unitRef{item: d.ItemName, unit: d.Unit}]
		if stays && d.Basis == text.stored && (d.CarriesVerdict() || d.ReviewState == venue.ReviewStateRejected) {
			onStored[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = true
		}
	}
	kept := make([]venue.UnitDecision, 0, len(decisions))
	for _, d := range decisions {
		text, stays := m.texts[unitRef{item: d.ItemName, unit: d.Unit}]
		if !stays || d.Basis == text.stored {
			kept = append(kept, d)
			continue
		}
		at := unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
		words, replaced := m.replaced[at]
		if decisionLocale(d) == string(m.source) || onStored[at] || replaced && cmp.Or(d.Revision, words.file) != words.stored {
			continue
		}
		d.Basis = cmp.Or(d.Basis, text.file)
		kept = append(kept, d)
	}
	writes = slices.DeleteFunc(slices.Clone(writes), func(w venue.EditionWrite) bool {
		_, replaced := m.replaced[unitVariantRef{item: w.ItemName, unit: w.Unit, variant: w.Variant}]
		return replaced
	})
	return kept, writes
}

// pruneKeys is the declared keys of each item with those the merge keeps.
func (m *sourceMerge) pruneKeys(declared map[string][]string) map[string][]string {
	for item, keys := range m.keep {
		declared[item] = append(declared[item], keys...)
	}
	return declared
}

// record writes what the merge settled, once the blocks are stored and pruned,
// and returns the push's report of it.
func (m *sourceMerge) record(ctx context.Context, tx store.PushApplier, projectID, stream, actor, pushID string) (*venue.PushMerges, error) {
	records := m.records
	for _, b := range m.fresh {
		records = append(records, store.PushedVersion{BlockID: b.ID, Stored: true})
	}
	if err := tx.RecordPushedVersions(ctx, projectID, stream, records); err != nil {
		return nil, err
	}
	if err := tx.EndConflicts(ctx, projectID, stream, m.ended); err != nil {
		return nil, err
	}
	opened, err := tx.OpenConflicts(ctx, projectID, stream, actor, pushID, m.conflicts)
	if err != nil {
		return nil, err
	}

	out := &venue.PushMerges{Kept: len(m.kept), Conflicts: len(m.open)}
	out.KeptUnits = m.kept[:min(len(m.kept), venue.MergedUnitLimit)]
	for _, c := range m.open[:min(len(m.open), venue.MergedUnitLimit)] {
		if id, ok := opened[c.block]; ok {
			c.unit.ID = id
		}
		out.ConflictUnits = append(out.ConflictUnits, c.unit)
	}
	if out.Empty() {
		return nil, nil
	}
	return out, nil
}

// mergeSummary is the push's run-log line about its merges, or empty.
func mergeSummary(r *venue.PushMerges) string {
	if r.Empty() {
		return ""
	}
	return fmt.Sprintf("Kept %d source text(s) changed on the server; %d conflict(s) wait for a decision", r.Kept+r.Conflicts, r.Conflicts)
}
