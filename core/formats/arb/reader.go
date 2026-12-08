package arb

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/internal/jsonscan"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// Reader implements DataFormatReader for Flutter Application Resource Bundle
// (.arb) files.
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

// StreamingReader marks the bounded-memory two-pass path (see readStreaming).
func (r *Reader) StreamingReader() {}

// scanMetadata is the bounded pass-1 pre-scan: it walks the JSON with a decoder
// collecting only the (O(messages)) metadata (locale, message key order, and
// the @<id> descriptions / placeholder hints) without retaining any message
// value. It mirrors parseCatalog minus the value bodies.
func scanMetadata(rd io.Reader) (locale string, keyOrder []string, descriptions map[string]string, hints map[string][]placeholderHint, limits map[string]int, err error) {
	dec := json.NewDecoder(rd)
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return "", nil, nil, nil, nil, fmt.Errorf("arb: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return "", nil, nil, nil, nil, fmt.Errorf("arb: expected object at top level, got %v", tok)
	}
	descriptions = make(map[string]string)
	hints = make(map[string][]placeholderHint)
	limits = make(map[string]int)
	seen := make(map[string]bool)
	for dec.More() {
		key, e := readKey(dec)
		if e != nil {
			return "", nil, nil, nil, nil, e
		}
		switch {
		case key == "@@locale":
			s, e := readString(dec)
			if e != nil {
				return "", nil, nil, nil, nil, fmt.Errorf("arb: @@locale: %w", e)
			}
			locale = s
		case strings.HasPrefix(key, "@@"):
			if e := skipValue(dec); e != nil {
				return "", nil, nil, nil, nil, fmt.Errorf("arb: skip %q: %w", key, e)
			}
		case strings.HasPrefix(key, "@"):
			id := key[1:]
			attrs, e := parseAttributes(dec)
			if e != nil {
				return "", nil, nil, nil, nil, fmt.Errorf("arb: %q: %w", key, e)
			}
			if attrs.description != "" {
				descriptions[id] = attrs.description
			}
			if len(attrs.placeholders) > 0 {
				hints[id] = attrs.placeholders
			}
			if attrs.maxLength > 0 {
				limits[id] = attrs.maxLength
			}
		default:
			// A translatable message: record its order, validate the value is a
			// string (as parseCatalog does), but do not retain it.
			if _, e := readString(dec); e != nil {
				return "", nil, nil, nil, nil, fmt.Errorf("arb: resource %q: %w", key, e)
			}
			if !seen[key] {
				seen[key] = true
				keyOrder = append(keyOrder, key)
			}
		}
	}
	return locale, keyOrder, descriptions, hints, limits, nil
}

// readStreaming runs the bounded two-pass. Returns false (without consuming
// doc.Reader) for a non-file input so the caller falls back to the buffered
// walk; true once it has handled the document.
func (r *Reader) readStreaming(ctx context.Context, ch chan<- model.PartResult) bool {
	f, ok := format.ReopenSource(r.Doc)
	if !ok {
		return false
	}
	locale, _, descriptions, hints, limits, err := scanMetadata(safeio.DefaultBudget().Reader(f))
	if err != nil {
		ch <- model.PartResult{Error: err}
		return true
	}

	loc := model.LocaleID(locale)
	if loc.IsEmpty() {
		loc = r.Doc.SourceLocale
	}
	if loc.IsEmpty() {
		loc = model.LocaleEnglish
	}
	layer := &model.Layer{
		ID:         "doc1",
		Name:       r.Doc.URI,
		Format:     "arb",
		Locale:     loc,
		Encoding:   r.Doc.Encoding,
		MimeType:   "application/json",
		Properties: map[string]string{"arb.locale": locale},
	}
	if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerStart, Resource: layer}) {
		return true
	}

	ss := jsonscan.NewStream(bufio.NewReader(safeio.DefaultBudget().Reader(r.Doc.Reader)), scanPrefix)
	if r.streamWalkTop(ctx, ch, ss, loc, descriptions, hints, limits) {
		r.skelFlush()
	}
	r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: layer})
	return true
}

// streamWalkTop walks the flat top-level object from the streaming scanner,
// mirroring skeletonTop but building and emitting each block inline (from the
// scanned value + the pass-1 metadata) and standing a ref in for its value.
// Returns true on success (skeleton should be flushed).
func (r *Reader) streamWalkTop(ctx context.Context, ch chan<- model.PartResult, ss *jsonscan.StreamScanner, loc model.LocaleID, descriptions map[string]string, hints map[string][]placeholderHint, limits map[string]int) bool {
	tok, err := ss.Next()
	if err != nil {
		ch <- model.PartResult{Error: fmt.Errorf("arb: %w", err)}
		return false
	}
	if tok.Type != jsonscan.ObjectStart {
		r.skelToken(tok)
		return true
	}
	r.skelToken(tok) // {
	counter := 0
	for {
		tok, err := ss.Next()
		if err != nil {
			ch <- model.PartResult{Error: fmt.Errorf("arb: %w", err)}
			return false
		}
		switch tok.Type {
		case jsonscan.EOF:
			return true
		case jsonscan.ObjectEnd:
			r.skelToken(tok) // }
			// Trailing whitespace after the top-level object rides on the EOF
			// token's prefix (mirrors emitSkeleton).
			if eof, e := ss.Next(); e == nil && eof.Type == jsonscan.EOF {
				r.skelText(eof.Prefix)
			}
			return true
		case jsonscan.Comma:
			r.skelToken(tok)
		case jsonscan.String:
			key := tok.Value
			r.skelToken(tok) // key
			colon, cerr := ss.Next()
			if cerr != nil {
				ch <- model.PartResult{Error: fmt.Errorf("arb: %w", cerr)}
				return false
			}
			r.skelToken(colon) // :
			val, verr := ss.Next()
			if verr != nil {
				ch <- model.PartResult{Error: fmt.Errorf("arb: %w", verr)}
				return false
			}
			if !strings.HasPrefix(key, "@") && val.Type == jsonscan.String {
				counter++
				res := &resource{id: key, value: val.Value, raw: val.Raw, description: descriptions[key], placeholders: hints[key], maxLength: limits[key]}
				block := r.blockFor(res, loc, counter)
				if !r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block}) {
					return false
				}
				r.skelText(val.Prefix)
				r.skelRef(block.ID)
			} else if key != "@@locale" || !r.skelLocale(val) {
				// "@<id>" / "@@<global>" / unexpected: copy the value verbatim.
				r.copyValueStream(ss, val)
			}
		default:
			r.skelToken(tok)
		}
	}
}

// copyValueStream copies a value whose first token has already been read to the
// skeleton verbatim; for an object/array it consumes the balanced remainder.
func (r *Reader) copyValueStream(ss *jsonscan.StreamScanner, first jsonscan.Token) {
	r.skelToken(first)
	if first.Type != jsonscan.ObjectStart && first.Type != jsonscan.ArrayStart {
		return
	}
	depth := 1
	for depth > 0 {
		t, err := ss.Next()
		if err != nil || t.Type == jsonscan.EOF {
			return
		}
		r.skelToken(t)
		switch t.Type {
		case jsonscan.ObjectStart, jsonscan.ArrayStart:
			depth++
		case jsonscan.ObjectEnd, jsonscan.ArrayEnd:
			depth--
		}
	}
}

// NewReader creates a new ARB reader.
func NewReader() *Reader {
	cfg := &Config{}
	cfg.Reset()
	return &Reader{
		FormatName:        "arb",
		FormatDisplayName: "Flutter ARB",
		FormatMimeType:    "application/json",
		FormatExtensions:  []string{".arb"},
		Cfg:               cfg,
		cfg:               cfg,
	}
}

// Signature returns detection metadata for this format.
func (r *Reader) Signature() format.FormatSignature {
	return format.FormatSignature{
		MIMETypes:  []string{"application/json"},
		Extensions: []string{".arb"},
	}
}

// SetSkeletonStore sets the skeleton store for streaming skeleton output. When
// set, the reader emits a byte-exact skeleton (every structural byte as Text,
// each translatable message value as a Ref) instead of stashing the original
// document bytes on the layer.
func (r *Reader) SetSkeletonStore(store *format.SkeletonStore) {
	r.skeletonStore = store
}

// skelText appends text to the skeleton buffer if active.
func (r *Reader) skelText(s string) {
	if r.skeletonStore != nil {
		r.skelBuf.WriteString(s)
	}
}

// skelRef flushes buffered text and writes a block reference to the skeleton store.
func (r *Reader) skelRef(id string) {
	if r.skeletonStore != nil {
		if r.skelBuf.Len() > 0 {
			r.skeletonStore.WriteText(r.skelBuf.Bytes())
			r.skelBuf.Reset()
		}
		r.skeletonStore.WriteRef(id)
	}
}

// skelToken appends a token's prefix and raw bytes to the skeleton buffer.
func (r *Reader) skelToken(tok jsonscan.Token) {
	if r.skeletonStore != nil {
		r.skelBuf.WriteString(tok.Prefix)
		r.skelBuf.WriteString(tok.Raw)
	}
}

// skelLocale writes the value of "@@locale" as a language entry between its
// quotes, so a writer for another locale writes that locale's name there
// (Writer.renderLang). A value spelled with escapes is left to the caller to
// copy verbatim, and skelLocale reports false.
func (r *Reader) skelLocale(tok jsonscan.Token) bool {
	if tok.Type != jsonscan.String || tok.Raw != `"`+tok.Value+`"` {
		return false
	}
	if r.skeletonStore != nil {
		r.skelBuf.WriteString(tok.Prefix)
		r.skelBuf.WriteString(`"`)
		r.skelFlush()
		r.skeletonStore.WriteLang(tok.Value)
		r.skelBuf.WriteString(`"`)
	}
	return true
}

// skelFlush writes any remaining buffered text to the skeleton store.
func (r *Reader) skelFlush() {
	if r.skeletonStore != nil && r.skelBuf.Len() > 0 {
		r.skeletonStore.WriteText(r.skelBuf.Bytes())
		r.skelBuf.Reset()
	}
}

// Open opens a RawDocument for reading.
func (r *Reader) Open(ctx context.Context, doc *model.RawDocument) error {
	if doc == nil || doc.Reader == nil {
		return errors.New("arb: nil document or reader")
	}
	r.Doc = doc
	return nil
}

// Read returns a channel of PartResults.
func (r *Reader) Read(ctx context.Context) <-chan model.PartResult {
	return format.StreamParts(ctx, func(ctx context.Context, ch chan<- model.PartResult) error {
		r.readContent(ctx, ch)
		return nil
	})
}

func (r *Reader) readContent(ctx context.Context, ch chan<- model.PartResult) {
	// Streaming path: a same-format skeleton round-trip with validation off over
	// a re-openable file. It reads via the streaming scanner, so it never holds
	// the whole document or the message values: only the (O(messages)) metadata
	// the pre-scan collects.
	if r.skeletonStore != nil && r.ValidationMode() == format.ValidationOff {
		if r.readStreaming(ctx, ch) {
			return
		}
	}

	// Bound the whole-input read with the shared safeio byte budget so an
	// unbounded/oversized stream fails with a typed error (identical limit
	// across CLI/server/WASM; see core/safeio).
	content, err := io.ReadAll(safeio.DefaultBudget().Reader(r.Doc.Reader))
	if err != nil {
		ch <- model.PartResult{Error: fmt.Errorf("arb: reading: %w", err)}
		return
	}
	bom, content := format.SplitBOM(content)
	r.skelText(string(bom))

	cat, err := parseCatalog(content)
	if err != nil {
		ch <- model.PartResult{Error: err}
		return
	}

	// ARB is monolingual: the file's locale comes from "@@locale", falling back
	// to the document's declared source locale, then English. The message value
	// is treated as content in this locale.
	locale := model.LocaleID(cat.locale)
	if locale.IsEmpty() {
		locale = r.Doc.SourceLocale
	}
	if locale.IsEmpty() {
		locale = model.LocaleEnglish
	}

	layer := &model.Layer{
		ID:       "doc1",
		Name:     r.Doc.URI,
		Format:   "arb",
		Locale:   locale,
		Encoding: r.Doc.Encoding,
		MimeType: "application/json",
		Properties: map[string]string{
			"arb.locale": cat.locale,
		},
	}
	// Preserve the original document bytes so the writer can produce
	// byte-faithful output, splicing only changed values. The view shares
	// content's backing array (safeio.NoCopyString states the contract);
	// content is only read from here on.
	//
	// When a skeleton store is wired (the kapi merge path) the writer rebuilds
	// the document from the skeleton instead, so we skip the original-bytes
	// property, mirroring the native JSON reader.
	if r.skeletonStore == nil {
		layer.Properties["arb.original"] = safeio.NoCopyString(content)
	}

	if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerStart, Resource: layer}) {
		return
	}

	// The skeleton stands a ref in for each message value, so the writer
	// re-encodes it; each value keeps the spelling the file gives it, which
	// the writer writes back while the value is unchanged.
	var tokens []jsonscan.Token
	if r.skeletonStore != nil {
		if tokens, err = jsonscan.New(content, scanPrefix).Scan(); err == nil {
			rawValues(tokens, cat.resources)
		}
	}

	// Build a key→block-ID map so the skeleton token walk can emit the same
	// "tu<n>" IDs the catalog walk assigns. Message keys are emitted in
	// cat.keyOrder (document order), so both walks agree on the counter.
	blockIDByKey := make(map[string]string, len(cat.keyOrder))
	blockCounter := 0
	for _, key := range cat.keyOrder {
		res := cat.resources[key]
		blockCounter++
		block := r.blockFor(res, locale, blockCounter)
		blockIDByKey[key] = block.ID
		if !r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block}) {
			return
		}
	}

	// Emit the byte-exact skeleton: a token walk that writes every structural
	// byte verbatim and stands a Ref in for each translatable message value.
	if r.skeletonStore != nil && tokens != nil {
		r.emitSkeleton(tokens, blockIDByKey)
	}

	r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: layer})
}

// emitSkeleton walks the document's token stream (mirroring rewrite.go's
// walkTop) and streams a byte-exact skeleton to the store. Every token's
// prefix+raw bytes are written as skeleton Text, except each translatable
// message value, where a Ref to the value's block stands in for its serialized
// bytes. Non-translatable keys ("@<id>" attribute objects and "@@<global>"
// metadata) and all structure/whitespace become Text.
//
// The caller tokenizes the document; on a tokenizer error it emits no skeleton
// and the writer's EntriesWritten check (used by the merge wiring) lets the
// caller fall back to the non-skeleton writer. A file parseCatalog accepted
// always tokenizes.
func (r *Reader) emitSkeleton(tokens []jsonscan.Token, blockIDByKey map[string]string) {
	pos := 0
	r.skeletonTop(tokens, &pos, blockIDByKey)
	// Trailing whitespace lives on the EOF token's prefix.
	if pos < len(tokens) && tokens[pos].Type == jsonscan.EOF {
		r.skelText(tokens[pos].Prefix)
	}
	r.skelFlush()
}

// rawValues records, on each message resource, its value as the document's
// tokens spell it. A key written twice takes the spelling of its last
// occurrence, as its value does.
func rawValues(tokens []jsonscan.Token, resources map[string]*resource) {
	if len(tokens) == 0 || tokens[0].Type != jsonscan.ObjectStart {
		return
	}
	depth := 0
	for i := 0; i < len(tokens); i++ {
		switch tokens[i].Type {
		case jsonscan.ObjectStart, jsonscan.ArrayStart:
			depth++
		case jsonscan.ObjectEnd, jsonscan.ArrayEnd:
			depth--
		case jsonscan.String:
			if depth != 1 || i+2 >= len(tokens) || tokens[i+1].Type != jsonscan.Colon || tokens[i+2].Type != jsonscan.String {
				continue
			}
			if res, ok := resources[tokens[i].Value]; ok && !strings.HasPrefix(tokens[i].Value, "@") {
				res.raw = tokens[i+2].Raw
			}
			i += 2
		}
	}
}

// skeletonTop walks the flat top-level object, emitting skeleton entries.
func (r *Reader) skeletonTop(tokens []jsonscan.Token, pos *int, blockIDByKey map[string]string) {
	if *pos >= len(tokens) || tokens[*pos].Type != jsonscan.ObjectStart {
		// Not the expected shape: copy whatever remains verbatim so the
		// skeleton still reproduces the bytes (the writer would then emit no
		// refs, equivalent to the original).
		for *pos < len(tokens) && tokens[*pos].Type != jsonscan.EOF {
			r.skelToken(tokens[*pos])
			*pos++
		}
		return
	}
	r.skelToken(tokens[*pos]) // {
	*pos++
	for *pos < len(tokens) {
		tok := tokens[*pos]
		switch tok.Type {
		case jsonscan.ObjectEnd:
			r.skelToken(tok)
			*pos++
			return
		case jsonscan.Comma:
			r.skelToken(tok)
			*pos++
			continue
		case jsonscan.String:
			key := tok.Value
			r.skelToken(tok) // key
			*pos++
			// Colon.
			if *pos < len(tokens) && tokens[*pos].Type == jsonscan.Colon {
				r.skelToken(tokens[*pos])
				*pos++
			}
			if id, ok := blockIDByKey[key]; ok && !strings.HasPrefix(key, "@") {
				// Translatable message value: stand a Ref in for it.
				r.skeletonRefValue(tokens, pos, id)
			} else if key == "@@locale" && *pos < len(tokens) && r.skelLocale(tokens[*pos]) {
				*pos++
			} else {
				// "@<id>" / "@@<global>" / unknown key: copy its value verbatim.
				r.skeletonCopyValue(tokens, pos)
			}
		default:
			// Unexpected token at object level: copy verbatim.
			r.skelToken(tok)
			*pos++
		}
	}
}

// skeletonRefValue writes a Ref for a string message value (its prefix as Text,
// then the Ref in place of the raw quoted bytes). A non-string value (invalid
// ARB) is copied verbatim defensively.
func (r *Reader) skeletonRefValue(tokens []jsonscan.Token, pos *int, blockID string) {
	if *pos < len(tokens) && tokens[*pos].Type == jsonscan.String {
		r.skelText(tokens[*pos].Prefix)
		r.skelRef(blockID)
		*pos++
		return
	}
	r.skeletonCopyValue(tokens, pos)
}

// skeletonCopyValue copies an arbitrary JSON value (scalar/object/array) to the
// skeleton verbatim, keeping nested structure balanced.
func (r *Reader) skeletonCopyValue(tokens []jsonscan.Token, pos *int) {
	if *pos >= len(tokens) {
		return
	}
	tok := tokens[*pos]
	switch tok.Type {
	case jsonscan.ObjectStart, jsonscan.ArrayStart:
		r.skelToken(tok)
		*pos++
		depth := 1
		for depth > 0 && *pos < len(tokens) {
			t := tokens[*pos]
			if t.Type == jsonscan.EOF {
				return
			}
			r.skelToken(t)
			*pos++
			switch t.Type {
			case jsonscan.ObjectStart, jsonscan.ArrayStart:
				depth++
			case jsonscan.ObjectEnd, jsonscan.ArrayEnd:
				depth--
			}
		}
	default:
		r.skelToken(tok)
		*pos++
	}
}

// blockFor builds a Block for one ARB resource. The message value is carried as
// source content: ICU arguments as placeholder runs, and a plural or select as
// a plural or select run with its branches (see icu.go). A message holding a
// plural or select records the value it was read from, which the writer
// writes the structure's syntax from. The sibling "@<id>" description becomes
// a developer note.
func (r *Reader) blockFor(res *resource, locale model.LocaleID, counter int) *model.Block {
	msg := readMessage(res.value)
	runs := msg.runs

	block := model.NewRunsBlock("tu"+strconv.Itoa(counter), runs)
	block.Name = res.id
	block.SourceLocale = locale
	block.Properties["arb.key"] = res.id
	if res.maxLength > 0 {
		block.DisplayHint = &model.DisplayHint{MaxLength: res.maxLength}
	}
	if len(msg.shapes) > 0 {
		block.Properties[propMessage] = res.value
	}
	if res.raw != "" && res.raw != encodeJSONString(res.value) {
		block.Properties[propRaw] = res.raw
	}

	if r.cfg.DescriptionNotes {
		if res.description != "" {
			block.AddNote(&model.NoteAnnotation{
				Text:      res.description,
				From:      "developer",
				Annotates: "general",
			})
		}
		// Per-placeholder example/description hints become additional developer
		// notes (in document order). The placeholders' structural fields (type,
		// format, …) are not surfaced. They stay in the byte-faithful skeleton.
		for _, ph := range res.placeholders {
			if text := placeholderNoteText(ph); text != "" {
				block.AddNote(&model.NoteAnnotation{
					Text:      text,
					From:      "developer",
					Annotates: "general",
				})
			}
		}
	}

	return block
}

// placeholderNoteText renders a placeholder's example/description hint as a
// single developer-note line, e.g. "count: number of items (example: 42)".
// It returns "" when the placeholder carries neither a description nor an
// example (so the reader emits no note for it).
func placeholderNoteText(ph placeholderHint) string {
	if ph.description == "" && ph.example == "" {
		return ""
	}
	text := ph.name
	if ph.description != "" {
		text += ": " + ph.description
	}
	if ph.example != "" {
		text += " (example: " + ph.example + ")"
	}
	return text
}

func (r *Reader) emit(ctx context.Context, ch chan<- model.PartResult, part *model.Part) bool {
	select {
	case ch <- model.PartResult{Part: part}:
		return true
	case <-ctx.Done():
		return false
	}
}

// Close releases resources.
func (r *Reader) Close() error {
	if r.Doc != nil && r.Doc.Reader != nil {
		return r.Doc.Reader.Close()
	}
	return nil
}
