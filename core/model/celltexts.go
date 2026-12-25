package model

// CellTexts finds the text a cell repeats (CellPosition.Repeats) for a consumer
// that takes the blocks of a document one after the other. A hidden cell can come
// before the text it repeats, so such a consumer awaits the texts of the cells it
// keeps. It holds the texts that some cell repeats and no others. The zero
// CellTexts is ready to use.
type CellTexts struct {
	texts   map[string]*Block
	awaited map[string]bool
}

// Add takes the next block of the document.
func (c *CellTexts) Add(b *Block) {
	if s, ok := b.Structure(); ok && s != nil && s.Cell != nil && s.Cell.Others > 0 && s.Cell.Repeats == "" {
		if c.texts == nil {
			c.texts = map[string]*Block{}
		}
		c.texts[b.Name] = b
		delete(c.awaited, b.Name)
	}
}

// Await notes that the text of b is needed.
func (c *CellTexts) Await(b *Block) {
	if name := b.RepeatedText(); name != "" && c.texts[name] == nil {
		if c.awaited == nil {
			c.awaited = map[string]bool{}
		}
		c.awaited[name] = true
	}
}

// Awaiting reports whether a text that is needed has not come.
func (c *CellTexts) Awaiting() bool { return len(c.awaited) > 0 }

// Of is the block whose text b shows: b itself, or the block b repeats. A cell
// that names a text the document does not hold shows its own words.
func (c *CellTexts) Of(b *Block) *Block {
	if t := c.texts[b.RepeatedText()]; t != nil {
		return t
	}
	return b
}

// RepeatedText is the name of the text b shows again, and empty for a block with
// words of its own. The name comes from the file, so it is looked up in the
// document b is from and nowhere else.
func (b *Block) RepeatedText() string {
	if b == nil || b.Translatable {
		return ""
	}
	if s, ok := b.Structure(); ok && s != nil && s.Cell != nil {
		return s.Cell.Repeats
	}
	return ""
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

// AsDisplayed is b with what a worksheet shows for the value it stores
// (PropCellDisplay), in every edition that holds that value, and b itself for a
// block that is no such cell. A translated file can hold another value than the
// document, and that one stays. b is not changed.
func (b *Block) AsDisplayed() *Block {
	display, valued := b.Properties[PropCellDisplay]
	if !valued || b.Translatable {
		return b
	}
	stored := RunsText(b.SourceRuns())
	out := *b
	out.Editions = make(map[EditionKey]*Edition, len(b.Editions))
	for k, e := range b.Editions {
		if e == nil {
			continue
		}
		own := *e
		if RunsText(e.Runs) == stored {
			own.Runs = []Run{{Text: &TextRun{Text: display}}}
		}
		out.Editions[k] = &own
	}
	return &out
}
