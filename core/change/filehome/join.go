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
		return ok && f.Pairs != nil && f.Kept == nil && s.fileSource(source{path: f.Path}).exists()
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
		je := &joinedEdition{key: k.Canonical(), file: f, src: s.fileSource(source{path: f.Path}), match: map[int]int{}}
		if f.Kept != nil {
			kept, err := f.Kept.Edition(ctx, s.doc.Ref, je.key)
			if err != nil {
				return nil, err
			}
			je.kept = &kept
			if s.kept == nil {
				s.kept = map[model.EditionKey]*Kept{}
			}
			s.kept[je.key] = &kept
			je.blocks = keptBlocks(kept)
			je.exists = len(je.blocks) > 0
			je.pair(ctx, ix, s.doc.SourceLocale)
			out = append(out, je)
			continue
		}
		je.exists = je.src.exists()
		if je.exists {
			p := s.readPass(je.src, f.Format, func(b *model.Block) error {
				je.blocks = append(je.blocks, b)
				return nil
			})
			if f.Bilingual {
				p.target = je.key.Locale
			}
			if err := p.run(ctx); err != nil {
				return nil, err
			}
			je.pair(ctx, ix, s.doc.SourceLocale)
		}
		out = append(out, je)
	}
	return out, nil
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
	if f, ok := s.editionFile(k); !ok || !f.Multilingual || f.Kept != nil {
		return nil, nil
	}
	editions, ix, err := s.joinEditions(ctx, []model.EditionKey{k})
	if err != nil {
		return nil, err
	}
	out := map[string]*model.Block{}
	for _, je := range editions {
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
		Message: UnsettledPairs(je.file.Ref, doc) + ", so a change could replace the translation of another text. " + SettlePairs}
}

// UnsettledPairs says that nothing pairs the translations in file with the
// texts of doc (Pairs.Guess), and SettlePairs what a person can do about it.
func UnsettledPairs(file, doc string) string {
	return fmt.Sprintf("kapi cannot tell which text of %s each translation in %s belongs to: the two hold different numbers of texts, "+
		"and nothing recorded says what each translation was made from", doc, file)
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
		ti, ok := je.match[si]
		if !ok {
			continue
		}
		if je.kept != nil {
			// The keeper holds the edition whole: its status and origin
			// travel with its runs.
			ed, _ := je.blocks[ti].Edition(model.EditionKey{})
			b.SetEdition(je.key, ed)
			continue
		}
		if runs, held := je.held(ti); held {
			b.SetEdition(je.key, model.Edition{Runs: runs})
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
