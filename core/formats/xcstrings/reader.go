package xcstrings

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/internal/jsonscan"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// Reader implements DataFormatReader for Apple String Catalog (.xcstrings)
// files.
//
// A catalog holds every language of a string. The reader makes one block of
// each string, or of each form of a string that varies, with the source text as
// its source and the value of every other language as a translation of it.
type Reader struct {
	format.BaseFormatReader
	cfg           *Config
	skeletonStore *format.SkeletonStore
	skelBuf       bytes.Buffer // coalesces skeleton text between refs
}

// Ensure Reader implements SkeletonStoreEmitter and StreamingReader.
var (
	_ format.SkeletonStoreEmitter = (*Reader)(nil)
	_ format.StreamingReader      = (*Reader)(nil)
)

// StreamingReader marks the bounded-memory per-entry streaming path.
func (r *Reader) StreamingReader() {}

// NewReader creates a new Apple String Catalog reader.
func NewReader() *Reader {
	cfg := &Config{}
	cfg.Reset()
	return &Reader{
		FormatName:        "xcstrings",
		FormatDisplayName: "Apple String Catalog",
		FormatMimeType:    "application/json",
		FormatExtensions:  []string{".xcstrings"},
		Cfg:               cfg,
		cfg:               cfg,
	}
}

// Signature returns detection metadata for this format.
func (r *Reader) Signature() format.FormatSignature {
	return format.FormatSignature{
		MIMETypes:  []string{"application/json"},
		Extensions: []string{".xcstrings"},
	}
}

// SetSkeletonStore sets the skeleton store. The reader then writes the document
// to it, with a ref to the block of each value in front of the value's bytes,
// and the writer puts the document together from those.
func (r *Reader) SetSkeletonStore(store *format.SkeletonStore) {
	r.skeletonStore = store
}

// Open opens a RawDocument for reading.
func (r *Reader) Open(ctx context.Context, doc *model.RawDocument) error {
	if doc == nil || doc.Reader == nil {
		return errors.New("xcstrings: nil document or reader")
	}
	r.Doc = doc
	return nil
}

// Close releases resources.
func (r *Reader) Close() error {
	if r.Doc != nil && r.Doc.Reader != nil {
		return r.Doc.Reader.Close()
	}
	return nil
}

// Read returns a channel of PartResults.
func (r *Reader) Read(ctx context.Context) <-chan model.PartResult {
	return format.StreamParts(ctx, r.read)
}

// scan returns the tokens of a document.
func scan(rd io.Reader) tokens {
	return jsonscan.NewStream(bufio.NewReader(rd), scanPrefix).Next
}

// read reads the document twice: for the language and the version, which can
// stand after the strings, and for the strings, one entry at a time. A document
// it cannot read again it holds in memory, and so does a write without a
// skeleton store, which starts from the original's bytes.
func (r *Reader) read(ctx context.Context, ch chan<- model.PartResult) error {
	props := map[string]string{}
	var body io.Reader = safeio.DefaultBudget().Reader(r.Doc.Reader)
	first, ok := format.ReopenSource(r.Doc)
	if ok && r.skeletonStore != nil {
		first = safeio.DefaultBudget().Reader(first)
	} else {
		content, err := io.ReadAll(body)
		if err != nil {
			return fmt.Errorf("xcstrings: reading: %w", err)
		}
		first, body = bytes.NewReader(content), bytes.NewReader(content)
		if r.skeletonStore == nil {
			// Read only from here on, as safeio.NoCopyString asks.
			props[propOriginal] = safeio.NoCopyString(content)
		}
	}
	lang, version, err := header(scan(first))
	if err != nil {
		return err
	}
	src := model.LocaleID(lang)
	if src.IsEmpty() {
		src = r.Doc.SourceLocale
	}
	if src.IsEmpty() {
		src = model.LocaleEnglish
	}
	props[propSourceLanguage], props[propVersion] = lang, version

	layer := &model.Layer{
		ID:             "doc1",
		Name:           r.Doc.URI,
		Format:         "xcstrings",
		Locale:         src,
		Encoding:       r.Doc.Encoding,
		MimeType:       "application/json",
		IsMultilingual: true,
		Properties:     props,
	}
	if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerStart, Resource: layer}) {
		return ctx.Err()
	}
	if err := r.document(ctx, ch, scan(body), src); err != nil {
		return err
	}
	r.skelFlush()
	r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: layer})
	return nil
}

// The properties of the document.
const (
	propSourceLanguage = "xcstrings.sourceLanguage"
	propVersion        = "xcstrings.version"
	propOriginal       = "xcstrings.original"
)

// header reads the source language and the version of a catalog, and checks
// that the rest of the document is well formed.
func header(next tokens) (lang, version string, err error) {
	version = "1.0"
	err = document(next, nil, func(m *member) error {
		var into *string
		switch m.key {
		case "sourceLanguage":
			into = &lang
		case "version":
			into = &version
		case "strings":
			return next.object(nil, func(*member) error {
				_, err := next.value(0)
				return err
			})
		}
		v, err := next.value(0)
		if err != nil || into == nil {
			return err
		}
		if v.typ != jsonscan.String {
			return fmt.Errorf("xcstrings: %s is not a string", m.key)
		}
		*into = v.text
		return nil
	})
	return lang, version, err
}

// document walks the members of a catalog. fn reads the value of each, and out
// gets the bytes of everything else.
func document(next tokens, out func(string), fn func(*member) error) error {
	if err := next.object(out, fn); err != nil {
		return err
	}
	end, err := next()
	if err == nil && end.Type != jsonscan.EOF {
		err = unexpected(end)
	}
	if err == nil && out != nil {
		out(end.Prefix)
	}
	return err
}

// document reads the strings of the catalog.
func (r *Reader) document(ctx context.Context, ch chan<- model.PartResult, next tokens, src model.LocaleID) error {
	var blocks, notes int
	seen := map[string]int{} // the entries with each key
	return document(next, r.skelText, func(m *member) error {
		if m.key != "strings" {
			v, err := next.value(0)
			if err == nil {
				v.write(r.skelText, nil)
			}
			return err
		}
		return next.object(r.skelText, func(m *member) error {
			n, err := next.value(0)
			if err != nil {
				return err
			}
			e := &entry{key: m.key, node: n}
			if r.skeletonStore == nil {
				e.repeat = repeat(seen[e.key])
				seen[e.key]++
			}
			return r.entry(ctx, ch, e, src, &blocks, &notes)
		})
	})
}

// entry emits the blocks of one entry, then its skeleton.
func (r *Reader) entry(ctx context.Context, ch chan<- model.PartResult, e *entry, src model.LocaleID, blocks, notes *int) error {
	if err := e.check(); err != nil {
		return err
	}
	ids := map[*node]string{} // the block of each value
	bare := ""                // the block of a string without a value
	skip := e.extractionState() == "stale" && !r.cfg.ExtractStale ||
		!e.translatable() && !r.cfg.ExtractNonTranslatableContent()
	var texts []*text
	if !skip {
		texts = e.texts(src)
	}
	if err := e.checkTexts(texts); err != nil {
		return err
	}
	for _, t := range texts {
		*blocks++
		b := t.block("tu"+strconv.Itoa(*blocks), e, src)
		if t.leaf != nil {
			ids[t.leaf.unit.get("value")] = b.ID
		}
		for _, l := range t.langs {
			ids[l.unit.get("value")] = b.ID
		}
		if t.leaf == nil && len(t.langs) == 0 {
			bare = b.ID
		}
		if !r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: b}) {
			return ctx.Err()
		}
	}
	if len(texts) == 0 && e.comment() != "" && r.cfg.ExtractNonTranslatableContent() {
		*notes++
		if !r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: e.note(*notes, src)}) {
			return ctx.Err()
		}
	}
	e.node.write(func(s string) {
		r.skelText(s)
		if bare != "" && s == "{" {
			r.skelRef(bare, "")
			bare = ""
		}
	}, func(n *node) bool {
		id, ok := ids[n]
		if ok {
			r.skelText(n.prefix)
			r.skelRef(id, n.raw)
		}
		return ok
	})
	return nil
}

// block is the block of a text. A language with an empty value has no
// translation yet, and only the state recorded for it says that the file has a
// value.
func (t *text) block(id string, e *entry, src model.LocaleID) *model.Block {
	b := model.NewRunsBlock(id, runsFromValue(t.source))
	b.SourceLocale = src
	b.Translatable = e.translatable()
	t.at.address().apply(b, e.key, string(src))
	if t.leaf != nil && t.leaf.state() != "" {
		b.Properties[propState] = t.leaf.state()
	}
	if e.repeat != "" {
		b.Properties[propRepeat] = e.repeat
	}
	for _, l := range t.langs {
		lang := l.lang
		if s := l.text(); s != "" {
			b.SetTargetRuns(lang, runsFromValue(s))
			b.MarkNative(model.Variant(lang))
		}
		b.Properties[translationState(lang)] = l.state()
	}
	e.describe(b)
	return b
}

// describe records what the entry says about its string: the developer's
// comment as a note, and how Xcode came by it.
func (e *entry) describe(b *model.Block) {
	if s := e.extractionState(); s != "" {
		b.Properties[propExtractionState] = s
	}
	if s := e.comment(); s != "" {
		b.AddNote(&model.NoteAnnotation{Text: s, From: "developer", Annotates: "general"})
	}
}

// note is the block that carries the developer's comment on an entry without
// texts. It has the key as its source, is not translatable, and says in another
// property than a text which entry it belongs to, so the writer ignores it. Its
// id never collides with a text's.
func (e *entry) note(n int, src model.LocaleID) *model.Block {
	b := model.NewRunsBlock("tu-note"+strconv.Itoa(n), runsFromValue(e.key))
	b.Name = e.key
	b.Translatable = false
	b.SourceLocale = src
	b.Properties["xcstrings.entryKey"] = e.key
	e.describe(b)
	return b
}

// skelText appends text to the skeleton buffer if active.
func (r *Reader) skelText(s string) {
	if r.skeletonStore != nil {
		r.skelBuf.WriteString(s)
	}
}

// skelRef writes a reference to a block, and in front of it the bytes of the
// value it stands for: the block of a text that several languages have a value
// for is referred to once for each.
func (r *Reader) skelRef(id, raw string) {
	if r.skeletonStore == nil {
		return
	}
	r.skelFlush()
	r.skeletonStore.WriteOriginal(nil, []byte(raw))
	r.skeletonStore.WriteRef(id)
}

// skelFlush writes any remaining buffered text to the skeleton store.
func (r *Reader) skelFlush() {
	if r.skeletonStore != nil && r.skelBuf.Len() > 0 {
		r.skeletonStore.WriteText(r.skelBuf.Bytes())
		r.skelBuf.Reset()
	}
}

func (r *Reader) emit(ctx context.Context, ch chan<- model.PartResult, part *model.Part) bool {
	select {
	case ch <- model.PartResult{Part: part}:
		return true
	case <-ctx.Done():
		return false
	}
}
