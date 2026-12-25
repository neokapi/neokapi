package filehome

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// A file that holds translations beside their source, such as an XLIFF file
// or a PO catalog, is read back before a change to them is committed. Its
// writer decides which translation of a unit the file has room for, and can
// drop one or write it in the place of another without an error. An operation
// reported applied has reached the bytes, so each translation the file does
// not hold as the change left it refuses the operation that changed it.

// translated is a translation a change set or removed in such a file.
type translated struct {
	// block is the key the document gives the block.
	block string
	key   model.EditionKey
	// before and after are the translation's content around the change.
	before, after content
}

// content is the content of a translation, or none.
type content struct {
	held bool
	runs []model.Run
}

// readBack is what a change did to the translations of one file.
type readBack struct {
	// blocks holds the translations by the key the file's reader gives their
	// block.
	blocks map[string][]translated
	// places gives that key by the block's place in the file, for a block
	// whose source the change edited too: a format that keys a block by its
	// source, as PO does, reads it back under another key.
	places map[int]string
}

// add notes a changed translation of the block the file's reader keys key.
func (r *readBack) add(key string, t translated) {
	if r.blocks == nil {
		r.blocks = map[string][]translated{}
	}
	r.blocks[key] = append(r.blocks[key], t)
}

// addOwn notes the editions keys of b, the block at place, that the editor
// changed in the document's own file. was holds the block's translations
// before the edit.
func (r *readBack) addOwn(place int, b *model.Block, keys []model.EditionKey, was map[model.EditionKey]model.Edition) {
	key := change.BlockKey(b)
	for _, k := range keys {
		if b.IsSourceEdition(k) {
			if r.places == nil {
				r.places = map[int]string{}
			}
			r.places[place] = key
			continue
		}
		before, had := was[k.Canonical()]
		after, held := b.Edition(k)
		r.add(key, translated{block: key, key: k, before: content{had, before.Runs}, after: content{held, after.Runs}})
	}
}

// heldEditions copies the translations b holds, as they are before an edit.
func heldEditions(b *model.Block) map[model.EditionKey]model.Edition {
	held := map[model.EditionKey]model.Edition{}
	for k, ed := range b.EachTargetEdition {
		held[k.Canonical()] = ed
	}
	return held
}

// addEdition notes what a change made of edition je in its bilingual file,
// which fileKey gives the key of the block that holds a document block there.
func (r *readBack) addEdition(je *joinedEdition, ix *blockIndex, changed map[int][]model.Run, gone map[int]bool, fileKey func(si int) string) {
	for si, runs := range changed {
		t := translated{block: ix.keys[si], key: je.key, after: content{!gone[si], runs}}
		if ti, ok := je.match[si]; ok {
			t.before.runs, t.before.held = je.held(ti)
		}
		r.add(fileKey(si), t)
	}
}

// verify reads the file ref as the stage wrote it, which p reads, and refuses
// each operation whose translation it does not hold as the change left it.
func (st *staged) verify(ctx context.Context, p pass, ref string, want readBack) error {
	if len(want.blocks) == 0 {
		return nil
	}
	type loss struct {
		translated
		err *change.Error
	}
	var lost []loss
	judge := func(key string, b *model.Block) {
		for _, t := range want.blocks[key] {
			if err := t.lost(b, p.format.Name, ref); err != nil {
				lost = append(lost, loss{t, err})
			}
		}
		delete(want.blocks, key)
	}
	place := 0
	p.fn = func(b *model.Block) error {
		key := change.BlockKey(b)
		if _, ok := want.blocks[key]; !ok {
			key = want.places[place]
		}
		place++
		judge(key, b)
		return nil
	}
	if err := p.run(ctx); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(want.blocks)) {
		judge(key, nil)
	}
	for _, l := range lost {
		if err := st.refuseEdition(l.block, l.key, l.err); !errors.Is(err, change.ErrRefused) {
			return err
		}
	}
	if len(lost) > 0 {
		return change.ErrRefused
	}
	return nil
}

// lost compares t with b, its block as the written file ref reads back, or
// nil where the file reads no such block. It returns the refusal of the
// change when the file does not hold it.
//
// Content that reads back otherwise than it was given is not a loss: a file
// holds a code in its own form. It is one when the translation still reads as
// it did before a change of its words.
func (t translated) lost(b *model.Block, formatName, ref string) *change.Error {
	var read content
	others := ""
	if b != nil {
		ed, held := b.Edition(t.key)
		read = content{held, ed.Runs}
		others = otherEditions(b)
	}
	edition := keyText(t.key)
	if !t.after.held {
		if !read.held {
			return nil
		}
		return &change.Error{Code: change.CodeUnsupported, Capability: string(change.KindRemoveEdition), Field: "at/edition",
			Message: fmt.Sprintf("the %s writer writes a translation of every block, taking the source where a block holds none, so removing translation %s of block %s from %s would write its source in its place; give the translation new content with set_content instead",
				formatName, edition, t.block, ref)}
	}
	var holds string
	switch {
	case !read.held:
		if len(format.TrimRunEdges(t.after.runs, " \t\r\n")) == 0 {
			// An empty translation reads back as none in most formats.
			return nil
		}
		holds = "the file holds no such edition"
		if others != "" {
			holds = "the file holds its translation in " + others
		}
	case t.before.held && change.SameFileContent(t.before.runs, read.runs) && !change.SameFileContent(t.before.runs, t.after.runs):
		holds = "the file still holds the edition as it was before the change"
	default:
		return nil
	}
	return &change.Error{Code: change.CodeUnsupported, Capability: "edition", Field: "at/edition",
		Message: fmt.Sprintf("writing %s in the %s format does not keep edition %s of block %s, so the change would be dropped: %s",
			ref, formatName, edition, t.block, holds)}
}

// otherEditions names up to three translations b holds.
func otherEditions(b *model.Block) string {
	const shown = 3
	var names []string
	for _, k := range b.EditionKeys() {
		if !b.IsSourceEdition(k) && len(names) < shown {
			names = append(names, keyText(k))
		}
	}
	return strings.Join(names, ", ")
}
