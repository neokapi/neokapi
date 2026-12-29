package filehome

import (
	"context"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
)

// An edition that lives in a file of its own, such as de/guide.md beside
// docs/guide.md, is read as a file in German: its blocks hold German as their
// own content. A bilingual file, such as po/de.po, holds German as the
// translation of its blocks (EditionFile.Bilingual). The file home joins each
// block to the one it translates, so an operation addresses
// {doc: docs/guide.md, block, edition: de} whichever file holds the text.

// The join pairs the blocks as the bilingual check does (reconcile.Place): by
// key, then by the address a text has in both languages, and by position only
// between files that hold the same number of blocks. In a file whose keys sit
// under a root named for its language, such as a Rails catalog, the keys pair
// below that root.

// joinedEdition is one edition joined from its own file.
type joinedEdition struct {
	key  model.EditionKey
	file EditionFile
	src  source
	// exists says the edition's file is there.
	exists bool
	// blocks are the edition file's blocks, in order.
	blocks []*model.Block
	// match maps the index of a document block to the index of the edition
	// file's block that holds its edition.
	match map[int]int
	// spelled is how the file names the edition's language, set before the file is
	// written from the document (languageOf).
	spelled model.LocaleID
	// guess marks the document blocks whose partner is a guess (Pairs.Guess),
	// and unsure says that the file holds a block that is one. rebuild is
	// Pairs.Rebuild.
	guess           map[int]bool
	unsure, rebuild bool
	// kept is what the keeper holds of an edition with no file yet
	// (EditionFile.Kept); its blocks pair with the document's by key alone.
	kept *Kept
	// away marks the document blocks whose edition is in the other place, for an
	// edition joined from its file and from its keeper (EditionFile.Apart).
	away map[int]bool
}

// blockIndex is what a join needs of each block of the document.
type blockIndex struct {
	keys  []string
	names []string
	ids   []string
	addrs []string
	// blocks are the blocks themselves, for an edition whose layout pairs them
	// (EditionFile.Pairs).
	blocks []*model.Block
}

// add indexes b, the document's next block.
func (ix *blockIndex) add(b *model.Block) {
	ix.keys = append(ix.keys, change.BlockKey(b))
	ix.names = append(ix.names, b.Name)
	ix.ids = append(ix.ids, b.ID)
	ix.addrs = append(ix.addrs, b.StructuralAddress())
}

// indexDocument reads the document once for what a join of the editions in
// keys pairs on.
func (s *session) indexDocument(ctx context.Context, keys []model.EditionKey) (*blockIndex, error) {
	ix := &blockIndex{}
	whole := slices.ContainsFunc(keys, func(k model.EditionKey) bool {
		f, ok := s.editionFile(k)
		return ok && (f.Apart != nil || f.Pairs != nil && f.Kept == nil && s.fileSource(source{path: f.Path}).exists())
	})
	err := s.ownPass(func(b *model.Block) error {
		ix.add(b)
		if whole {
			ix.blocks = append(ix.blocks, b)
		}
		return nil
	}).run(ctx)
	return ix, err
}

// joinEditions reads the files of the editions in keys and pairs their blocks
// with the document's. It reads nothing when keys is empty.
func (s *session) joinEditions(ctx context.Context, keys []model.EditionKey) ([]*joinedEdition, *blockIndex, error) {
	if len(keys) == 0 {
		return nil, nil, nil
	}
	ix, err := s.indexDocument(ctx, keys)
	if err != nil {
		return nil, nil, err
	}
	out, err := s.joinIndexed(ctx, keys, ix)
	if err != nil {
		return nil, nil, err
	}
	return out, ix, nil
}

// joinIndexed reads the files of the editions in keys and pairs their blocks
// with the document's blocks ix indexes.
func (s *session) joinIndexed(ctx context.Context, keys []model.EditionKey, ix *blockIndex) ([]*joinedEdition, error) {
	var out []*joinedEdition
	for _, k := range keys {
		f, ok := s.editionFile(k)
		if !ok {
			continue
		}
		var file, kept *joinedEdition
		var err error
		if f.inFile() {
			if file, err = s.joinFile(ctx, k.Canonical(), f, ix); err != nil {
				return nil, err
			}
			out = append(out, file)
		}
		if f.Kept != nil {
			if kept, err = s.joinKept(ctx, k.Canonical(), f, ix); err != nil {
				return nil, err
			}
			out = append(out, kept)
		}
		if f.Apart != nil {
			if err := s.setApart(ctx, file, kept, ix); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// joinFile joins edition k from its file f.
func (s *session) joinFile(ctx context.Context, k model.EditionKey, f EditionFile, ix *blockIndex) (*joinedEdition, error) {
	je := &joinedEdition{key: k, file: f, src: s.fileSource(source{path: f.Path}), match: map[int]int{}}
	if je.exists = je.src.exists(); !je.exists {
		return je, nil
	}
	p := s.readPass(je.src, f.Format, func(b *model.Block) error {
		je.blocks = append(je.blocks, b)
		return nil
	})
	if f.Bilingual {
		p.target = k.Locale
	}
	if err := p.run(ctx); err != nil {
		return nil, err
	}
	je.pair(ctx, ix, s.doc.SourceLocale)
	return je, nil
}

// joinKept joins edition k from the keeper of f.
func (s *session) joinKept(ctx context.Context, k model.EditionKey, f EditionFile, ix *blockIndex) (*joinedEdition, error) {
	kept, err := f.Kept.Edition(ctx, s.doc.Ref, k)
	if err != nil {
		return nil, err
	}
	if s.kept == nil {
		s.kept = map[model.EditionKey]*Kept{}
	}
	s.kept[k] = &kept
	je := &joinedEdition{key: k, file: f, src: s.fileSource(source{path: f.Path}), match: map[int]int{}, kept: &kept, blocks: keptBlocks(kept)}
	je.exists = len(je.blocks) > 0
	je.pair(ctx, ix, s.doc.SourceLocale)
	return je, nil
}

// setApart sets the place of each block's edition (EditionFile.Apart).
func (s *session) setApart(ctx context.Context, file, kept *joinedEdition, ix *blockIndex) error {
	blocks := make([]TwoPlaces, len(ix.blocks))
	for si, b := range ix.blocks {
		blocks[si] = TwoPlaces{Block: b, File: file.edition(si), Kept: kept.edition(si)}
	}
	at, err := file.file.Apart(ctx, blocks)
	if err != nil {
		return err
	}
	file.away, kept.away = map[int]bool{}, map[int]bool{}
	atKeeper := map[string]bool{}
	for si, key := range ix.keys {
		away := si < len(at) && at[si]
		file.away[si], kept.away[si] = away, !away
		atKeeper[key] = away
	}
	if s.apart == nil {
		s.apart = map[model.EditionKey]map[string]bool{}
	}
	s.apart[file.key] = atKeeper
	return nil
}

// edition is what je has of the edition of the document's block at index si, or
// nil.
func (je *joinedEdition) edition(si int) *model.Edition {
	ti, ok := je.match[si]
	if !ok {
		return nil
	}
	if je.kept != nil {
		ed, _ := je.blocks[ti].Edition(model.EditionKey{})
		return &ed
	}
	runs, held := je.held(ti)
	if !held {
		return nil
	}
	return &model.Edition{Runs: runs}
}

// pair matches the document's blocks, read in language source, to the edition
// file's: as the layout says (EditionFile.Pairs), or by the names the two give
// their blocks (reconcile.Place).
func (je *joinedEdition) pair(ctx context.Context, ix *blockIndex, source model.LocaleID) {
	recorded := je.file.Pairs != nil && je.kept == nil
	if recorded {
		je.pairRecorded(ctx, ix)
	}
	doc, file := reconcile.Named{Keys: ix.keys}, reconcile.Named{Keys: make([]string, len(je.blocks))}
	for i, b := range je.blocks {
		file.Keys[i] = change.BlockKey(b)
	}
	// A kept edition is keyed by the document's own block keys, so a block
	// pairs by its key or not at all.
	if je.kept == nil {
		doc.Addresses, file.Addresses = ix.addrs, make([]string, len(je.blocks))
		for i, b := range je.blocks {
			file.Addresses[i] = b.StructuralAddress()
		}
		if !je.file.Bilingual {
			doc.Locale, file.Locale = source, je.key.Locale
		}
	}
	for ti, si := range reconcile.Place(doc, file, je.kept == nil) {
		if si == reconcile.Lost || (recorded && (ix.blocks[si].Translatable || je.blocks[ti].Translatable)) {
			continue
		}
		je.match[si] = ti
	}
}

// pairRecorded matches the blocks a person translates as the layout says. The
// others, such as a code sample, are the document's own in every edition.
func (je *joinedEdition) pairRecorded(ctx context.Context, ix *blockIndex) {
	translatable := func(blocks []*model.Block) (at []int, out []*model.Block) {
		for i, b := range blocks {
			if b.Translatable {
				at, out = append(at, i), append(out, b)
			}
		}
		return at, out
	}
	docAt, doc := translatable(ix.blocks)
	fileAt, file := translatable(je.blocks)
	p := je.file.Pairs(ctx, doc, file)
	je.rebuild, je.guess = p.Rebuild, map[int]bool{}
	for t, at := range p.At {
		je.unsure = je.unsure || p.Guess[t]
		if at != reconcile.Lost {
			je.match[docAt[at]], je.guess[docAt[at]] = fileAt[t], p.Guess[t]
		}
	}
}

// Languages reads the file of edition k of a document and returns each of its
// blocks, by the key of the document's block it belongs to. It answers for a
// file that holds every language (EditionFile.Multilingual), and returns
// nothing for any other and for one that is not there.
func (h *Home) Languages(ctx context.Context, doc string, k model.EditionKey) (map[string]*model.Block, error) {
	d, err := h.layout.Locate(ctx, doc)
	if err != nil {
		return nil, err
	}
	s := &session{h: h, doc: d}
	if f, ok := s.editionFile(k); !ok || !f.Multilingual || !f.inFile() {
		return nil, nil
	}
	editions, ix, err := s.joinEditions(ctx, []model.EditionKey{k})
	if err != nil {
		return nil, err
	}
	out := map[string]*model.Block{}
	for _, je := range editions {
		if je.kept != nil {
			continue
		}
		for si, ti := range je.match {
			out[ix.keys[si]] = je.blocks[ti]
		}
	}
	return out, nil
}

// held is what the edition file's block at index ti holds of the edition:
// its own content in a monolingual file, its translation into the edition's
// language in a bilingual one, which an untranslated unit does not hold.
func (je *joinedEdition) held(ti int) ([]model.Run, bool) {
	b := je.blocks[ti]
	if !je.file.Bilingual {
		ed, _ := b.Edition(model.EditionKey{})
		return ed.Runs, true
	}
	ed, ok := b.Edition(je.key)
	return ed.Runs, ok
}

// unsettled refuses a change to the edition where nothing says which text a
// translation in its file belongs to.
func (je *joinedEdition) unsettled(doc string) *change.Error {
	return &change.Error{Code: change.CodeUnsupported, Capability: "edition", Field: "at/block",
		Message: UnsettledPairs(je.file.Ref, doc) + ", so a change could replace the translation of another block. " + SettlePairs}
}

// UnsettledPairs says that nothing pairs the translations in file with the
// texts of doc (Pairs.Guess), and SettlePairs what a person can do about it.
func UnsettledPairs(file, doc string) string {
	return fmt.Sprintf("kapi cannot match each translation in %s to a block of %s: the two contain different numbers of blocks, "+
		"and no record shows what each translation was made from", file, doc)
}

// SettlePairs follows a sentence UnsettledPairs begins.
const SettlePairs = "Run `kapi up` with a provider to translate the file again, or approve the translations that are right in Review"

// drifted reports whether the edition file and the document no longer hold
// the same blocks: a block of either has no partner in the other.
func (je *joinedEdition) drifted(ix *blockIndex) bool {
	return je.exists && (len(je.match) != len(ix.keys) || len(je.match) != len(je.blocks))
}

// join gives b, the document's block at index si, the content of every
// joined edition that holds it.
func join(editions []*joinedEdition, si int, b *model.Block) {
	for _, je := range editions {
		if je.away[si] {
			continue
		}
		// What a keeper has includes the status and the origin.
		if ed := je.edition(si); ed != nil {
			b.SetEdition(je.key, *ed)
		}
	}
}

// unjoin removes the joined editions from b again, so the document's own
// writer sees the block as its reader produced it, with its own edits.
func unjoin(editions []*joinedEdition, b *model.Block) {
	for _, je := range editions {
		b.RemoveEdition(je.key)
	}
}

// documentBlock finds the block of the document that the edition file's block
// keyed key holds the edition of, or Lost. named is the document's own block
// with that key. Both are Lost when the file has no block keyed key.
func (je *joinedEdition) documentBlock(ix *blockIndex, key string) (at, named int) {
	ti := slices.IndexFunc(je.blocks, func(b *model.Block) bool {
		return b.Key == key || b.Name == key || b.ID == key
	})
	if ti < 0 {
		return reconcile.Lost, reconcile.Lost
	}
	named = slices.IndexFunc(ix.keys, func(k string) bool { return k == key })
	if named < 0 {
		named = slices.Index(ix.names, key)
	}
	if named < 0 {
		named = slices.Index(ix.ids, key)
	}
	for si, t := range je.match {
		if t == ti {
			return si, named
		}
	}
	return reconcile.Lost, named
}
