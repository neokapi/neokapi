package xcstrings

import (
	"context"
	"fmt"
	"io"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// Writer implements DataFormatWriter for Apple String Catalog (.xcstrings) files.
//
// A catalog holds every language of a string, and the reader makes a block of
// each language's value. So a block's value goes back to the language it was
// read from, and a translation into the language being written goes to that
// language's leaf, or to a localization the writer adds (languageAdder).
//
// Output strategy: the reader stores the original document bytes on the root
// Layer. The writer re-tokenizes those bytes and rewrites only the leaf
// "value" strings whose corresponding Block carries a changed translation,
// preserving every other byte (key order, whitespace, escaping) exactly. This
// guarantees byte-faithful round-trips for catalogs whose content was not
// modified. When no original is available (synthetic pipelines), the writer
// builds a catalog from scratch using Apple's canonical formatting.
type Writer struct {
	format.BaseFormatWriter
	cfg           *Config
	skeletonStore *format.SkeletonStore
	// add gives entries the language being written, nil when the write names
	// none.
	add *languageAdder
}

// Ensure Writer implements SkeletonStoreConsumer and WriterConfigurable.
var (
	_ format.SkeletonStoreConsumer = (*Writer)(nil)
	_ format.WriterConfigurable    = (*Writer)(nil)
)

// Ensure Writer satisfies StreamingWriter: paired with the streaming reader it
// consumes a streaming skeleton store interleaved with the Part stream, pulling
// each block on demand, so the writer side is bounded too.
var _ format.StreamingWriter = (*Writer)(nil)

// StreamingWriter marks the bounded-memory interleaved write path.
func (w *Writer) StreamingWriter() {}

// NewWriter creates a new Apple String Catalog writer.
func NewWriter() *Writer {
	cfg := &Config{}
	cfg.Reset()
	return &Writer{
		FormatName: "xcstrings",
		cfg:        cfg,
	}
}

// Config returns the writer's config for customization.
func (w *Writer) Config() *Config { return w.cfg }

// WriterConfig implements format.WriterConfigurable, so a project's format
// configuration sets the state of a translation the writer adds
// (mark_translated_state).
func (w *Writer) WriterConfig() format.DataFormatConfig { return w.cfg }

// SetSkeletonStore sets the skeleton store for byte-exact output. When set, the
// writer reconstructs the document from the skeleton stream emitted by the
// reader (SkeletonText replayed verbatim, SkeletonRef resolved to the block's
// translated-or-source value, JSON-escaped), splicing in only changed values.
// This is the path `kapi merge` uses: the source-captured skeleton plus the
// freshly-read blocks.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
	w.skeletonStore = store
}

// Write consumes Parts and writes the reconstructed string catalog.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	out := w.Output
	w.add = nil
	if !w.Locale.IsEmpty() {
		w.add = newLanguageAdder(w.Output, w.Locale, w.cfg.MarkTranslatedState)
		out = w.add
	}
	// Streaming skeleton round-trip: interleave skeleton consumption with the
	// Part stream, pulling each block on demand rather than buffering the whole
	// block map. Each value ref renders through the renderRef the buffered path
	// also uses.
	if w.skeletonStore != nil && w.skeletonStore.IsStreaming() {
		return format.StreamSkeletonWrite(ctx, w.skeletonStore, parts, out, w.renderRef, nil)
	}

	var original []byte
	var layerProps map[string]string
	// replacements maps a value reference to the resolved output value string.
	repl := newReplacements()
	// blocksByID indexes blocks for the skeleton path, which resolves Refs by
	// block ID rather than by value reference.
	blocksByID := make(map[string]*model.Block)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-parts:
			if !ok {
				goto done
			}
			switch part.Type {
			case model.PartLayerStart:
				if layer, ok := part.Resource.(*model.Layer); ok && layer.IsRoot() {
					if raw, ok := layer.Properties["xcstrings.original"]; ok {
						original = []byte(raw)
					}
					layerProps = layer.Properties
				}
			case model.PartBlock:
				if block, ok := part.Resource.(*model.Block); ok {
					blocksByID[block.ID] = block
					w.collectBlock(block, repl)
				}
			}
		}
	}
done:
	// Mode 1: Skeleton store (byte-exact, streaming-friendly), the path of a
	// merge. The reader keeps no original bytes when a skeleton store is wired,
	// so this branch must come first.
	if w.skeletonStore != nil {
		if err := w.skeletonStore.Flush(); err != nil {
			return fmt.Errorf("xcstrings writer: flush skeleton: %w", err)
		}
		return w.writeFromSkeleton(w.skeletonStore, blocksByID, out)
	}

	// Mode 2: re-tokenize the original bytes and splice changed leaf values.
	if original != nil {
		return w.writeFromOriginal(original, repl, out)
	}
	// Mode 3: build a canonical catalog from scratch (synthetic pipelines).
	if w.add != nil {
		w.add.addTo(repl)
	}
	return w.writeFromScratch(repl, layerProps)
}

// writeFromSkeleton replays the skeleton stream, writing each SkeletonText
// entry verbatim and resolving each SkeletonRef to the value of the leaf the
// block was read from, JSON-escaped the way Apple's encoder does. An
// untranslated roundtrip is byte-for-byte exact.
func (w *Writer) writeFromSkeleton(store *format.SkeletonStore, blocks map[string]*model.Block, out io.Writer) error {
	return format.BufferedSkeletonWrite(store, blocks, out, w.renderRef, nil)
}

// renderRef returns the bytes a value SkeletonRef contributes for the given
// block, shared by the buffered (writeFromSkeleton) and streaming
// (StreamSkeletonWrite) paths so both produce identical output. A nil block
// emits an empty JSON string rather than nothing, which would produce invalid
// JSON; it should not happen for skeletons this reader emitted.
func (w *Writer) renderRef(block *model.Block) ([]byte, error) {
	var value string
	if block != nil {
		vr, _ := valueRefFromBlock(block)
		value = leafValue(block, vr)
		if w.add != nil {
			w.add.collect(block)
		}
	}
	return []byte(encodeJSONString(value)), nil
}

// leafValue is the value of the leaf a block was read from: what the block
// holds in the leaf's own language, whichever language is being written. It is
// the value the reader recorded (propLeafValue) while that still spells the
// leaf's content, so a leaf nobody edited round-trips unchanged, and the
// leaf's runs once somebody did (#1473).
func leafValue(block *model.Block, vr valueRef) string {
	current := model.RenderRunsWithData(block.TargetRuns(model.LocaleID(vr.Lang)))
	if model.LocaleID(vr.Lang) == block.SourceLocale {
		current = model.RenderRunsWithData(block.SourceRuns())
	}
	if v, ok := format.VerbatimFor(block, propLeafValue, current); ok {
		return v
	}
	return current
}

// collectBlock records the value of the leaf a block was read from, and the
// translation it carries for an entry that lacks the language being written.
func (w *Writer) collectBlock(block *model.Block, repl *replacements) {
	vr, ok := valueRefFromBlock(block)
	if !ok {
		return
	}

	repl.set(vr, leafValue(block, vr), block.Properties["state"])
	if w.add != nil {
		w.add.collect(block)
	}
}

// writeFromOriginal re-tokenizes the original bytes and rewrites changed leaf
// values in place.
func (w *Writer) writeFromOriginal(original []byte, repl *replacements, out io.Writer) error {
	catalog, err := rewriteCatalog(original, repl)
	if err != nil {
		return err
	}
	_, werr := out.Write(catalog)
	return werr
}

// writeFromScratch builds a canonical Apple-formatted catalog from the
// collected replacements when no original document is available.
func (w *Writer) writeFromScratch(repl *replacements, layerProps map[string]string) error {
	srcLang := "en"
	version := "1.0"
	if layerProps != nil {
		if s := layerProps["xcstrings.sourceLanguage"]; s != "" {
			srcLang = s
		}
		if v := layerProps["xcstrings.version"]; v != "" {
			version = v
		}
	}
	out := buildCanonical(repl, srcLang, version)
	_, err := io.WriteString(w.Output, out)
	return err
}

// replacements accumulates resolved leaf values keyed by value reference.
type replacements struct {
	values map[refKey]replValue
	// missing is the value of a leaf values does not name, nil to leave such a
	// leaf as it is.
	missing *replValue
}

type refKey struct {
	key      string
	lang     string
	kind     valueKind
	sub      string
	category string
}

type replValue struct {
	value string
	state string
	set   bool
}

func newReplacements() *replacements {
	return &replacements{values: make(map[refKey]replValue)}
}

func keyOf(vr valueRef) refKey {
	return refKey{
		key:      vr.Key,
		lang:     vr.Lang,
		kind:     vr.Kind,
		sub:      vr.Sub,
		category: vr.Category,
	}
}

func (r *replacements) set(vr valueRef, value, state string) {
	r.values[keyOf(vr)] = replValue{value: value, state: state, set: true}
}

func (r *replacements) lookup(vr valueRef) (replValue, bool) {
	v, ok := r.values[keyOf(vr)]
	if !ok && r.missing != nil {
		return *r.missing, true
	}
	return v, ok
}
