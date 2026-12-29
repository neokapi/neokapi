package host

import (
	"context"
	"slices"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/firstseen"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/memory"
)

// Translations made by hand.
//
// A translation that somebody wrote outside kapi can have no write and no
// decision on record. A run that reads it stores its first record: the original
// that was beside it (core/firstseen). When the original changes later and the
// translation does not, the block waits for a person, and no run writes over the
// translation (reviewedDocument.leftForPerson).
//
// A first record is only a fact about what a run read. It does not show that
// somebody compared the two texts, so a translation with a changed original keeps
// its place in the coverage, and no gate fails for it.
//
// A file can also hold a block's original in the place of a translation. A run
// writes it there for a block it has no translation for, and a file from before
// kapi can have one. It is no translation, also after the original of the block
// changed, so a run that can translate the block does. Its first record shows the
// original it is a copy of.

// firstPairs lists the first records of a document in one language, by the
// translation.
func (w *loopWrites) firstPairs(doc, edition string) map[string][]firstseen.Pair {
	if w == nil {
		return nil
	}
	w.open()
	w.mu.Lock()
	defer w.mu.Unlock()
	key := firstseen.Key{Doc: doc, Edition: edition}
	if _, read := w.pairs[key]; !read {
		var pairs []firstseen.Pair
		if w.first != nil {
			var err error
			pairs, err = w.first.Pairs(w.ctx, key)
			w.note(err)
		}
		w.pairs[key] = byTranslation(pairs)
	}
	return w.pairs[key]
}

func byTranslation(pairs []firstseen.Pair) map[string][]firstseen.Pair {
	out := make(map[string][]firstseen.Pair, len(pairs))
	for _, p := range pairs {
		out[p.Translation] = append(out[p.Translation], p)
	}
	return out
}

// putFirstPairs gives the first records that a reading found, before they are
// stored.
func (w *loopWrites) putFirstPairs(doc, edition string, pairs []firstseen.Pair) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pairs[firstseen.Key{Doc: doc, Edition: edition}] = byTranslation(pairs)
}

// firstReading is what the store has of the last reading of a file.
func (w *loopWrites) firstReading(doc, edition string) firstseen.Reading {
	if w == nil {
		return firstseen.Reading{}
	}
	w.open()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.readings == nil {
		w.readings = map[firstseen.Key]firstseen.Reading{}
		if w.first != nil {
			readings, err := w.first.Readings(w.ctx)
			w.note(err)
			if err == nil {
				w.readings = readings
			}
		}
	}
	return w.readings[firstseen.Key{Doc: doc, Edition: edition}]
}

// originalsChanged reports whether u can have a translation that somebody wrote
// outside kapi for an original that changed since. It is false for a file whose
// first records have the originals it has now.
func (w *loopWrites) originalsChanged(u VerifyUnit, scope string) bool {
	last := w.firstReading(scope, localeEdition(u.Locale))
	if !last.Holds {
		return false
	}
	if last.Changed > 0 {
		return true
	}
	digest, ok, err := recordDigest(recordUnit{
		root: u.ProjectRoot, sourcePath: u.SourcePath, sourceRel: relSlash(u.ProjectRoot, u.SourcePath),
		targetPath: u.TargetPath, targetRel: relSlash(u.ProjectRoot, u.TargetPath),
	})
	return err != nil || !ok || digest != last.Digest
}

// firstSource is the hash of the original that was beside the block's translation
// when a run first read it, where nothing else is on record for the translation.
func (d *reviewedDocument) firstSource(b *model.Block) (string, bool) {
	if d.guessed[b] {
		return "", false
	}
	if d.firsts == nil {
		d.matchFirsts()
	}
	source, ok := d.firsts[blockKey(b)]
	return source, ok
}

// matchFirsts finds the first record of each block, by its translation and its
// name. A block that is named by its place can have another name now, or the name
// of another block. The one with the original of the record is then the same block.
// What is left of the records of a translation belongs to the blocks that are left,
// where the numbers agree, unless another block of the document has the original.
func (d *reviewedDocument) matchFirsts() {
	d.firsts = map[string]string{}
	placed := func(unit string) bool { return d.index.loop.takesNames(d.scope, unit) }
	matched := map[string]int{}
	match := func(t heldText, p firstseen.Pair) {
		d.firsts[t.unit] = p.Source
		matched[p.Source]++
	}
	type rest struct {
		pairs []firstseen.Pair
		texts []heldText
	}
	var left []rest
	for rev, pairs := range d.index.loop.firstPairs(d.scope, localeEdition(d.locale)) {
		r := rest{pairs: slices.Clone(pairs)}
		for _, t := range d.texts().byRev[rev] {
			i := slices.IndexFunc(r.pairs, func(p firstseen.Pair) bool { return p.Block == t.unit })
			switch {
			case i >= 0 && (r.pairs[i].Source == t.read.ContentHash || !placed(t.unit)):
				match(t, r.pairs[i])
				r.pairs = slices.Delete(r.pairs, i, i+1)
			case placed(t.unit):
				r.texts = append(r.texts, t)
			}
		}
		r.texts = slices.DeleteFunc(r.texts, func(t heldText) bool {
			i := slices.IndexFunc(r.pairs, func(p firstseen.Pair) bool { return p.Source == t.read.ContentHash })
			if i >= 0 {
				match(t, r.pairs[i])
				r.pairs = slices.Delete(r.pairs, i, i+1)
			}
			return i >= 0
		})
		if len(r.pairs) > 0 && len(r.texts) > 0 {
			left = append(left, r)
		}
	}
	for _, r := range left {
		pairs := slices.DeleteFunc(r.pairs, func(p firstseen.Pair) bool { return d.withOriginal(p.Source) > matched[p.Source] })
		texts := slices.DeleteFunc(r.texts, func(t heldText) bool {
			row, written := d.writeOf(t.unit, t.read)
			return written && !FoundByFlow(row)
		})
		if len(texts) != len(pairs) {
			continue
		}
		for _, t := range texts {
			i := slices.IndexFunc(pairs, func(p firstseen.Pair) bool { return p.Block == t.unit })
			if i < 0 && len(pairs) == 1 {
				i = 0
			}
			if i >= 0 {
				d.firsts[t.unit] = pairs[i].Source
			}
		}
	}
}

// besideFirst is the hash of the original that was beside a translation that
// somebody made outside kapi. It is the one of the first record, or the one that a
// run had when it came to the same translation. A recycled translation shows
// nothing new about the pair, because the content memory can have it from this
// file. It is false for a translation that kapi wrote, or that has nothing on
// record.
func (d *reviewedDocument) besideFirst(b *model.Block) (string, bool) {
	source, first := d.firstSource(b)
	row, written := d.write(b)
	switch {
	case !written:
		return source, first
	case !FoundByFlow(row) || row.After != d.reading(b).Revision:
		return "", false
	case first && row.Producer.Kind == model.OriginMemory:
		return source, true
	case !first:
		if _, recorded := d.somebodyWrote(b); recorded {
			return "", false
		}
	}
	return row.ContentHash, row.ContentHash != ""
}

// madeByHand is the record that a translation made outside kapi stands for, where
// its original has changed (besideFirst). A copy of the original is no translation.
func (d *reviewedDocument) madeByHand(b *model.Block) (reviewedEntry, bool) {
	read := d.reading(b)
	source, ok := d.besideFirst(b)
	if !ok || source == read.ContentHash || d.copiesOriginal(b) {
		return reviewedEntry{}, false
	}
	e := writtenEntry(history.Row{ContentHash: source, After: read.Revision})
	e.byHand = true
	return e, true
}

// foundInFile reports whether somebody made the block's translation outside kapi
// for the original it has now: that original was beside it when kapi first read
// it, or nothing is on record for the translation yet.
func (d *reviewedDocument) foundInFile(b *model.Block) bool {
	read := d.reading(b)
	if d.guessed[b] || !model.RunsHaveContent(b.TargetRuns(model.LocaleID(d.locale))) || d.copiesOriginal(b) || d.owed(b) {
		return false
	}
	if source, ok := d.besideFirst(b); ok {
		return source == read.ContentHash
	}
	_, written := d.write(b)
	return !written
}

// copiesOriginal reports whether the block's translation is a copy of its
// original: of the one it has now, or of the one that was beside the translation
// first (besideFirst). A variety of the source language keeps most texts, so
// there a copy of an earlier original is a translation of it.
func (d *reviewedDocument) copiesOriginal(b *model.Block) bool {
	text := d.translationHash(b)
	if text == d.reading(b).ContentHash {
		return true
	}
	source, ok := d.besideFirst(b)
	return ok && source == text && !sameBaseLanguage(d.index.source, model.LocaleID(d.locale))
}

// translationHash is the hash that an original with the words of the block's
// translation has.
func (d *reviewedDocument) translationHash(b *model.Block) string {
	return state.SourceHash(b.TargetText(model.LocaleID(d.locale)))
}

// firstRecords lists the first records that the document has now, and how many of
// them have another original than the document. A block that had one with this
// translation keeps it. Any other one gets the original it has, or the one that
// earlier returns: the original it had at the last run. A block gets none where a
// write or a decision is on record for its translation, where it has no
// translation, and where only its place shows which translation it has.
func (d *reviewedDocument) firstRecords(earlier func(*model.Block) (string, error)) (pairs []firstseen.Pair, changed int, err error) {
	loc := model.LocaleID(d.locale)
	for _, b := range d.blocks {
		read := d.reading(b)
		if d.guessed[b] || !model.RunsHaveContent(b.TargetRuns(loc)) {
			continue
		}
		source, known := d.besideFirst(b)
		if _, written := d.write(b); written && !known {
			continue
		}
		if !known {
			if e, decided := d.decision(b); decided && !e.approvesUnknown() && e.blessesTarget(read) {
				continue
			}
			if source, err = earlier(b); err != nil {
				return nil, 0, err
			}
			if source == "" || (source != d.translationHash(b) && !d.ownOriginal(b, source)) {
				source = read.ContentHash
			}
		}
		if source != read.ContentHash {
			changed++
		}
		pairs = append(pairs, firstseen.Pair{Block: blockKey(b), Source: source, Translation: read.Revision})
	}
	return pairs, changed, nil
}

// ownOriginal reports whether an earlier original under the name of b was the
// original of b. A block that is named by its place can have the name of another
// block now.
func (d *reviewedDocument) ownOriginal(b *model.Block, source string) bool {
	return !d.index.loop.takesNames(d.scope, blockKey(b)) ||
		(len(d.texts().byRev[d.reading(b).Revision]) == 1 && d.withOriginal(source) == 0)
}

// firstReader finds the first records in the files that a run reads.
type firstReader struct {
	store *firstseen.Store
	last  map[firstseen.Key]firstseen.Reading
	files []firstseen.File
}

// newFirstReader reads what the store has of the files. A plan of a project
// without a store has none.
func newFirstReader(ctx context.Context, db *projectdb.DB) (*firstReader, error) {
	f := &firstReader{last: map[firstseen.Key]firstseen.Reading{}}
	if db == nil || db.FirstSeen() == nil {
		return f, nil
	}
	f.store = db.FirstSeen()
	var err error
	f.last, err = f.store.Readings(ctx)
	return f, err
}

// key names the file of u.
func (u recordUnit) key() firstseen.Key {
	return firstseen.Key{Doc: u.scope, Edition: localeEdition(string(u.locale))}
}

// owes reports whether the file of u changed since its first records were read. An
// older kapi reads a file without them.
func (f *firstReader) owes(u recordUnit, digest string) bool {
	last, read := f.last[u.key()]
	return !read || last.Digest != digest
}

// read takes the first records of the file of u from the document it holds. A
// reader of doc has them from then on.
func (f *firstReader) read(u recordUnit, digest string, doc *reviewedDocument, prior *priorSourceIndex, corpus *memoryAnswers) error {
	pairs, changed, err := doc.firstRecords(func(b *model.Block) (string, error) {
		runs, ok := prior.runsForUnit(u.sourceRel, b.ID)
		if !ok {
			return "", nil
		}
		source := state.SourceHash(model.RunsText(runs))
		switch source {
		case doc.reading(b).ContentHash:
			return "", nil
		case doc.translationHash(b):
			return source, nil
		}
		held, err := corpus.answers(runs, u.locale, b.TargetRuns(u.locale))
		if err != nil || !held {
			return "", err
		}
		return source, nil
	})
	if err != nil {
		return err
	}
	key := u.key()
	f.files = append(f.files, firstseen.File{Doc: key.Doc, Edition: key.Edition, Digest: digest, Changed: changed, Pairs: pairs})
	doc.index.loop.putFirstPairs(key.Doc, key.Edition, pairs)
	doc.firsts = nil
	return nil
}

// firstRecords reads the first records for a run that takes no translation into
// the content memory (`kapi run`). `kapi up` has them from readCommittedRecord.
type firstRecords struct {
	*firstReader
	prior  *priorSourceIndex
	corpus *memoryAnswers
}

// firstRecordsOf reads the first records of the file of u, where the file changed
// since they were read. It has to come before the run extracts the source, because
// the store has the original of the last run until then.
func (x *reviewFeedbackIndex) firstRecordsOf(ctx context.Context, u VerifyUnit, scope string, doc *reviewedDocument) error {
	if x.first == nil {
		db, err := x.a.openExistingProjectDB(ctx, x.root)
		if err != nil {
			return err
		}
		reader, err := newFirstReader(ctx, db)
		if err != nil {
			return err
		}
		x.first = &firstRecords{firstReader: reader, corpus: &memoryAnswers{ctx: ctx, source: x.sourceLocale, cache: map[string][]memory.Entry{}}}
		var blocks blockstore.Store
		if db != nil {
			blocks = x.a.projectBlocksAutocommit(db)
			if tm := db.Memory(); tm != nil {
				x.first.corpus.tm = tm
			}
		}
		x.first.prior = newPriorSourceIndex(ctx, blocks, x.sourceLocale)
	}
	file := recordUnit{
		root: u.ProjectRoot, scope: scope, locale: model.LocaleID(u.Locale),
		sourcePath: u.SourcePath, sourceRel: relSlash(u.ProjectRoot, u.SourcePath),
		targetPath: u.TargetPath, targetRel: relSlash(u.ProjectRoot, u.TargetPath),
	}
	digest, ok, err := recordDigest(file)
	if err != nil || !ok || !x.first.owes(file, digest) {
		return err
	}
	return x.first.read(file, digest, doc, x.first.prior, x.first.corpus)
}

// save stores what was read, unless the run writes nothing.
func (f *firstRecords) save(ctx context.Context, writes bool) error {
	if f == nil || f.store == nil || !writes {
		return nil
	}
	files := f.files
	f.files = nil
	return f.store.Put(ctx, files)
}
