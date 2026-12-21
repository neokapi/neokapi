package json

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// Writer implements DataFormatWriter for JSON files.
type Writer struct {
	format.BaseFormatWriter
	cfg           *Config
	resolver      format.SubfilterResolver
	skeletonStore *format.SkeletonStore
}

// Ensure Writer implements SubfilterAware, SkeletonStoreConsumer and
// StreamingWriter.
var _ format.SubfilterAware = (*Writer)(nil)
var _ format.SkeletonStoreConsumer = (*Writer)(nil)
var _ format.StreamingWriter = (*Writer)(nil)

// StreamingWriter marks this writer as able to consume a *streaming* skeleton
// store interleaved with the arriving Part stream (Write → streamWrite): it
// emits output incrementally as skeleton entries arrive, holding only the
// blocks that have arrived but are not yet referenced. That window is small
// for an order-preserving flow, since the reader emits each skeleton ref
// immediately before the part it refers to. Pairing it with the streaming JSON reader
// (also a StreamingReader) makes the file runner wire a synchronized streaming
// skeleton store, so the round-trip never materialises the document, the Part
// stream, or the skeleton in memory.
func (w *Writer) StreamingWriter() {}

// NewWriter creates a new JSON writer.
func NewWriter() *Writer {
	cfg := &Config{}
	cfg.Reset()
	return &Writer{
		FormatName: "json",
		cfg:        cfg,
	}
}

// Config returns the writer's config for customization.
func (w *Writer) Config() *Config {
	return w.cfg
}

// WriterConfig implements format.WriterConfigurable, exposing the writer's
// serialization knobs (escape_forward_slashes, indentation, key ordering) to
// the recipe. The type is the reader's own Config, so the whole of a
// `defaults.formats.json.config` block applies to both halves of the pair and
// an extraction key on the writer has no effect.
func (w *Writer) WriterConfig() format.DataFormatConfig { return w.cfg }

// SetSubfilterResolver sets the resolver for creating sub-format writers.
func (w *Writer) SetSubfilterResolver(resolver format.SubfilterResolver) {
	w.resolver = resolver
}

// SetSkeletonStore sets the skeleton store for byte-exact output.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
	w.skeletonStore = store
}

// Write consumes Parts from a channel and writes reconstructed JSON.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	// Streaming skeleton store (same-format streaming round-trip): interleave:
	// consume skeleton entries as the reader produces them, pulling referenced
	// blocks and child layers from the Part stream on demand, so neither the
	// skeleton nor the block map is ever fully buffered. The buffered paths
	// below (file/memory skeleton store, token reparse, generative) collect the
	// whole stream first, exactly as before.
	if w.skeletonStore != nil && w.skeletonStore.IsStreaming() {
		return w.streamWrite(ctx, parts)
	}

	blocksByID := make(map[string]*model.Block) // block.ID → block (for skeleton store)
	blocksByPath := pathBlocks{}                // json keypath → blocks in document order (for token reparse)
	childLayerValues := make(map[string]string) // layer.Name (key path) → reconstructed string
	var originalJSON []byte

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-parts:
			if !ok {
				goto done
			}
			switch part.Type {
			case model.PartBlock:
				if block, ok := part.Resource.(*model.Block); ok {
					blocksByID[block.ID] = block
					// Index by raw key path for token-based roundtrip.
					key := block.Name
					if kp, ok := block.Properties["json.keypath"]; ok {
						key = kp
					}
					blocksByPath[key] = append(blocksByPath[key], block)
				}
			case model.PartLayerStart:
				if layer, ok := part.Resource.(*model.Layer); ok {
					if layer.IsEmbedded() {
						val, err := w.writeChildLayer(ctx, nil, layer, parts)
						if err != nil {
							return fmt.Errorf("json: writing child layer %s: %w", layer.Name, err)
						}
						childLayerValues[layer.Name] = val
					} else if layer.IsRoot() {
						if raw, ok := layer.Properties["json.original"]; ok {
							originalJSON = []byte(raw)
						}
					}
				}
			}
		}
	}
done:
	// Mode 1: Skeleton store (byte-exact, streaming-friendly).
	if w.skeletonStore != nil {
		if err := w.skeletonStore.Flush(); err != nil {
			return fmt.Errorf("json writer: flush skeleton: %w", err)
		}
		return w.writeFromSkeleton(w.skeletonStore, blocksByID, childLayerValues)
	}

	// Mode 2/3: Re-tokenize original JSON or build from blocks.
	return w.reconstruct(originalJSON, blocksByPath, childLayerValues)
}

// errChildLayerAborted is returned by writeChildLayer when the streaming
// drainer's done channel closes while it is still collecting an embedded layer's
// parts. It lets the drainer unwind cleanly without relying on ctx cancellation
// and without reporting a spurious write error (the writer is already stopping).
var errChildLayerAborted = errors.New("json: child layer write aborted (writer stopping)")

// writeChildLayer collects parts until the matching PartLayerEnd and writes them
// through the appropriate sub-format writer. done, when non-nil (the streaming
// drainer's stop signal), unblocks the collect loop if the main streamWrite loop
// returns early. The drainer then never parks here waiting on a Part that will
// not arrive, and does not depend on the executor cancelling ctx. The buffered
// caller passes a nil done (a nil channel is never selected).
func (w *Writer) writeChildLayer(ctx context.Context, done <-chan struct{}, layer *model.Layer, parts <-chan *model.Part) (string, error) {
	var childParts []*model.Part
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-done:
			return "", errChildLayerAborted
		case part, ok := <-parts:
			if !ok {
				return "", fmt.Errorf("unexpected end of parts stream in child layer %s", layer.ID)
			}
			if part.Type == model.PartLayerEnd {
				if endLayer, ok := part.Resource.(*model.Layer); ok && endLayer.ID == layer.ID {
					goto collected
				}
			}
			childParts = append(childParts, part)
		}
	}

collected:
	if w.resolver == nil {
		return w.fallbackChildText(childParts), nil
	}

	subWriter, err := w.resolver.ResolveWriter(layer.Format)
	if err != nil {
		return w.fallbackChildText(childParts), nil
	}

	var buf bytes.Buffer
	if err := subWriter.SetOutputWriter(&buf); err != nil {
		return "", err
	}
	subWriter.SetLocale(w.Locale)

	childCh := make(chan *model.Part, len(childParts))
	for _, p := range childParts {
		childCh <- p
	}
	close(childCh)

	if err := subWriter.Write(ctx, childCh); err != nil {
		return "", err
	}
	if err := subWriter.Close(); err != nil {
		return "", err
	}

	return buf.String(), nil
}

// fallbackChildText concatenates block source/target texts when no sub-writer is available.
func (w *Writer) fallbackChildText(parts []*model.Part) string {
	var sb strings.Builder
	for _, p := range parts {
		if p.Type == model.PartBlock {
			if block, ok := p.Resource.(*model.Block); ok {
				sb.WriteString(w.blockText(block))
			}
		}
	}
	return sb.String()
}

// writeFromSkeleton reads skeleton entries and fills in block/layer content.
// This produces byte-exact output: only translated text differs from the original.
func (w *Writer) writeFromSkeleton(store *format.SkeletonStore, blocks map[string]*model.Block, childLayerValues map[string]string) error {
	var asRead valueAsRead
	vw := &valueWriter{out: w.Output, escapeSlashes: w.cfg.EscapeForwardSlashes}
	for {
		entry, err := store.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("json writer: read skeleton: %w", err)
		}
		switch entry.Type {
		case format.SkeletonText:
			if err := vw.text(entry.Data); err != nil {
				return err
			}
		case format.SkeletonOriginal:
			asRead.set(entry.Data)
			vw.original(asRead.raw)
		case format.SkeletonRef:
			read := asRead.take()
			refID := string(entry.Data)
			var text string
			quote := byte('"')
			if strings.HasPrefix(refID, "layer:") {
				layerPath := refID[6:]
				text = childLayerValues[layerPath]
				read = valueAsRead{}
			} else if block, ok := blocks[refID]; ok {
				text = w.blockText(block)
				read.target = w.writesTarget(block)
				// JSON5 single-quoted source values round-trip with
				// the same delimiter (set by the reader on the block).
				if block.Properties["json.quote"] == "'" {
					quote = '\''
				}
			}
			if err := vw.value(read, text, quote); err != nil {
				return err
			}
		}
	}
	return vw.finish()
}

// valueAsRead holds the pair the reader recorded for the next value reference:
// the value's text as read and its bytes in the document.
type valueAsRead struct {
	text, raw []byte
	ok        bool
	// target is set when the writer writes the block's translation in place
	// of the value, which writeValue encodes whole rather than patching the
	// source's bytes.
	target bool
}

func (v *valueAsRead) set(payload []byte) {
	v.text, v.raw, v.ok = format.DecodeSkeletonPair(payload)
}

// take returns the pair for the reference being written and clears it, since
// a pair belongs to the reference that follows it and no other.
func (v *valueAsRead) take() valueAsRead {
	out := *v
	*v = valueAsRead{}
	return out
}

// replay returns the value's bytes in the document when text is still the
// text it was read with.
func (v valueAsRead) replay(text string) ([]byte, bool) {
	if !v.ok || text != string(v.text) {
		return nil, false
	}
	return v.raw, true
}

// streamItem carries a block or a rendered child layer from the part-draining
// goroutine to the main skeleton loop in streamWrite.
type streamItem struct {
	block     *model.Block
	layerName string
	layerVal  string
	isLayer   bool
}

// streamWrite consumes a concurrent skeleton store and emits output as parts
// arrive. It matches each skeleton reference to a block or embedded child layer.
// The output matches writeFromSkeleton byte for byte.
//
// Pending content is bounded by the tool chain's reordering window. A dedicated
// goroutine drains the Part stream so the reader can continue while the main
// loop waits in skeletonStore.Next. Without that goroutine, non-referenced parts
// could fill the channel and prevent the reader from writing the next skeleton
// entry. Blocks and rendered child layers pass through an unbuffered channel;
// non-referenced parts are discarded as in the buffered path.
//
// Each embedded layer is buffered through LayerEnd, then rendered by
// writeChildLayer. This adds buffering for one embedded value, such as an HTML
// string, rather than the whole document.
func (w *Writer) streamWrite(ctx context.Context, parts <-chan *model.Part) error {
	items := make(chan streamItem)
	done := make(chan struct{})
	defer close(done) // unblock the drainer if the loop returns early

	var drainErr error
	go func() {
		defer close(items)
		send := func(it streamItem) bool {
			select {
			case items <- it:
				return true
			case <-ctx.Done():
				return false
			case <-done:
				return false
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case p, ok := <-parts:
				if !ok {
					return
				}
				if p == nil {
					continue
				}
				switch p.Type {
				case model.PartBlock:
					if b, ok := p.Resource.(*model.Block); ok {
						if !send(streamItem{block: b}) {
							return
						}
					}
				case model.PartLayerStart:
					if layer, ok := p.Resource.(*model.Layer); ok && layer.IsEmbedded() {
						val, err := w.writeChildLayer(ctx, done, layer, parts)
						if err != nil {
							// done closed → the main loop already returned; unwind
							// quietly rather than reporting a spurious write error.
							if !errors.Is(err, errChildLayerAborted) {
								drainErr = fmt.Errorf("json: writing child layer %s: %w", layer.Name, err)
							}
							return
						}
						if !send(streamItem{layerName: layer.Name, layerVal: val, isLayer: true}) {
							return
						}
					}
				}
			}
		}
	}()

	pendingBlocks := make(map[string]*model.Block) // arrived before their ref
	pendingLayers := make(map[string]string)       // rendered before their ref
	var asRead valueAsRead
	vw := &valueWriter{out: w.Output, escapeSlashes: w.cfg.EscapeForwardSlashes}

	// blockFor returns the block with id, pulling items until it appears. The
	// reader emits a ref's block right after the ref, so this usually receives
	// exactly one item; a buffering/reordering tool may make it receive more. A
	// nil return (stream drained without the block) renders as the empty
	// string, matching the buffered path's map miss.
	blockFor := func(id string) *model.Block {
		if b, ok := pendingBlocks[id]; ok {
			delete(pendingBlocks, id)
			return b
		}
		for it := range items {
			if it.isLayer {
				pendingLayers[it.layerName] = it.layerVal
				continue
			}
			if it.block.ID == id {
				return it.block
			}
			pendingBlocks[it.block.ID] = it.block
		}
		return nil
	}

	// layerFor returns the rendered value of the child layer at path, pulling
	// items until it appears. Blocks encountered on the way join the pending
	// window.
	layerFor := func(path string) string {
		if v, ok := pendingLayers[path]; ok {
			delete(pendingLayers, path)
			return v
		}
		for it := range items {
			if it.isLayer {
				if it.layerName == path {
					return it.layerVal
				}
				pendingLayers[it.layerName] = it.layerVal
				continue
			}
			pendingBlocks[it.block.ID] = it.block
		}
		return "" // matches the buffered path's map miss
	}

	for {
		entry, err := w.skeletonStore.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("json writer: read skeleton: %w", err)
		}
		switch entry.Type {
		case format.SkeletonText:
			if err := vw.text(entry.Data); err != nil {
				return err
			}
		case format.SkeletonOriginal:
			asRead.set(entry.Data)
			vw.original(asRead.raw)
		case format.SkeletonRef:
			read := asRead.take()
			refID := string(entry.Data)
			var text string
			quote := byte('"')
			if layerPath, isLayer := strings.CutPrefix(refID, "layer:"); isLayer {
				text = layerFor(layerPath)
				read = valueAsRead{}
			} else if block := blockFor(refID); block != nil {
				text = w.blockText(block)
				read.target = w.writesTarget(block)
				// JSON5 single-quoted source values round-trip with
				// the same delimiter (set by the reader on the block).
				if block.Properties["json.quote"] == "'" {
					quote = '\''
				}
			}
			if err := vw.value(read, text, quote); err != nil {
				return err
			}
		}
	}
	if err := vw.finish(); err != nil {
		return err
	}

	// Drain any items past the last skeleton ref so the drainer finishes
	// consuming the Part stream and the executor can close the session. The
	// range ends when the drainer closes items (Part stream drained or ctx
	// cancelled). Once it is closed, drainErr is safely visible.
	for range items { //nolint:revive // draining to completion; body intentionally empty
	}
	if drainErr != nil {
		return drainErr
	}
	return ctx.Err()
}

// reconstruct builds the JSON output from collected blocks.
// If originalJSON is available, it does a token-level replacement preserving
// the original formatting. Otherwise, it builds from block paths.
func (w *Writer) reconstruct(originalJSON []byte, blocks pathBlocks, childLayerValues map[string]string) error {
	if originalJSON != nil {
		return w.reconstructFromOriginal(originalJSON, blocks, childLayerValues)
	}
	return w.reconstructFromBlocks(blocks.last(), childLayerValues)
}

// pathBlocks holds the blocks read at each key path, in document order. A path
// holds more than one when an object repeats a key; each occurrence of the
// path in the original takes the next block, so repeated keys keep their own
// values.
type pathBlocks map[string][]*model.Block

// take returns the next block for path and removes it from the queue.
func (p pathBlocks) take(path string) (*model.Block, bool) {
	queue := p[path]
	if len(queue) == 0 {
		return nil, false
	}
	p[path] = queue[1:]
	return queue[0], true
}

// last maps each path to its last block, the value a JSON parser keeps for a
// repeated key.
func (p pathBlocks) last() map[string]*model.Block {
	out := make(map[string]*model.Block, len(p))
	for path, queue := range p {
		if len(queue) > 0 {
			out[path] = queue[len(queue)-1]
		}
	}
	return out
}

// reconstructFromOriginal scans the original JSON tokens and replaces string
// values with translated text while preserving all formatting.
func (w *Writer) reconstructFromOriginal(original []byte, blocks pathBlocks, childLayerValues map[string]string) error {
	sc := newScanner(original)
	tokens, err := sc.scan()
	if err != nil {
		return w.reconstructFromBlocks(blocks.last(), childLayerValues)
	}

	var out strings.Builder
	pos := 0
	w.writeTokenValue(&out, tokens, &pos, "", blocks, childLayerValues)

	// Write any trailing whitespace/comments from EOF token
	if pos < len(tokens) && tokens[pos].typ == tokenEOF {
		out.WriteString(tokens[pos].prefix)
	}

	_, writeErr := io.WriteString(w.Output, out.String())
	return writeErr
}

// writeTokenValue writes a JSON value, replacing translatable strings with block text.
func (w *Writer) writeTokenValue(out *strings.Builder, tokens []token, pos *int,
	path string, blocks pathBlocks, childLayerValues map[string]string) {

	if *pos >= len(tokens) {
		return
	}

	tok := tokens[*pos]
	switch tok.typ {
	case tokenObjectStart:
		w.writeTokenObject(out, tokens, pos, path, blocks, childLayerValues)
	case tokenArrayStart:
		w.writeTokenArray(out, tokens, pos, path, blocks, childLayerValues)
	case tokenString:
		// Check if there's a block or child layer value for this path
		if val, ok := childLayerValues[path]; ok {
			out.WriteString(tok.prefix)
			out.WriteString(escapeJSONString(val, w.cfg.EscapeForwardSlashes))
			*pos++
		} else if block, ok := blocks.take(path); ok {
			text := w.blockText(block)
			out.WriteString(tok.prefix)
			out.WriteString(escapeJSONString(text, w.cfg.EscapeForwardSlashes))
			*pos++
		} else {
			// Not a translatable string: preserve original raw bytes
			out.WriteString(tok.prefix)
			out.WriteString(tok.raw)
			*pos++
		}
	default:
		// Non-string value: write as-is
		out.WriteString(tok.prefix)
		out.WriteString(tok.raw)
		*pos++
	}
}

// writeTokenObject writes a JSON object, replacing string values.
func (w *Writer) writeTokenObject(out *strings.Builder, tokens []token, pos *int,
	parentPath string, blocks pathBlocks, childLayerValues map[string]string) {

	out.WriteString(tokens[*pos].prefix)
	out.WriteString("{")
	*pos++

	for *pos < len(tokens) {
		tok := tokens[*pos]
		if tok.typ == tokenObjectEnd {
			out.WriteString(tok.prefix)
			out.WriteString("}")
			*pos++
			return
		}
		if tok.typ == tokenComma {
			out.WriteString(tok.prefix)
			out.WriteString(",")
			*pos++
			continue
		}
		if tok.typ == tokenString {
			key := tok.value
			out.WriteString(tok.prefix)
			out.WriteString(tok.raw) // preserve original key formatting
			*pos++

			// Write colon
			if *pos < len(tokens) && tokens[*pos].typ == tokenColon {
				out.WriteString(tokens[*pos].prefix)
				out.WriteString(":")
				*pos++
			}

			childPath := key
			if parentPath != "" {
				childPath = parentPath + "." + key
			}
			w.writeTokenValue(out, tokens, pos, childPath, blocks, childLayerValues)
			continue
		}

		// Unexpected token inside an object, only reachable on malformed input
		// that the lenient scanner accepted. Emit it verbatim and advance so the
		// writer always makes progress (mirrors the reader's walkTokenObject and
		// avoids an infinite loop / hang).
		out.WriteString(tok.prefix)
		out.WriteString(tok.raw)
		*pos++
	}
}

// writeTokenArray writes a JSON array, replacing string values.
func (w *Writer) writeTokenArray(out *strings.Builder, tokens []token, pos *int,
	parentPath string, blocks pathBlocks, childLayerValues map[string]string) {

	out.WriteString(tokens[*pos].prefix)
	out.WriteString("[")
	*pos++

	index := 0
	for *pos < len(tokens) {
		tok := tokens[*pos]
		if tok.typ == tokenArrayEnd {
			out.WriteString(tok.prefix)
			out.WriteString("]")
			*pos++
			return
		}
		if tok.typ == tokenComma {
			out.WriteString(tok.prefix)
			out.WriteString(",")
			*pos++
			continue
		}

		childPath := parentPath + "[" + strconv.Itoa(index) + "]"
		w.writeTokenValue(out, tokens, pos, childPath, blocks, childLayerValues)
		index++
	}
}

// reconstructFromBlocks builds JSON from scratch when no original is available.
// This is the fallback path, and it does not preserve original formatting.
func (w *Writer) reconstructFromBlocks(blocks map[string]*model.Block, childLayerValues map[string]string) error {
	if len(blocks) == 0 && len(childLayerValues) == 0 {
		_, err := w.Output.Write([]byte("{}"))
		return err
	}

	root := w.buildTree(blocks, childLayerValues)

	var buf strings.Builder
	w.writeJSON(&buf, root, 0)
	buf.WriteString("\n")

	_, writeErr := io.WriteString(w.Output, buf.String())
	return writeErr
}

// buildTree reconstructs a JSON value tree from blocks and child layer values.
func (w *Writer) buildTree(blocks map[string]*model.Block, childLayerValues map[string]string) any {
	root := newOrderedMap()

	for name, block := range blocks {
		text := w.blockText(block)
		setNestedPath(root, name, text)
	}
	for path, val := range childLayerValues {
		setNestedPath(root, path, val)
	}

	return root
}

// writeJSON writes a JSON value with indentation.
func (w *Writer) writeJSON(buf *strings.Builder, value any, indent int) {
	switch v := value.(type) {
	case *orderedMap:
		buf.WriteString("{\n")
		for i, key := range v.keys {
			w.writeIndent(buf, indent+1)
			buf.WriteString(escapeJSONString(key, w.cfg.EscapeForwardSlashes))
			buf.WriteString(": ")
			w.writeJSON(buf, v.values[key], indent+1)
			if i < len(v.keys)-1 {
				buf.WriteString(",")
			}
			buf.WriteString("\n")
		}
		w.writeIndent(buf, indent)
		buf.WriteString("}")
	case *[]any:
		w.writeJSON(buf, *v, indent)
	case []any:
		buf.WriteString("[\n")
		for i, elem := range v {
			w.writeIndent(buf, indent+1)
			w.writeJSON(buf, elem, indent+1)
			if i < len(v)-1 {
				buf.WriteString(",")
			}
			buf.WriteString("\n")
		}
		w.writeIndent(buf, indent)
		buf.WriteString("]")
	case string:
		buf.WriteString(escapeJSONString(v, w.cfg.EscapeForwardSlashes))
	default:
		buf.WriteString(fmt.Sprintf("%v", v))
	}
}

func (w *Writer) writeIndent(buf *strings.Builder, level int) {
	for range level {
		buf.WriteString("  ")
	}
}

// A non-translatable block is the source's own bytes, whatever target it is
// carrying. `translatable: false` is the reader's answer to "may this be
// rewritten", derived from the collection's extraction rules. A target on such
// a block is leftover state, not a translation someone decided on. It was
// written when the rules were broader, or by a pass that did not consult them.
//
// Writing it out is how `tools.case-transform.category: "text-processing"`
// became `"tekstbehandling"` in a committed catalog: an identifier that a
// group-by splits on and an overlay matches its master by, rewritten into
// something that matches nothing. The extraction rule was already right and the
// blocks were already marked correctly; nothing asked them on the way out.
//
// The text is the block's runs with each inline code's data written back: a
// value the code finder split into text and placeholders is written whole.
func (w *Writer) blockText(block *model.Block) string {
	if w.writesTarget(block) {
		return model.RenderRunsWithData(block.TargetRuns(w.Locale))
	}
	return model.RenderRunsWithData(format.AuthoritativeRuns(block))
}

// writesTarget reports whether the writer writes block's translation rather
// than its source.
func (w *Writer) writesTarget(block *model.Block) bool {
	return !w.Locale.IsEmpty() && block.Translatable && block.HasTarget(w.Locale)
}

// orderedMap preserves key insertion order.
type orderedMap struct {
	keys   []string
	values map[string]any
}

func newOrderedMap() *orderedMap {
	return &orderedMap{values: make(map[string]any)}
}

func (m *orderedMap) set(key string, val any) {
	if _, exists := m.values[key]; !exists {
		m.keys = append(m.keys, key)
	}
	m.values[key] = val
}

func (m *orderedMap) get(key string) (any, bool) {
	v, ok := m.values[key]
	return v, ok
}

// setNestedPath sets a value at the given dotted/bracketed path in an orderedMap.
func setNestedPath(root *orderedMap, path string, value any) {
	parts := parsePath(path)
	if len(parts) == 0 {
		return
	}

	current := any(root)
	for i, part := range parts {
		isLast := i == len(parts)-1

		if idx, isIndex := parseIndex(part); isIndex {
			arr, ok := current.(*[]any)
			if !ok {
				var a []any
				arr = &a
			}
			for len(*arr) <= idx {
				*arr = append(*arr, nil)
			}
			if isLast {
				(*arr)[idx] = value
			} else {
				if (*arr)[idx] == nil {
					nextPart := parts[i+1]
					if _, nextIsIndex := parseIndex(nextPart); nextIsIndex {
						var a []any
						(*arr)[idx] = &a
					} else {
						(*arr)[idx] = newOrderedMap()
					}
				}
				current = (*arr)[idx]
			}
		} else {
			obj, ok := current.(*orderedMap)
			if !ok {
				return
			}
			if isLast {
				obj.set(part, value)
			} else {
				existing, exists := obj.get(part)
				if !exists {
					nextPart := parts[i+1]
					if _, nextIsIndex := parseIndex(nextPart); nextIsIndex {
						var a []any
						obj.set(part, &a)
						current = &a
					} else {
						child := newOrderedMap()
						obj.set(part, child)
						current = child
					}
				} else {
					current = existing
				}
			}
		}
	}
}

func parsePath(path string) []string {
	var parts []string
	current := strings.Builder{}
	for i := 0; i < len(path); i++ {
		ch := path[i]
		switch ch {
		case '.':
			if current.Len() > 0 {
				parts = append(parts, current.String())
				current.Reset()
			}
		case '[':
			if current.Len() > 0 {
				parts = append(parts, current.String())
				current.Reset()
			}
			current.WriteByte('[')
			for i++; i < len(path) && path[i] != ']'; i++ {
				current.WriteByte(path[i])
			}
			current.WriteByte(']')
			parts = append(parts, current.String())
			current.Reset()
		default:
			current.WriteByte(ch)
		}
	}
	if current.Len() > 0 {
		parts = append(parts, current.String())
	}
	return parts
}

func parseIndex(part string) (int, bool) {
	if len(part) < 3 || part[0] != '[' || part[len(part)-1] != ']' {
		return 0, false
	}
	idx, err := strconv.Atoi(part[1 : len(part)-1])
	if err != nil {
		return 0, false
	}
	return idx, true
}
