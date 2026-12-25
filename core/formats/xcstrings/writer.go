package xcstrings

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/internal/jsonscan"
	"github.com/neokapi/neokapi/core/model"
)

// Writer implements DataFormatWriter for Apple String Catalog (.xcstrings) files.
//
// A block holds a text of the catalog in every language, and the writer writes
// each of them: into the value the file has for the language, or into a form or
// a localization it adds. A value that says what the block says stays as it is
// written, so a document nobody changed comes back byte for byte.
//
// The document comes from a skeleton store, or from the original's bytes, which
// the reader keeps on the root layer when there is no store. With neither, the
// writer builds a catalog the way Xcode lays one out.
type Writer struct {
	format.BaseFormatWriter
	cfg           *Config
	skeletonStore *format.SkeletonStore
}

// Ensure Writer implements SkeletonStoreConsumer and WriterConfigurable, and
// StreamingWriter: it takes each block when the skeleton refers to it.
var (
	_ format.SkeletonStoreConsumer = (*Writer)(nil)
	_ format.WriterConfigurable    = (*Writer)(nil)
	_ format.StreamingWriter       = (*Writer)(nil)
)

// StreamingWriter marks the bounded-memory interleaved write path.
func (w *Writer) StreamingWriter() {}

// NewWriter creates a new Apple String Catalog writer.
func NewWriter() *Writer {
	cfg := &Config{}
	cfg.Reset()
	return &Writer{
		FormatName:   "xcstrings",
		Multilingual: true,
		cfg:          cfg,
	}
}

// Config returns the writer's config for customization.
func (w *Writer) Config() *Config { return w.cfg }

// WriterConfig implements format.WriterConfigurable, so a project's format
// configuration sets the state of a translation the writer adds
// (mark_translated_state).
func (w *Writer) WriterConfig() format.DataFormatConfig { return w.cfg }

// SetSkeletonStore sets the skeleton store the document is written from.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
	w.skeletonStore = store
}

// Write consumes Parts and writes the string catalog.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	if w.skeletonStore != nil && w.skeletonStore.IsStreaming() {
		return w.writeStreaming(ctx, parts)
	}
	var blocks []*model.Block
	byID := map[string]*model.Block{}
	var props map[string]string
	for {
		part, err := nextPart(ctx, parts)
		if err != nil {
			return err
		}
		if part == nil {
			break
		}
		switch res := part.Resource.(type) {
		case *model.Layer:
			if part.Type == model.PartLayerStart && res.IsRoot() {
				props = res.Properties
			}
		case *model.Block:
			blocks = append(blocks, res)
			byID[res.ID] = res
		}
	}
	if w.skeletonStore != nil {
		if err := w.skeletonStore.Flush(); err != nil {
			return fmt.Errorf("xcstrings writer: flush skeleton: %w", err)
		}
		return w.writeSkeleton(func(id string) *model.Block { return byID[id] }, func(string) {})
	}
	if original, ok := props[propOriginal]; ok {
		return w.writeOriginal(original, blocks)
	}
	return w.build(blocks, props)
}

// nextPart returns the next part, nil after the last.
func nextPart(ctx context.Context, parts <-chan *model.Part) (*model.Part, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case part := <-parts:
		return part, nil
	}
}

// writeStreaming writes from a skeleton the reader is still writing. It takes
// parts until the block the skeleton refers to arrives, and keeps the blocks of
// one entry until the entry is written.
func (w *Writer) writeStreaming(ctx context.Context, parts <-chan *model.Part) error {
	held := map[string]*model.Block{}
	more, readErr := true, error(nil)
	take := func() *model.Block {
		part, err := nextPart(ctx, parts)
		if err != nil || part == nil {
			more, readErr = false, err
			return nil
		}
		b, _ := part.Resource.(*model.Block)
		if b != nil && b.Properties[propKey] == "" {
			return nil // no text of the catalog
		}
		return b
	}
	err := w.writeSkeleton(func(id string) *model.Block {
		for held[id] == nil && more {
			if b := take(); b != nil {
				held[b.ID] = b
			}
		}
		return held[id]
	}, func(id string) { delete(held, id) })
	// Take the rest, so the tools that feed the writer can finish.
	for more {
		take()
	}
	return cmp.Or(err, readErr)
}

// writeSkeleton writes the document a skeleton describes. block finds a block by
// its id, and done says the writer is through with it.
func (w *Writer) writeSkeleton(block func(string) *model.Block, done func(string)) error {
	var ids []string
	out := &entries{out: w.Output}
	out.entry = func(raw string) (string, error) {
		var blocks []*model.Block
		for _, id := range ids {
			if b := block(id); b != nil {
				blocks = append(blocks, b)
			}
		}
		got, err := w.entry(out, raw, blocks)
		for _, id := range ids {
			done(id)
		}
		ids = ids[:0]
		return got, err
	}
	for {
		part, err := w.skeletonStore.Next()
		if errors.Is(err, io.EOF) {
			return out.done()
		}
		if err != nil {
			return err
		}
		switch part.Type {
		case format.SkeletonRef:
			// The bytes in front of it are the file's. The block says whether
			// they still hold, once the whole entry is there.
			if id := string(part.Data); !slices.Contains(ids, id) {
				block(id)
				ids = append(ids, id)
			}
		case format.SkeletonOriginal:
			_, raw, ok := format.DecodeSkeletonPair(part.Data)
			if !ok {
				return errors.New("xcstrings writer: the skeleton is damaged")
			}
			_, err = out.Write(raw)
		default:
			_, err = out.Write(part.Data)
		}
		if err != nil {
			return err
		}
	}
}

// writeOriginal writes the original with the blocks' texts.
func (w *Writer) writeOriginal(original string, blocks []*model.Block) error {
	type at struct{ key, repeat string }
	of := map[at][]*model.Block{}
	for _, b := range blocks {
		if key, ok := b.Properties[propKey]; ok {
			k := at{key, b.Properties[propRepeat]}
			of[k] = append(of[k], b)
		}
	}
	seen := map[string]int{}
	out := &entries{out: w.Output}
	out.entry = func(raw string) (string, error) {
		k := at{out.key, repeat(seen[out.key])}
		seen[out.key]++
		return w.entry(out, raw, of[k])
	}
	if _, err := io.WriteString(out, original); err != nil {
		return err
	}
	return out.done()
}

// entry returns the entry at hand, given as written, with the texts of its
// blocks.
func (w *Writer) entry(at *entries, raw string, blocks []*model.Block) (string, error) {
	if len(blocks) == 0 {
		return raw, nil
	}
	n, err := scan(strings.NewReader(raw)).value(0)
	if err != nil {
		return "", err
	}
	n.outer = at.outer
	e := &entry{key: blocks[0].Properties[propKey], node: n, layout: at.layout}
	if err := w.apply(e, blocks); err != nil {
		return "", err
	}
	return e.String(), nil
}

func (e *entry) String() string {
	var b strings.Builder
	e.node.write(func(s string) { b.WriteString(s) }, nil)
	return b.String()
}

// addition is a text the file has no value for yet.
type addition struct {
	block *model.Block
	lang  model.LocaleID
	value string
}

// apply gives an entry what its blocks say.
func (w *Writer) apply(e *entry, blocks []*model.Block) error {
	named := model.LocaleID(blocks[0].Properties[propLang]) // as the file names the source language
	src := model.NormalizeLocale(named)
	texts := map[address]*text{}
	for _, t := range e.texts(src) {
		texts[t.at.address()] = t
	}
	var added, sources []addition
	removed := map[model.LocaleID][]*leaf{} // the values whose translation a tool took off the block
	for _, b := range blocks {
		t := texts[addressOf(b)]
		if t == nil {
			t = &text{}
			if addressOf(b).kind == kindString {
				t.source = e.key
			}
		}
		said := model.RenderRunsWithData(b.SourceRuns())
		if t.leaf != nil {
			w.set(t.leaf, said, b.Properties[propState])
		} else if said != t.source {
			sources = append(sources, addition{b, named, said})
		}
		has := make(map[model.LocaleID]*leaf, len(t.langs))
		for _, l := range t.langs {
			has[l.lang] = l.leaf
		}
		b.EachTargetEdition(func(k model.EditionKey, ed model.Edition) bool {
			value := model.RenderRunsWithData(ed.Runs)
			switch l := has[k.Locale]; {
			case k != model.Variant(k.Locale) || k.Locale == src:
			case l != nil:
				w.set(l, value, b.Properties[translationState(k.Locale)])
			case value != "" && k.Locale != "":
				added = append(added, addition{b, k.Locale, value})
			}
			return true
		})
		for _, l := range t.langs {
			_, read := b.Properties[translationState(l.lang)]
			if _, still := b.Edition(model.Variant(l.lang)); read && !still && l.text() != "" {
				removed[l.lang] = append(removed[l.lang], l.leaf)
			}
		}
	}
	for lang, gone := range removed {
		e.remove(lang, gone)
	}
	// The order of a block's editions is unspecified.
	slices.SortStableFunc(added, func(a, b addition) int { return cmp.Compare(a.lang, b.lang) })
	// The source comes last: a form added to it changes which form of another
	// language stands for the rest.
	var into *language
	at := model.LocaleID("")
	for _, a := range append(added, sources...) {
		state := cmp.Or(a.block.Properties[translationState(a.lang)], w.cfg.MarkTranslatedState)
		var err error
		if into == nil || a.lang != at {
			if into != nil {
				into.finish()
			}
			into, err = e.open(src, a.lang)
			at = a.lang
		}
		if err == nil {
			err = into.add(addressOf(a.block).place(), a.value, state)
		}
		if err != nil {
			return format.RefuseBlock("xcstrings", a.lang, a.block, err)
		}
	}
	if into != nil {
		into.finish()
	}
	return nil
}

// set gives a value of the file what its block says. The value keeps its state,
// unless this is its first text, or a tool set another state on the block.
func (w *Writer) set(l *leaf, value, state string) {
	was := l.state()
	if value != l.text() {
		l.set(value, w.cfg.MarkTranslatedState)
	}
	if state != "" && state != was {
		l.setState(state)
	}
}

// build makes a catalog of blocks alone.
func (w *Writer) build(blocks []*model.Block, props map[string]string) error {
	strs := object()
	root := object(
		&member{raw: `"sourceLanguage"`, value: stringNode(cmp.Or(props[propSourceLanguage], "en"))},
		&member{raw: `"strings"`, value: strs},
		&member{raw: `"version"`, value: stringNode(cmp.Or(props[propVersion], "1.0"))},
	)
	xcode.apply(root, "\n")
	root.prefix = ""
	byKey := map[string][]*model.Block{}
	for _, b := range blocks {
		if key, ok := b.Properties[propKey]; ok {
			byKey[key] = append(byKey[key], b)
		}
	}
	for key, of := range byKey {
		if err := w.apply(&entry{key: key, node: strs.put(xcode, key, object()), layout: xcode}, of); err != nil {
			return err
		}
	}
	var err error
	root.write(func(s string) {
		if err == nil {
			_, err = io.WriteString(w.Output, s)
		}
	}, nil)
	if err == nil {
		_, err = io.WriteString(w.Output, "\n")
	}
	return err
}

// entries passes a catalog through to out, and each of its entries through
// entry. It sees the document as bytes and holds one entry at a time.
type entries struct {
	out io.Writer
	// entry returns what to write for the entry at hand, given as written.
	entry func(raw string) (string, error)

	// Where the bytes written so far leave off. last is the latest string
	// outside an entry, which names the value that follows it.
	depth     int
	inString  bool
	escaped   bool
	inStrings bool // in the top-level "strings" object
	last      []byte
	space     []byte // the white space since the byte before it
	held      []byte // the entry being read, nil outside one

	// The entry at hand: its key, the white space before the key, and the layout
	// of the document around it.
	key    string
	outer  string
	layout layout
}

// Write implements io.Writer.
func (a *entries) Write(p []byte) (int, error) {
	from := 0 // the first byte of p neither written nor held
	for i, c := range p {
		if a.inString {
			if a.held == nil {
				a.last = append(a.last, c)
			}
			switch {
			case a.escaped:
				a.escaped = false
			case c == '\\':
				a.escaped = true
			case c == '"':
				a.inString = false
			}
			continue
		}
		if a.held == nil {
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				a.space = append(a.space, c)
				continue
			}
			a.lay(c)
		}
		switch c {
		case '"':
			a.inString = true
			if a.held == nil {
				a.last = append(a.last[:0], c)
			}
		case '{', '[':
			a.depth++
			switch {
			case a.depth == 2:
				a.inStrings = c == '{' && decodedString(a.last) == "strings"
			case a.depth == 3 && a.inStrings && c == '{':
				if _, err := a.out.Write(p[from:i]); err != nil {
					return from, err
				}
				from, a.key, a.held = i, decodedString(a.last), []byte{}
			}
		case '}', ']':
			a.depth--
			if a.depth == 2 && a.held != nil {
				a.held = append(a.held, p[from:i+1]...)
				from = i + 1
				entry, err := a.entry(string(a.held))
				if err == nil {
					_, err = io.WriteString(a.out, entry)
				}
				if err != nil {
					return i, err
				}
				a.held = nil
			}
		}
	}
	if a.held != nil {
		a.held = append(a.held, p[from:]...)
		return len(p), nil
	}
	if _, err := a.out.Write(p[from:]); err != nil {
		return from, err
	}
	return len(p), nil
}

// done says that the document is over.
func (a *entries) done() error {
	if a.held != nil {
		return errors.New("xcstrings writer: the document ends inside an entry")
	}
	return nil
}

// lay records the white space in front of c, a byte outside an entry and
// outside a string.
func (a *entries) lay(c byte) {
	white := string(a.space)
	a.space = a.space[:0]
	switch c {
	case '"':
		if i := strings.LastIndexByte(white, '\n'); i > 0 {
			white = white[i:]
		}
		a.outer = white
		// An entry stands two levels deep.
		line := strings.TrimPrefix(white, "\n")
		a.layout.unit = ""
		if line != white {
			a.layout.unit = line[:len(line)/2]
		}
	case ':':
		a.layout.colon = white
	case '{':
		a.layout.space = white
	}
}

// decodedString is the text of a JSON string as it stands in the file.
func decodedString(raw []byte) string {
	t, err := jsonscan.New(raw, scanPrefix).Next()
	if err != nil {
		return ""
	}
	return t.Value
}
