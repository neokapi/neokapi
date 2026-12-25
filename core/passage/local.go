package passage

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// Documents is the Source of a checkout: documents as their formats read them,
// through the change service, so a passage shows a block as an edit of it
// would find it.
//
// A file is parsed from its start. Documents parses one, keeps the blocks the
// query asks for, and stops at the last of them. It reads the file to its end
// where the query asks for counts.
type Documents struct {
	Service *change.Service
	// Describe says what the project knows of a document by its canonical
	// name: its language, title and collection, and the editions the project
	// writes of it. No editions is a document whose project says nothing of
	// them, which is asked for any. Nil is a source with no project.
	Describe func(ctx context.Context, doc string) (Document, []model.EditionKey, error)
	// Stand completes a block of a document, by its canonical name, with what
	// the project records about the edition shown beside the file: that a
	// reviewer approved or rejected it. It is asked before the document is
	// narrowed, and never about a document's own edition. Nil records nothing.
	Stand func(ctx context.Context, doc string, b *Block, edition model.EditionKey)
}

// Stretch reads the blocks q asks for.
func (d *Documents) Stretch(ctx context.Context, q Query) (*Stretch, error) {
	st, own, err := d.pass(ctx, q)
	if err != nil || own.IsZero() {
		return st, err
	}
	// q names the file one edition lives in, such as the German file of an
	// English page. The answer is the page, with that edition beside it.
	if q.Block != "" {
		var key string
		if _, err := d.Service.ReadEach(ctx, change.ReadRequest{Doc: q.Doc, Blocks: []string{q.Block}},
			func(b *model.Block, _ change.BlockRead) error {
				key = change.BlockKey(b)
				return change.ErrStop
			}); err != nil {
			return nil, d.refusal(q, err)
		}
		if key == "" {
			return nil, NoBlock(q.Doc, q.Block)
		}
		q.Block = key
	}
	q.Doc = st.Document.Doc
	if q.Edition.IsZero() {
		q.Edition = own
	}
	if st, _, err = d.pass(ctx, q); err != nil {
		return nil, err
	}
	st.Edition = own
	return st, nil
}

// pass reads the document once. It stops at the first block and returns an
// edition when q names the file that edition lives in.
func (d *Documents) pass(ctx context.Context, q Query) (st *Stretch, own model.EditionKey, err error) {
	st = &Stretch{At: -1, Only: q.Only}
	if q.Count {
		st.Counts = &Counts{}
	}
	req := change.ReadRequest{Doc: q.Doc}
	if !q.Edition.IsZero() {
		req.Editions = []model.EditionKey{q.Edition}
	}
	after := 0
	var language model.LocaleID
	var texts model.CellTexts
	pictures := map[*model.Block][]model.Picture{}
	req.Pictures = func(at *model.Block, p model.Picture) { pictures[at] = append(pictures[at], p) }
	page, err := d.Service.ReadEach(ctx, req, func(b *model.Block, r change.BlockRead) error {
		if !r.Ref.Edition.IsZero() && !b.IsSourceEdition(r.Ref.Edition) {
			own = r.Ref.Edition
			return change.ErrStop
		}
		if language == "" {
			language = b.SourceLocale
		}
		texts.Add(b)
		blk := Block{Block: b}
		if e, ok := r.Editions[change.Ref{Edition: q.Edition}.EditionText()]; ok && !q.Edition.IsZero() {
			blk.Status, blk.Stale = e.Status, e.Stale
		}
		if d.Stand != nil && !q.Edition.IsZero() {
			d.Stand(ctx, r.Ref.Doc, &blk, q.Edition)
		}
		if q.Count {
			st.Counts.add(blk, q.Edition, q.Only)
		}
		found := st.At >= 0
		switch {
		case !found && answersTo(blk, q.Block):
			st.At = len(st.Blocks)
		case !q.Only.Keeps(blk, q.Edition):
			return nil
		case !found && q.Block != "":
			// The block is still ahead: keep the ones a reader sees before it.
			st.Blocks = append(st.Blocks, blk)
			if len(st.Blocks) > q.Before {
				st.Blocks, st.MoreBefore = st.Blocks[1:], true
			}
			return nil
		case after == q.After:
			if !st.MoreAfter {
				st.MoreAfter = true
				for _, kept := range st.Blocks {
					texts.Await(kept.Block)
				}
			}
			if q.Count || texts.Awaiting() {
				return nil
			}
			return change.ErrStop
		default:
			after++
		}
		st.Blocks = append(st.Blocks, blk)
		return nil
	})
	if err != nil {
		return nil, own, d.refusal(q, err)
	}
	st.Document = Document{Doc: page.Doc}
	if !own.IsZero() {
		return st, own, nil
	}
	for i := range st.Blocks {
		st.Blocks[i].Pictures = pictures[st.Blocks[i].Block]
		if t := texts.Of(st.Blocks[i].Block); t != st.Blocks[i].Block {
			st.Blocks[i].Shows = t
		}
	}
	if first := pictures[nil]; len(first) > 0 && len(st.Blocks) > 0 && !st.MoreBefore && q.Only == nil {
		for i := range first {
			first[i].At = model.PictureAbove
		}
		st.Blocks[0].Pictures = slices.Concat(first, st.Blocks[0].Pictures)
	}
	if q.Block != "" && st.At < 0 {
		return nil, own, NoBlock(page.Doc, q.Block)
	}
	var writes []model.EditionKey
	if d.Describe != nil {
		if st.Document, writes, err = d.Describe(ctx, page.Doc); err != nil {
			return nil, own, err
		}
		st.Document.Doc = page.Doc
	}
	st.Document.Format = cmp.Or(st.Document.Format, page.Format)
	if st.Document.Language == "" {
		st.Document.Language = string(language)
	}
	if !writesLanguage(q.Edition, model.LocaleID(st.Document.Language), writes) {
		return nil, own, NoEdition(page.Doc, q.Edition, writes)
	}
	return st, own, nil
}

// writesLanguage reports whether an edition is in a language its document is
// written or translated in. Nothing is known when writes is empty.
func writesLanguage(k model.EditionKey, language model.LocaleID, writes []model.EditionKey) bool {
	if k.IsZero() || len(writes) == 0 {
		return true
	}
	locale := model.NormalizeLocale(k.Locale)
	return locale == model.NormalizeLocale(language) || slices.ContainsFunc(writes, func(w model.EditionKey) bool {
		return model.NormalizeLocale(w.Locale) == locale
	})
}

// refusal is err as a passage reports it. The change service names a missing
// document by where the reference sits in a change set.
func (d *Documents) refusal(q Query, err error) error {
	e, ok := errors.AsType[*change.Error](err)
	if !ok || e.Code != change.CodeNotFound || e.Field != "at/doc" && e.Field != "doc" {
		return err
	}
	out := NoDocument(q.Doc)
	out.Candidates = e.Candidates
	return out
}
