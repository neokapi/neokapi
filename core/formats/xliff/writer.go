package xliff

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"golang.org/x/text/encoding"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/xmlesc"
)

// Writer implements DataFormatWriter for XLIFF 1.2 files.
type Writer struct {
	format.BaseFormatWriter
	cfg           *Config
	skeletonStore *format.SkeletonStore
	parts         []*model.Part
	blocks        []*model.Block
	sourceLang    model.LocaleID
	targetLang    model.LocaleID
	fileName      string
	// outCharset is the charset the document is written in, settled when
	// the skeleton write begins (outputCharset).
	outCharset string
}

// Ensure Writer implements SkeletonStoreConsumer.
var _ format.SkeletonStoreConsumer = (*Writer)(nil)

// NewWriter creates a new XLIFF 1.2 writer with default config.
func NewWriter() *Writer {
	cfg := &Config{}
	cfg.Reset()
	return &Writer{
		FormatName:  "xliff",
		Interchange: true,
		cfg:         cfg,
	}
}

// SetConfig replaces the writer's config, used to enable
// OkapiCompatConfig flags from parity tests.
func (w *Writer) SetConfig(cfg *Config) {
	if cfg != nil {
		w.cfg = cfg
	}
}

// WriterConfig implements format.WriterConfigurable, exposing the
// writer's xliff Config so the parity harness (and CLI introspection,
// recipe loading) can apply OkapiCompatConfig flags via ApplyMap.
func (w *Writer) WriterConfig() format.DataFormatConfig {
	if w.cfg == nil {
		w.cfg = &Config{}
		w.cfg.Reset()
	}
	return w.cfg
}

// okapiCompat returns the writer's OkapiCompatConfig (zero value if
// the writer was constructed without a config).
func (w *Writer) okapiCompat() OkapiCompatConfig {
	if w.cfg == nil {
		return OkapiCompatConfig{}
	}
	return w.cfg.OkapiCompat
}

// transUnitsWithoutSourceTarget returns a position-indexed bitmask:
// out[i] is true when the i-th trans-unit (in document order, matching
// w.blocks order) had no `<target>` element in the source. Indexing by
// position rather than by ID is required because XLIFF allows duplicate
// trans-unit ids across the document (SF-12-Test03 has two trans-units
// with id="1"), and the strip rule must apply per-occurrence based on
// each trans-unit's own source target presence, not on whether ANY
// trans-unit with that id had a target.
//
// Used by the StripApprovedWhenNoSourceTarget post-process. The reader
// sets the `xliff:target-attrs` annotation only when a `<target>` was
// present; absence of the annotation signals "strip approved here".
func (w *Writer) transUnitsWithoutSourceTarget() []bool {
	out := make([]bool, 0, len(w.blocks))
	for _, block := range w.blocks {
		if block == nil {
			out = append(out, false)
			continue
		}
		if _, ok := block.Anno("xliff:target-attrs"); !ok {
			out = append(out, true)
		} else {
			out = append(out, false)
		}
	}
	return out
}

// transUnitsWithDivergentSegSource returns a position-indexed bitmask:
// out[i] is true when the i-th trans-unit (in document order, matching
// w.blocks order) carries the `xliff:divergent-segsource` annotation
// the reader sets when it dropped a `<seg-source>` whose content
// disagreed with `<source>`. Used by the seg-source unwrap post-process
// to drop the literal seg-source bytes that still come through from the
// skeleton.
func (w *Writer) transUnitsWithDivergentSegSource() []bool {
	out := make([]bool, 0, len(w.blocks))
	for _, block := range w.blocks {
		if block == nil {
			out = append(out, false)
			continue
		}
		_, ok := block.Anno("xliff:divergent-segsource")
		out = append(out, ok)
	}
	return out
}

// encoderForOkapiCompat returns the `golang.org/x/text` Encoder the
// writer should use to drive okapi-compat encoding-conditional entity
// escaping, or nil to disable escaping. Returns non-nil when both the
// EscapeBeyondLatin1AsEntities flag is on AND the source declared a
// non-UTF-8 encoding (recorded by the reader in the layer's
// `xliff:source-encoding` property).
//
// Mirrors okapi XMLEncoder.setOptions (XMLEncoder.java:101-110): the
// encoder is only constructed when output encoding is non-UTF-8/16,
// and the encoder's canEncode determines per-char whether to escape.
func (w *Writer) encoderForOkapiCompat() *encoding.Encoder {
	if !w.okapiCompat().EscapeBeyondLatin1AsEntities {
		return nil
	}
	for _, part := range w.parts {
		if part.Type != model.PartLayerStart {
			continue
		}
		layer, ok := part.Resource.(*model.Layer)
		if !ok || layer == nil {
			continue
		}
		if name, ok := layer.Properties["xliff:source-encoding"]; ok {
			return encoderForCharset(name)
		}
	}
	return nil
}

// documentCharset names the charset the reader read the document in when it
// is not UTF-8 (the layer's `xliff:source-encoding`), and is empty otherwise.
func (w *Writer) documentCharset() string {
	for _, part := range w.parts {
		if part.Type != model.PartLayerStart {
			continue
		}
		if layer, ok := part.Resource.(*model.Layer); ok && layer != nil {
			return layer.Properties["xliff:source-encoding"]
		}
	}
	return ""
}

// outputCharset names the charset the document is written in, and reports
// whether the writer encodes it itself rather than the output chain the
// base writer wraps around the output.
//
// A charset the run or the output options name wins: the chain encodes
// in it. With neither naming one other than UTF-8, the document is
// written in the charset it was read in, so a document declared
// windows-1252 comes back in windows-1252 (#3906); `output.encoding:
// UTF-8` asks for UTF-8 instead. Under an okapi-compat flag the document
// is written in UTF-8 and declared so, and the flags shape the rest.
func (w *Writer) outputCharset() (name string, encodeHere bool) {
	if enc := w.EffectiveOutputOptions().Encoding; !isUTF8(enc) {
		return enc, false
	}
	if w.OutputOpts.Encoding == "" && w.keepsSpelling() {
		if doc := w.documentCharset(); doc != "" {
			return doc, true
		}
	}
	return "UTF-8", false
}

// renderOpts gives the options the writer renders an edited element with.
// A character the output charset cannot hold is written as a character
// reference, which XML 1.0 allows wherever the writer renders text
// (section 4.1), as Okapi's XMLEncoder does.
func (w *Writer) renderOpts() renderOpts {
	enc := w.encoderForOkapiCompat()
	if enc == nil {
		enc = encoderForCharset(w.outCharset)
	}
	return renderOpts{
		EncodableAs:     enc,
		StripCREntities: w.okapiCompat().StripCDataCREntities,
		KeepSpelling:    w.keepsSpelling(),
	}
}

// SetSkeletonStore sets the skeleton store for byte-exact output.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
	w.skeletonStore = store
}

// Write consumes Parts from a channel and writes XLIFF 1.2 output.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-parts:
			if !ok {
				if w.skeletonStore != nil {
					return w.writeFromSkeleton()
				}
				return w.flush()
			}
			w.parts = append(w.parts, part)
			if part.Type == model.PartBlock {
				if block, ok := part.Resource.(*model.Block); ok {
					w.blocks = append(w.blocks, block)
				}
			}
			if part.Type == model.PartLayerStart {
				if layer, ok := part.Resource.(*model.Layer); ok {
					w.sourceLang = layer.Locale
					w.fileName = layer.Name
					if tl, ok := layer.Properties["target-language"]; ok {
						w.targetLang = model.LocaleID(tl)
					}
				}
			}
		}
	}
}

// writeFromSkeleton reads skeleton entries and fills in block content.
// The return value is named so the deferred post-process flush can
// surface a failed terminal Write (e.g. disk full / broken pipe)
// instead of dropping it and reporting success on a truncated file.
func (w *Writer) writeFromSkeleton() (retErr error) {
	if err := w.skeletonStore.Flush(); err != nil {
		return fmt.Errorf("xliff writer: flush skeleton: %w", err)
	}

	targetLang := w.targetLang
	if !w.Locale.IsEmpty() {
		targetLang = w.Locale
	}

	// injectLang is what we write into synthesized <target xml:lang="…">
	// and into the <file target-language="…"> patch. okapi keeps the
	// file's existing target-language verbatim on round-trip, even when
	// the runtime target differs, so prefer the file's target-language
	// when present and fall back to the writer locale otherwise.
	injectLang := w.targetLang
	if injectLang.IsEmpty() {
		injectLang = targetLang
	}
	if w.okapiCompat().LowercaseLangSubtag {
		injectLang = model.LocaleID(canonicalBCP47(string(injectLang)))
	}

	// The whole output is buffered and reaches the real output once every
	// unit is written, so a unit the writer refuses leaves nothing behind.
	// The okapi-compat post-processing passes rewrite the buffer first.
	compat := w.okapiCompat()
	charset, encodeHere := w.outputCharset()
	w.outCharset = charset
	readIn := readCharset(w.documentCharset())
	finalOut := w.Output
	postBuf := &bytes.Buffer{}
	w.Output = postBuf
	defer func() {
		w.Output = finalOut
		if retErr != nil {
			// Nothing of a document the writer refused reaches the output.
			return
		}
		rewritten := postBuf.Bytes()
		if compat.UnwrapSingleSegMrk {
			rewritten = unwrapSingleSegMrkWhenSourceDiffers(rewritten, w.transUnitsWithDivergentSegSource())
		}
		if compat.StripAltTransSegSource {
			rewritten = stripAltTransSegSource(rewritten)
		}
		if compat.HoistAltTransNotes {
			rewritten = hoistAltTransNotes(rewritten)
		}
		if compat.ReorderHeaderToolToEnd {
			rewritten = reorderHeaderToolToEnd(rewritten)
		}
		if compat.StripApprovedWhenNoSourceTarget {
			rewritten = stripApprovedFromTransUnits(rewritten, w.transUnitsWithoutSourceTarget())
		}
		if !sameCharset(readIn, charset) {
			rewritten = withDeclaredEncoding(rewritten, charset)
		}
		if encodeHere {
			encoded, err := encodeIn(rewritten, charset)
			if err != nil {
				retErr = err
				return
			}
			rewritten = encoded
		}
		// Surface a failed terminal write.
		if _, err := finalOut.Write(rewritten); err != nil {
			retErr = fmt.Errorf("xliff writer: flush output: %w", err)
		}
	}()

	// Wrap output to inject `target-language="..."` into the first
	// `<file ...>` start tag if the source didn't have one. okapi's
	// xliff writer emits target-language regardless of source presence,
	// so this keeps native canonical-equal on round-trip.
	out := newFileTagInjector(w.Output, string(injectLang))

	// asRead holds the bytes the reader read for the next ref, from the
	// SkeletonOriginal entry before it. A unit nothing edited is written from
	// them (#3906); see sourceAsRead and targetAsRead for what counts as an
	// edit. A skeleton from a build that recorded none leaves haveAsRead false,
	// and every unit is rendered from its parsed body.
	var asRead []byte
	haveAsRead := false
	replay := w.replaysAsRead()

	for {
		entry, err := w.skeletonStore.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("xliff writer: read skeleton: %w", err)
		}
		switch entry.Type {
		case format.SkeletonText:
			data := entry.Data
			compat := w.okapiCompat()
			if compat.StripTransUnitApprovedAttr || compat.StripPhaseDateAttr {
				data = applySkeletonAttrStripping(data, compat)
			}
			if _, err := out.Write(data); err != nil {
				return err
			}
		case format.SkeletonOriginal:
			_, asRead, haveAsRead = format.DecodeSkeletonPair(entry.Data)
		case format.SkeletonRef:
			read, haveRead := asRead, haveAsRead && replay
			asRead, haveAsRead = nil, false
			refID := string(entry.Data)
			// Ref ID is "blockIdx:elemType"
			idxStr, refSuffix, ok := strings.Cut(refID, ":")
			if !ok {
				continue
			}
			blockIdx, err := strconv.Atoi(idxStr)
			if err != nil || blockIdx < 0 || blockIdx >= len(w.blocks) {
				continue
			}
			block := w.blocks[blockIdx]
			if err := format.CheckXMLBlock("xliff", block); err != nil {
				return err
			}
			elemType := refSuffix

			// A translation whose source segment an edit changed is written
			// with its state marked, whatever else it holds.
			review := elemType == "target" && targetNeedsReview(block, w.readTargetLocale(block))
			if haveRead && ((elemType == "source" && sourceAsRead(block)) ||
				(elemType == "target" && !review && targetAsRead(block))) {
				if _, err := out.Write(read); err != nil {
					return err
				}
				continue
			}

			var text string
			switch elemType {
			case "source":
				if text, err = w.sourceText(block); err != nil {
					return format.RefuseBlock("xliff", "", block, err)
				}
			case "seg-source":
				if text, err = w.segSourceText(block, read); err != nil {
					return format.RefuseBlock("xliff", "", block, err)
				}
			case "target":
				// elemPos for "target" now spans the FULL element
				// (open tag + content + close tag), not just inner
				// content. Re-emit the complete <target ...>...</target>
				// using stored attrs so empty/self-closing targets
				// (<target state="…" />) get a properly-nested
				// translated body instead of having content land
				// outside the element.
				if text, err = w.fullTargetElement(block, targetLang, injectLang, review); err != nil {
					return format.RefuseBlock("xliff", targetLang, block, err)
				}
			case "target-inject":
				// No <target> element existed in the source; synthesize a
				// complete one to hold the translation the writer was given
				// for its locale. A unit with no translation is written as it
				// was read. Okapi's merge writes the source into a new target
				// there (XLIFFSkeletonWriter.getContent); an unedited unit
				// keeps its bytes instead (#3906).
				if w.Locale.IsEmpty() || !block.HasTarget(targetLang) {
					continue
				}
				inj, err := w.targetText(block, targetLang)
				if err != nil {
					return format.RefuseBlock("xliff", targetLang, block, err)
				}
				// okapi emits "<target...>...</target>\n" right before
				// </trans-unit>, so the close tag stays on its own line.
				// The reader places this ref at the offset of `<` in
				// </trans-unit>; appending a trailing newline matches
				// okapi's whitespace exactly. xml:lang uses injectLang
				// (file's target-language preferred over writer locale)
				// to match okapi's "preserve declared target" rule.
				text = fmt.Sprintf("<target xml:lang=\"%s\">%s</target>\n",
					xmlesc.Attr(string(injectLang)), inj)
				if _, err := io.WriteString(out, text); err != nil {
					return err
				}
				continue
			case "target-inject-seg":
				// Same as target-inject but the trans-unit had a
				// <seg-source> with no sibling <target>: the new target
				// wraps each segment in <mrk mtype="seg" mid="…">
				// matching the seg-source mids, as okapi's does.
				if w.Locale.IsEmpty() || !block.HasTarget(targetLang) {
					continue
				}
				segs, base, err := w.pickTargetSegments(block, targetLang)
				if err != nil {
					return format.RefuseBlock("xliff", targetLang, block, err)
				}
				if len(segs) == 0 {
					continue
				}
				if base := contentSegments(base); len(base) > 1 && len(contentSegments(segs)) != len(base) {
					// One <mrk> is written per segment of the translation,
					// each paired with a source segment by its place.
					return format.RefuseBlock("xliff", targetLang, block, errSegmentsDiffer)
				}
				inj, err := wrapSegmentsAsMrk(segs, base)
				if err != nil {
					return format.RefuseBlock("xliff", targetLang, block, err)
				}
				text = fmt.Sprintf("<target xml:lang=\"%s\">%s</target>\n",
					xmlesc.Attr(string(injectLang)), inj)
				if _, err := io.WriteString(out, text); err != nil {
					return err
				}
				continue
			}

			// renderXliffRuns already escapes TextRun content and emits
			// inline-code wrappers, so write `text` verbatim here.
			if _, err := io.WriteString(out, text); err != nil {
				return err
			}
		}
	}
	return out.Flush()
}

// replaysAsRead reports whether the writer may write an unedited unit from the
// bytes the reader read. It may not while an okapi-compat flag changes how the
// writer spells content it renders (entity escapes for an encoding that cannot
// hold a character, CR entities dropped from CDATA): those flags ask for
// Okapi's spelling of every unit, edited or not.
func (w *Writer) replaysAsRead() bool {
	return w.encoderForOkapiCompat() == nil && !w.okapiCompat().StripCDataCREntities
}

// keepsSpelling reports whether the writer keeps the document's spelling in
// what it renders (renderOpts.KeepSpelling) and its declared charset
// (outputCharset). It does while no okapi-compat flag is set: the flags ask
// for Okapi's output, and the Okapi-parity configuration they make up writes
// rendered elements as Okapi spells them.
func (w *Writer) keepsSpelling() bool {
	return w.okapiCompat() == OkapiCompatConfig{}
}

// sourceAsRead reports whether the block's source is as the reader read it,
// so its `<source>` body can be written from the bytes read.
func sourceAsRead(block *model.Block) bool {
	a, ok := block.Anno("xliff:source-body")
	if !ok {
		return false
	}
	sa, ok := a.(*SourceBodyNativeAnnotation)
	return ok && sa.Content != nil && sourceBodyIsCurrent(sa, block)
}

// targetAsRead reports whether the block holds the translations the reader
// read and no other, so its `<target>` element can be written from the bytes
// read. The element as read is written whatever it held: an empty or
// self-closing target stays empty, because nothing supplied a translation for
// it. Filling it with the source, as Okapi's writer does for an entry with no
// translation, happens only on the rendering path, which a unit reaches when
// its translation was edited or a translation was supplied where the document
// had none.
func targetAsRead(block *model.Block) bool {
	var (
		readLoc model.LocaleID
		read    string
		held    bool
	)
	if a, ok := block.Anno("xliff:target-body"); ok {
		if ta, ok := a.(*TargetBodyNativeAnnotation); ok && ta.Content != nil {
			readLoc, read, held = ta.Locale, ta.TargetAsRead, true
		}
	}
	if held && read != "" && !block.HasTarget(readLoc) {
		// The translation the document held was removed.
		return false
	}
	for _, loc := range block.TargetLocales() {
		runs := block.TargetRuns(loc)
		if held && model.NormalizeLocale(loc) == model.NormalizeLocale(readLoc) {
			if model.RunsWitnessText(runs) != read || !targetSegmentsAsRead(block, loc) {
				return false
			}
			continue
		}
		if len(runs) > 0 {
			// A translation the document did not hold.
			return false
		}
	}
	return true
}

// targetSegmentsAsRead reports whether the translation's segments hold what
// the reader read into each of them, so that a translation with its text as
// read is also divided as read. An edit that moved a boundary and kept every
// word is written into the segments it names. Spans that no longer divide
// the runs say nothing about the division, and the text decides alone.
func targetSegmentsAsRead(block *model.Block, loc model.LocaleID) bool {
	seg := block.TargetSegmentation(loc)
	if seg == nil {
		return true
	}
	runs := block.TargetRuns(loc)
	if !model.SpansTile(seg.Spans, runs) {
		return true
	}
	for _, span := range seg.Spans {
		if span.Ignorable() {
			// The content between segments has no segment of its own; the
			// text comparison covers it.
			continue
		}
		nc := nativeFromBlock(block, targetSegNativeKey(loc, span.ID))
		if nc == nil {
			return false
		}
		if model.RunsEditText(span.Range.ExtractRuns(runs)) != model.RunsEditText(nativeToRuns(nc)) {
			return false
		}
	}
	return true
}

// fileTagInjector wraps an io.Writer to ensure the first `<file ...>`
// start tag in the stream carries a `target-language="..."` attribute.
// okapi's xliff writer always emits target-language; native preserves
// the source skeleton, so files without that attribute diverge from
// okapi's output on round-trip. The injector buffers bytes only while
// it is inside the opening `<file` tag, once the tag is emitted (or
// confirmed absent at EOF), bytes pass through directly.
type fileTagInjector struct {
	out        io.Writer
	targetLang string
	done       bool     // true once the first <file ...> tag has been processed
	inTag      bool     // currently buffering bytes inside <file ...
	buf        []byte   // pending bytes once inTag
	tail       [10]byte // sliding window of recent bytes (looking for "<file")
	tailLen    int
}

func newFileTagInjector(w io.Writer, targetLang string) *fileTagInjector {
	return &fileTagInjector{out: w, targetLang: targetLang}
}

// fileTagPrefix is the byte signature that triggers buffering.
var fileTagPrefix = []byte("<file")

// Write scans p for the first `<file ` opening tag and buffers from
// there until the closing `>`. When the tag closes, it injects
// target-language if missing, flushes the (possibly modified) tag,
// and disables further inspection.
func (f *fileTagInjector) Write(p []byte) (int, error) {
	if f.done && !f.inTag {
		return f.out.Write(p)
	}
	written := 0
	for i := range p {
		b := p[i]
		if f.inTag {
			f.buf = append(f.buf, b)
			if b == '>' {
				patched := injectTargetLanguage(f.buf, f.targetLang)
				if _, err := f.out.Write(patched); err != nil {
					return written, err
				}
				f.buf = nil
				f.inTag = false
				f.done = true
				written = i + 1
			}
			continue
		}
		if !f.done {
			// Slide the tail window and check for the prefix match.
			if f.tailLen < len(f.tail) {
				f.tail[f.tailLen] = b
				f.tailLen++
			} else {
				copy(f.tail[:], f.tail[1:])
				f.tail[len(f.tail)-1] = b
			}
			if f.tailLen >= len(fileTagPrefix) {
				start := f.tailLen - len(fileTagPrefix)
				next := byte(0)
				if start+len(fileTagPrefix) < f.tailLen {
					next = f.tail[start+len(fileTagPrefix)]
				}
				_ = next
				// Match `<file` followed by whitespace, '>', '/', or ':'.
				if bytes.Equal(f.tail[start:start+len(fileTagPrefix)], fileTagPrefix) {
					sep := byte(0)
					if i+1 < len(p) {
						sep = p[i+1]
					}
					if sep == ' ' || sep == '\t' || sep == '\r' || sep == '\n' || sep == '>' {
						// Flush bytes up to and including current; switch to buffering.
						if _, err := f.out.Write(p[written : i+1]); err != nil {
							return written, err
						}
						written = i + 1
						f.inTag = true
						continue
					}
				}
			}
		}
	}
	if !f.inTag && written < len(p) {
		if _, err := f.out.Write(p[written:]); err != nil {
			return written, err
		}
	}
	return len(p), nil
}

// Flush completes any in-progress buffering. Call this at end of
// stream so a `<file` opening that ends in mid-write doesn't get lost.
func (f *fileTagInjector) Flush() error {
	if f.inTag && len(f.buf) > 0 {
		_, err := f.out.Write(f.buf)
		f.buf = nil
		f.inTag = false
		return err
	}
	return nil
}

// injectTargetLanguage modifies a `<file ...>` start tag so it carries
// `target-language="..."`. If the tag already declares one, returns
// the input unchanged. If targetLang is empty, returns input unchanged.
func injectTargetLanguage(tag []byte, targetLang string) []byte {
	if targetLang == "" {
		return tag
	}
	if bytes.Contains(tag, []byte("target-language=")) {
		return tag
	}
	// Insert before the closing '>' (or '/>' for self-closing).
	closeIdx := len(tag) - 1
	if closeIdx >= 1 && tag[closeIdx] == '>' && tag[closeIdx-1] == '/' {
		closeIdx--
	}
	insert := fmt.Appendf(nil, ` target-language="%s"`, xmlesc.Attr(targetLang))
	out := make([]byte, 0, len(tag)+len(insert))
	out = append(out, tag[:closeIdx]...)
	out = append(out, insert...)
	out = append(out, tag[closeIdx:]...)
	return out
}

// sourceText renders the block's <source> content. While the source is
// untouched the writer emits the source body native IR verbatim,
// preserving every byte of the original <source> element (inline-code
// attributes, attribute order, inter-element whitespace).
//
// A source-transform tool rewrites the source (AD-006's Transform stage):
// `kapi ksed -i`, `kapi apply` and the desktop's "apply fix" do. So the
// captured body is used only while its text still equals the block's
// (#1473). Once it does not, the block's runs are substituted into the
// same IR, exactly what targetText does, so an edited source reaches the
// file with the inline-code fidelity still intact.
//
// Falls back to per-segment concatenation when no body annotation
// exists (synthetic blocks created by tools, for example).
func (w *Writer) sourceText(block *model.Block) (string, error) {
	opts := w.renderOpts()
	if a, ok := block.Anno("xliff:source-body"); ok {
		if sa, ok := a.(*SourceBodyNativeAnnotation); ok && sa.Content != nil {
			if sourceBodyIsCurrent(sa, block) {
				return renderNativeVerbatimOpts(sa.Content, opts), nil
			}
			// Edited. A unit the reader gave less of than `<source>` holds
			// (text between its segments, codes around them) cannot be
			// written from its runs without losing that.
			if !sa.ReadWhole {
				return "", errReadShort
			}
			// The block's runs are written into the captured IR, so every
			// attribute of an inline code survives the edit.
			return renderNativeWithRunsOpts(sa.Content, format.AuthoritativeRuns(block), opts, true)
		}
	}
	segs, err := sourceSegViews(block)
	if err != nil {
		// <source> holds no segment boundaries, so a source whose spans
		// no longer divide it is written whole.
		segs = []segView{{Runs: format.AuthoritativeRuns(block)}}
	}
	return concatSegments(segs)
}

// errNoPluralInUnit refuses a block holding a plural or a select: XLIFF 1.2
// writes one translation per <source> and <target>, and has no element for a
// choice among forms. Writing one form would lose the others without a word.
var errNoPluralInUnit = errors.New("it holds a plural or select, and an XLIFF 1.2 unit holds one form of its text; write it to XLIFF 2 or keep it in its own format")

// renderXliffRuns serializes a Run sequence into XLIFF 1.2 inline markup,
// answering for every run kind:
//
//   - text is XML-escaped;
//   - a placeholder is a <ph>, and a paired code a <bpt> and an <ept>, each
//     holding its data;
//   - a sub-block reference is an <x> whose xid names the unit holding the
//     sub-flow, the element XLIFF 1.2 defines for that reference;
//   - a plural or a select refuses the block (errNoPluralInUnit).
func renderXliffRuns(runs []model.Run) (string, error) {
	var b strings.Builder
	for _, r := range runs {
		switch r.Kind() {
		case model.RunKindText:
			b.WriteString(xmlEscapeText(r.Text.Text))
		case model.RunKindPh:
			b.WriteString(`<ph id="`)
			b.WriteString(xmlesc.Attr(r.Ph.ID))
			b.WriteString(`"`)
			writeEquiv(&b, r.Ph.Equiv)
			if r.Ph.Data != "" {
				b.WriteString(`>`)
				b.WriteString(xmlEscapeText(r.Ph.Data))
				b.WriteString(`</ph>`)
			} else {
				b.WriteString(`/>`)
			}
		case model.RunKindPcOpen:
			b.WriteString(`<bpt id="`)
			b.WriteString(xmlesc.Attr(r.PcOpen.ID))
			b.WriteString(`"`)
			writeEquiv(&b, r.PcOpen.Equiv)
			b.WriteString(`>`)
			b.WriteString(xmlEscapeText(r.PcOpen.Data))
			b.WriteString(`</bpt>`)
		case model.RunKindPcClose:
			b.WriteString(`<ept id="`)
			b.WriteString(xmlesc.Attr(r.PcClose.ID))
			b.WriteString(`">`)
			b.WriteString(xmlEscapeText(r.PcClose.Data))
			b.WriteString(`</ept>`)
		case model.RunKindSub:
			b.WriteString(`<x id="`)
			b.WriteString(xmlesc.Attr(r.Sub.ID))
			b.WriteString(`" xid="`)
			b.WriteString(xmlesc.Attr(r.Sub.Ref))
			b.WriteString(`"`)
			writeEquiv(&b, r.Sub.Equiv)
			b.WriteString(`/>`)
		case model.RunKindPlural, model.RunKindSelect:
			return "", errNoPluralInUnit
		}
	}
	return b.String(), nil
}

// writeEquiv writes an equiv-text attribute when equiv is set.
func writeEquiv(b *strings.Builder, equiv string) {
	if equiv == "" {
		return
	}
	b.WriteString(` equiv-text="`)
	b.WriteString(xmlesc.Attr(equiv))
	b.WriteString(`"`)
}

// fullTargetElement renders the complete <target ...>...</target>
// element, using stored source attrs (state, state-qualifier, xml:lang,
// custom-namespace) verbatim, so a translation written into an empty or
// self-closing target lands inside the element. It renders only a target
// whose translation was edited or supplied, or every target while an
// okapi-compat flag sets the spelling (replaysAsRead); any other is written
// from the bytes read (targetAsRead). _ = injectLang signals we
// intentionally don't synthesise an xml:lang the source didn't have,
// okapi preserves source's attribute set verbatim too.
//
// review says a source segment the translation pairs with was changed by an
// edit, and the translation was not (targetNeedsReview): its state is then
// written as needs-review-translation, unless the state already says the
// translation is still to be made.
func (w *Writer) fullTargetElement(block *model.Block, targetLang, injectLang model.LocaleID, review bool) (string, error) {
	_ = injectLang
	inner, err := w.targetText(block, targetLang)
	if err != nil {
		return "", err
	}
	var ta *TargetAttrsAnnotation
	if a, ok := block.Anno("xliff:target-attrs"); ok {
		ta, _ = a.(*TargetAttrsAnnotation)
	}
	keep := w.keepsSpelling() && ta != nil && ta.Open != ""
	if keep && !review && (ta.Close != "" || inner == "") {
		// The element's tags as read: its prefix, its attributes and their
		// spelling. A target read self-closing is written so while it is empty.
		return ta.Open + inner + ta.Close, nil
	}
	name := "target"
	if keep {
		name = tagName(ta.Open, name)
	}
	var b strings.Builder
	b.WriteString("<")
	b.WriteString(name)
	writeAttr := func(attr Attr) {
		b.WriteString(` `)
		if attr.Space != "" {
			b.WriteString(attr.Space)
			b.WriteString(`:`)
		}
		b.WriteString(attr.Local)
		b.WriteString(`="`)
		b.WriteString(xmlesc.Attr(attr.Value))
		b.WriteString(`"`)
	}
	hasState := false
	if ta != nil {
		for _, attr := range ta.Attrs {
			if attr.Space == "" && attr.Local == "state" {
				hasState = true
				if review && attr.Value != "new" && attr.Value != "needs-translation" {
					attr.Value = stateNeedsReview
				}
			}
			writeAttr(attr)
		}
	}
	if review && !hasState {
		writeAttr(Attr{Local: "state", Value: stateNeedsReview})
	}
	b.WriteString(`>`)
	b.WriteString(inner)
	b.WriteString(`</`)
	b.WriteString(name)
	b.WriteString(`>`)
	return b.String(), nil
}

// stateNeedsReview is the XLIFF 1.2 state of a translation whose source has
// changed since it was made. XLIFF 1.2 holds a state for the <target>, and
// none for a <mrk>, so a segment's state is its target's.
const stateNeedsReview = "needs-review-translation"

// readTargetLocale gives the locale of the translation the reader read from
// the unit's <target>, or empty when it read none.
func (w *Writer) readTargetLocale(block *model.Block) model.LocaleID {
	if a, ok := block.Anno("xliff:target-body"); ok {
		if ta, ok := a.(*TargetBodyNativeAnnotation); ok && ta.Content != nil {
			return ta.Locale
		}
	}
	return ""
}

// segSourceText renders the block's <seg-source> body. A source as read is
// written from the bytes read, under every okapi-compat flag. An edited source is written into the captured body
// segment by segment, as Okapi writes the unit from its container
// (XLIFFSkeletonWriter.getSegSourceOutput): each segment keeps its <mrk> and
// mid, the content between them stays as read, and nothing is re-segmented. A
// source divided otherwise than the file, a different number of segments
// among them, is refused (renderBodyWithSegmentsOpts).
func (w *Writer) segSourceText(block *model.Block, read []byte) (string, error) {
	_, divergent := block.Anno("xliff:divergent-segsource")
	if sourceAsRead(block) || divergent {
		// Written as read, whatever okapi-compat sets for rendered content.
		// A divergent seg-source is dropped from the output under okapi-compat.
		return string(read), nil
	}
	var ssa *SegSourceBodyNativeAnnotation
	if a, ok := block.Anno("xliff:seg-source-body"); ok {
		ssa, _ = a.(*SegSourceBodyNativeAnnotation)
	}
	if ssa == nil || ssa.Content == nil {
		return "", errSegSourceNotKept
	}
	opts := w.renderOpts()
	segs, err := sourceSegViews(block)
	if err != nil {
		return "", err
	}
	return renderBodyWithSegmentsOpts(ssa.Content, segs, opts, false, ssa.ReadWhole)
}

// errSegSourceNotKept says the writer holds no <seg-source> body for a unit
// whose source was edited, so the edit cannot be written to it.
var errSegSourceNotKept = errors.New("its <seg-source> was not kept when it was read, so an edit cannot be written to it")

// targetText returns the text to write for the block's <target> slot.
// Prefers the writer's locale, falling back to any existing target
// (non-matching languages round-trip verbatim) and finally to the
// source body, as okapi's writer does for an entry with no translation.
// The source fallback is reached only on the rendering path: a unit with no
// translation that nothing edited is written from the bytes read, so an
// empty <target> stays empty.
//
// When a block-level target body annotation exists, the writer walks
// it to reconstruct mrk segmentation, between-mrk whitespace, and
// inline-code attributes from the source file. Segments map to mrks
// by position; each mrk's text content comes from the corresponding
// target segment's runs.
//
// Falls back to per-segment rendering when no body annotation exists
// (synthetic targets created by tools).
func (w *Writer) targetText(block *model.Block, targetLang model.LocaleID) (string, error) {
	tgtSegs, srcSegs, err := w.pickTargetSegments(block, targetLang)
	if err != nil {
		return "", err
	}
	if len(tgtSegs) == 0 {
		return "", nil
	}
	opts := w.renderOpts()
	// The segmented form is written here. UnwrapSingleSegMrk is a pass over
	// the finished output (unwrapSingleSegMrkWhenSourceDiffers), where it
	// can compare `<source>` with `<seg-source>` (XLIFFFilter.java:2278).

	// own is the locale of the translation being written, empty when the
	// unit holds none and its source stands in.
	own := targetLang
	if !block.HasTarget(targetLang) {
		own = anyTargetLocale(block)
	}

	// The body that drives the write is the one that places the content's
	// codes: the target body first, which keeps the target's own inline
	// codes. Runs a tool took from the source are placed in the source body
	// where the target was empty, as in MQ-12-Test01 (`<target> </target>`).
	// Content neither places is refused. refused keeps the reason the target
	// body gave.
	var refused error
	if a, ok := block.Anno("xliff:target-body"); ok {
		if ta, ok := a.(*TargetBodyNativeAnnotation); ok && ta.Content != nil {
			if own != "" {
				if ta.Locale == own && ta.TargetAsRead != "" && model.RunsWitnessText(block.TargetRuns(own)) == ta.TargetAsRead && targetSegmentsAsRead(block, own) {
					// The translation is as it was read: its bytes are too.
					return renderNativeVerbatimOpts(ta.Content, opts), nil
				}
				if !ta.ReadWhole {
					return "", errReadShort
				}
			}
			// A unit with no translation has its source written into the
			// target's shape where the codes are the same, and is never
			// written from the runs there.
			text, err := renderBodyWithSegmentsOpts(ta.Content, tgtSegs, opts, false, own != "")
			if !cannotPlace(err) {
				return text, err
			}
			if own != "" && errors.Is(err, errSegmentsDiffer) {
				// The source body has no segment markers, so the translation
				// would be written there with its segmentation gone.
				return "", err
			}
			refused = err
		}
	}
	if a, ok := block.Anno("xliff:source-body"); ok {
		if sa, ok := a.(*SourceBodyNativeAnnotation); ok && sa.Content != nil {
			if own == "" && sourceBodyIsCurrent(sa, block) {
				// The source stands in for a translation the unit does not
				// hold, and is as it was read: its bytes are too.
				return renderNativeVerbatimOpts(sa.Content, opts), nil
			}
			text, err := renderBodyWithSegmentsOpts(sa.Content, tgtSegs, opts, false, sa.ReadWhole)
			if refused != nil && cannotPlace(err) {
				// Neither body places the content: the reason is the
				// translation's own.
				return "", refused
			}
			return text, err
		}
	}
	if refused != nil {
		return "", refused
	}
	if blockIsSegmented(block) {
		return wrapSegmentsAsMrk(tgtSegs, srcSegs)
	}
	return concatSegments(tgtSegs)
}

// pickTargetSegments selects the segment views that should drive the
// <target> output, plus a "base" slice that supplies the structural
// native IR when the chosen segments lack one (typical for pseudo-
// translated targets that were synthesised from the source). Returns
// (nil, nil, nil) when neither an existing target nor a source-derived
// fallback is usable, and errSegmentsStale when the target's or the
// source's spans no longer divide its runs.
func (w *Writer) pickTargetSegments(block *model.Block, targetLang model.LocaleID) ([]segView, []segView, error) {
	// The source segments pair each target segment with its source
	// segment by place, so a source whose spans no longer divide it is
	// refused too.
	src, err := sourceSegViews(block)
	if err != nil {
		return nil, nil, err
	}
	loc := targetLang
	if !block.HasTarget(loc) {
		loc = anyTargetLocale(block)
	}
	if loc != "" {
		tgt, err := targetSegViews(block, loc)
		if err != nil {
			return nil, nil, err
		}
		return tgt, src, nil
	}
	if len(src) > 0 {
		return src, src, nil
	}
	return nil, nil, nil
}

// concatSegments joins all segments' rendered content with no
// wrappers between them. Used for <source> (always unsegmented) and
// for <target> when the block isn't segmented.
func concatSegments(segs []segView) (string, error) {
	var b strings.Builder
	for _, s := range segs {
		text, err := renderSegment(s)
		if err != nil {
			return "", err
		}
		b.WriteString(text)
	}
	return b.String(), nil
}

// wrapSegmentsAsMrk emits each segment wrapped in
// <mrk mid="…" mtype="seg">…</mrk>. Used for <target> when the source
// carried <seg-source>, okapi's writer mirrors that segmentation
// onto the target. base supplies the structural native IR when the
// segment slice itself lacks one (pseudo-translated targets are
// text-only; we re-use the source segment's inline structure so
// inline-code attributes survive).
func wrapSegmentsAsMrk(segs, base []segView) (string, error) {
	var b strings.Builder
	// A segment pairs with the source segment at its place among the
	// segments; the content between them pairs with nothing.
	base = contentSegments(base)
	k := 0
	for i, s := range segs {
		if s.Ignorable {
			text, err := renderSegment(s)
			if err != nil {
				return "", err
			}
			b.WriteString(text)
			continue
		}
		paired := baseAt(base, k)
		k++
		text, err := renderSegmentWithBase(s, paired)
		if err != nil {
			return "", err
		}
		mid := midForSegView(s, paired, i)
		b.WriteString(`<mrk mid="`)
		b.WriteString(xmlesc.Attr(mid))
		b.WriteString(`" mtype="seg">`)
		b.WriteString(text)
		b.WriteString(`</mrk>`)
	}
	return b.String(), nil
}

// renderSegment renders one segment using its native IR when present,
// falling back to renderXliffRuns or plain text.
func renderSegment(seg segView) (string, error) {
	return renderSegmentWithBase(seg, segView{})
}

// renderSegmentWithBase renders a segment, falling back to base's
// native IR if seg has none. This lets a pseudo-translated target
// segment (text-only) inherit the source segment's inline structure.
func renderSegmentWithBase(seg, base segView) (string, error) {
	if seg.Native != nil {
		text, err := renderNativeWithRuns(seg.Native, seg.Runs)
		if base.Native == nil || !cannotPlace(err) {
			return text, err
		}
	}
	if base.Native != nil {
		return renderNativeWithRuns(base.Native, seg.Runs)
	}
	if len(seg.Runs) > 0 {
		return renderXliffRuns(seg.Runs)
	}
	return seg.Text(), nil
}

// baseAt returns the i-th segment view from base, or the zero segView
// if out of range.
func baseAt(base []segView, i int) segView {
	if i < 0 || i >= len(base) {
		return segView{}
	}
	return base[i]
}

func (w *Writer) flush() (retErr error) {
	if w.Output == nil {
		return nil
	}

	targetLang := w.targetLang
	if !w.Locale.IsEmpty() {
		targetLang = w.Locale
	}

	sourceLang, err := format.SourceLanguage("xliff", w.sourceLang, w.blocks)
	if err != nil {
		return err
	}

	// ew tracks the first write error; once set, all subsequent
	// Fprint/Fprintf calls are no-ops so a failed terminal write
	// (disk full / broken pipe) surfaces instead of being swallowed.
	ew := &errWriter{w: w.Output}

	fmt.Fprint(ew, xml.Header)
	fmt.Fprintf(ew, `<xliff version="1.2" xmlns="urn:oasis:names:tc:xliff:document:1.2">`)
	fmt.Fprintf(ew, "\n")

	// Write file envelope
	fmt.Fprintf(ew, `  <file original="%s" source-language="%s"`,
		xmlesc.Attr(w.fileName), xmlesc.Attr(string(sourceLang)))
	if !targetLang.IsEmpty() {
		fmt.Fprintf(ew, ` target-language="%s"`, xmlesc.Attr(string(targetLang)))
	}
	fmt.Fprintf(ew, ` datatype="plaintext">`)
	fmt.Fprintf(ew, "\n    <body>\n")

	// Write trans-units from collected blocks
	for _, part := range w.parts {
		if part.Type != model.PartBlock {
			continue
		}
		block, ok := part.Resource.(*model.Block)
		if !ok {
			continue
		}
		if err := format.CheckXMLBlock("xliff", block); err != nil {
			return err
		}

		// `@id` is what the document says; a block's ID is an identity for the
		// store, and the two are the same for every conforming document.
		fmt.Fprintf(ew, `      <trans-unit id="%s"`, xmlesc.Attr(model.DocumentID(block)))
		if !block.Translatable {
			fmt.Fprintf(ew, ` translate="no"`)
		}
		if block.PreserveWhitespace {
			fmt.Fprintf(ew, ` xml:space="preserve"`)
		}
		if v, ok := block.Properties["approved"]; ok && v == "yes" {
			fmt.Fprintf(ew, ` approved="yes"`)
		}
		fmt.Fprintf(ew, ">\n")

		// Source
		sourceText, err := renderXliffRuns(format.AuthoritativeRuns(block))
		if err != nil {
			return format.RefuseBlock("xliff", "", block, err)
		}
		fmt.Fprintf(ew, "        <source>%s</source>\n", sourceText)

		// Target
		if block.HasTarget(targetLang) {
			targetText, err := renderXliffRuns(block.TargetRuns(targetLang))
			if err != nil {
				return format.RefuseBlock("xliff", targetLang, block, err)
			}
			fmt.Fprintf(ew, "        <target>%s</target>\n", targetText)
		}

		// Notes
		for _, note := range block.Notes() {
			fmt.Fprintf(ew, "        <note")
			if note.From != "" {
				fmt.Fprintf(ew, ` from="%s"`, xmlesc.Attr(note.From))
			}
			if note.Priority > 0 {
				fmt.Fprintf(ew, ` priority="%d"`, note.Priority)
			}
			if note.Annotates != "" {
				fmt.Fprintf(ew, ` annotates="%s"`, xmlesc.Attr(note.Annotates))
			}
			fmt.Fprintf(ew, ">%s</note>\n", xmlEscapeText(note.Text))
		}

		// Alt-trans
		for _, alt := range block.AltTranslations() {
			fmt.Fprintf(ew, "        <alt-trans")
			if alt.CombinedScore > 0 {
				fmt.Fprintf(ew, ` match-quality="%.0f"`, alt.CombinedScore)
			}
			if alt.Origin != "" {
				fmt.Fprintf(ew, ` origin="%s"`, xmlesc.Attr(alt.Origin))
			}
			fmt.Fprintf(ew, ">\n")
			if len(alt.Source) > 0 {
				fmt.Fprintf(ew, "          <source>%s</source>\n", xmlEscapeText(model.FlattenRuns(alt.Source)))
			}
			if len(alt.Target) > 0 {
				// XLIFF 1.2 lets a candidate be in another language than the
				// file. One of unknown language goes unlabelled.
				fmt.Fprintf(ew, "          <target")
				if !alt.Locale.IsEmpty() {
					fmt.Fprintf(ew, ` xml:lang="%s"`, xmlesc.Attr(string(alt.Locale)))
				}
				fmt.Fprintf(ew, ">%s</target>\n", xmlEscapeText(model.FlattenRuns(alt.Target)))
			}
			fmt.Fprintf(ew, "        </alt-trans>\n")
		}

		fmt.Fprintf(ew, "      </trans-unit>\n")
	}

	fmt.Fprintf(ew, "    </body>\n  </file>\n</xliff>")
	if ew.err != nil {
		retErr = fmt.Errorf("xliff writer: flush output: %w", ew.err)
	}
	return retErr
}

// errWriter wraps an io.Writer and records the first error encountered.
// Once an error is sticky, subsequent writes become no-ops so callers
// can drive a sequence of fmt.Fprintf calls and check ew.err once at
// the end without each call swallowing its own write error.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	n, err := e.w.Write(p)
	if err != nil {
		e.err = err
	}
	return n, err
}
