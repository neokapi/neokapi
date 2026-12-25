package model

// CellTexts finds the text a cell repeats (CellPosition.Repeats) for a consumer
// that takes the blocks of a document in reading order. Such a text comes before
// the cells that repeat it. It holds the texts that some cell repeats and no
// others. The zero CellTexts is ready to use.
type CellTexts struct{ texts map[string]*Block }

// Of takes the next block of the document and returns the one whose text it
// shows: b itself, or the block b repeats. A cell that names a text the document
// does not hold shows its own words.
func (c *CellTexts) Of(b *Block) *Block {
	s, ok := b.Structure()
	if !ok || s == nil || s.Cell == nil {
		return b
	}
	if s.Cell.Others > 0 && s.Cell.Repeats == "" {
		if c.texts == nil {
			c.texts = map[string]*Block{}
		}
		c.texts[b.Name] = b
	}
	if t := c.texts[s.Cell.Repeats]; t != nil && !b.Translatable {
		return t
	}
	return b
}

// Showing is b with the content of t in every language t has one, and b itself
// where the two are the same block. Neither is changed: the result has editions
// of its own.
func (b *Block) Showing(t *Block) *Block {
	if t == nil || t == b {
		return b
	}
	out := *b
	out.Native, out.unlabelled = t.Native, nil
	out.Editions = make(map[EditionKey]*Edition, len(t.Editions))
	for k, e := range t.Editions {
		if e != nil {
			own := *e
			out.Editions[k] = &own
		}
	}
	return &out
}
