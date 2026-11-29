package properties

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// Writer implements DataFormatWriter for Java Properties files.
type Writer struct {
	format.BaseFormatWriter
	cfg           *Config
	skeletonStore *format.SkeletonStore
	firstLine     bool
}

// Ensure Writer implements SkeletonStoreConsumer, WriterConfigurable, and
// StreamingWriter.
var (
	_ format.SkeletonStoreConsumer = (*Writer)(nil)
	_ format.WriterConfigurable    = (*Writer)(nil)
	_ format.StreamingWriter       = (*Writer)(nil)
)

// StreamingWriter marks this writer as able to consume a streaming skeleton
// interleaved with the Part stream (Write → StreamSkeletonWrite). See [AD-005].
func (w *Writer) StreamingWriter() {}

// NewWriter creates a new Properties writer.
func NewWriter() *Writer {
	cfg := &Config{}
	cfg.Reset()
	return &Writer{
		FormatName: "properties",
		cfg:        cfg,
		firstLine:  true,
	}
}

// SetConfig replaces the writer's config. It is used to apply serialization
// knobs such as escape_extended_chars from parity tests, CLI introspection,
// and .kapi recipe loading.
func (w *Writer) SetConfig(cfg *Config) {
	if cfg != nil {
		w.cfg = cfg
	}
}

// WriterConfig implements format.WriterConfigurable, exposing the writer's
// Config so the flow/CLI plumbing can apply parameters (escape_extended_chars)
// via ApplyMap.
func (w *Writer) WriterConfig() format.DataFormatConfig {
	if w.cfg == nil {
		w.cfg = &Config{}
		w.cfg.Reset()
	}
	return w.cfg
}

// escapeExtended reports whether non-ASCII characters should be encoded as
// \uXXXX on output. Defaults to true (ISO-8859-1-safe) when no config set.
func (w *Writer) escapeExtended() bool {
	if w.cfg == nil {
		return true
	}
	return w.cfg.EscapeExtendedChars
}

// SetSkeletonStore sets the skeleton store for byte-exact output.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
	w.skeletonStore = store
}

// Write consumes Parts from a channel and writes reconstructed properties content.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	if w.skeletonStore != nil {
		if w.skeletonStore.IsStreaming() {
			return format.StreamSkeletonWrite(ctx, w.skeletonStore, parts, w.Output, w.renderRef, nil)
		}
		return w.writeWithSkeleton(ctx, parts)
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-parts:
			if !ok {
				return nil
			}
			if err := w.writePart(part); err != nil {
				return err
			}
		}
	}
}

// writeWithSkeleton collects all blocks, then reconstructs output from skeleton entries.
func (w *Writer) writeWithSkeleton(ctx context.Context, parts <-chan *model.Part) error {
	blocksByID := make(map[string]*model.Block)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-parts:
			if !ok {
				goto done
			}
			if part.Type == model.PartBlock {
				if block, ok := part.Resource.(*model.Block); ok {
					blocksByID[block.ID] = block
				}
			}
		}
	}
done:
	if err := w.skeletonStore.Flush(); err != nil {
		return fmt.Errorf("properties writer: flush skeleton: %w", err)
	}
	return w.writeFromSkeleton(blocksByID)
}

// writeFromSkeleton reads skeleton entries and fills in block content.
func (w *Writer) writeFromSkeleton(blocks map[string]*model.Block) error {
	return format.BufferedSkeletonWrite(w.skeletonStore, blocks, w.Output, w.renderRef, nil)
}

// renderRef returns the bytes a SkeletonRef contributes for the given block,
// shared by the buffered (writeFromSkeleton) and streaming (StreamSkeletonWrite)
// paths so both produce identical output. A nil block contributes nothing,
// matching the buffered path's map miss.
func (w *Writer) renderRef(block *model.Block) ([]byte, error) {
	if block == nil {
		return nil, nil
	}
	return []byte(w.blockValue(block)), nil
}

// blockValue returns the appropriate value text for skeleton output.
// If the block has a target translation, it encodes it. Otherwise it
// re-emits the line's original value bytes, byte-exact for an entry
// nothing touched, but only while those bytes still spell exactly the
// source being written.
//
// That condition makes a source edit (`kapi ksed -i`, `kapi apply`, the
// desktop's "apply fix") reach the file (#1473). The bytes cannot be
// decoded back to text here, because a .properties value carries \uXXXX
// escapes and backslash line continuations, so the test is against the text the
// reader recorded with them. See core/format.VerbatimFor.
//
// Inline-code Ph runs (created by the reader's codeFinder for HTML tags
// and Java escapes) are spliced back into the text via
// RenderRunsWithData; plain TargetText/SourceText would drop them.
func (w *Writer) blockValue(block *model.Block) string {
	if !w.Locale.IsEmpty() && block.HasTarget(w.Locale) {
		return encodePropertyValue(renderRunsText(block.TargetRuns(w.Locale)), w.escapeExtended())
	}
	source := renderRunsText(format.AuthoritativeRuns(block))
	if raw, ok := format.VerbatimFor(block, "rawValue", source); ok {
		return raw
	}
	return encodePropertyValue(source, w.escapeExtended())
}

func renderRunsText(runs []model.Run) string {
	return model.RenderRunsWithData(runs)
}

func (w *Writer) writePart(part *model.Part) error {
	switch part.Type {
	case model.PartBlock:
		return w.writeBlock(part)
	case model.PartData:
		return w.writeData(part)
	default:
		return nil
	}
}

func (w *Writer) writeBlock(part *model.Part) error {
	block, ok := part.Resource.(*model.Block)
	if !ok {
		return errors.New("properties writer: expected Block resource")
	}

	// Use target text if available, otherwise source text. Render with
	// inline-code Ph data spliced back in so codeFinder-extracted HTML
	// markup survives the round-trip.
	var text string
	if !w.Locale.IsEmpty() && block.HasTarget(w.Locale) {
		text = renderRunsText(block.TargetRuns(w.Locale))
	} else {
		text = renderRunsText(format.AuthoritativeRuns(block))
	}

	// Encode unicode escapes for non-ASCII characters
	text = encodePropertyValue(text, w.escapeExtended())

	sep := "="
	if s, ok := block.Properties["separator"]; ok && s != "" {
		sep = s
	}

	w.writeLine()
	_, err := fmt.Fprintf(w.Output, "%s%s%s", entryKey(block), sep, text)
	return err
}

// entryKey returns the key to write for a block. The block's name is the key in
// every ordinary case; a file that repeats a key gets a disambiguated name and
// the reader records the raw key separately, so writing the name back would
// invent a key the file never had. See PropKey.
func entryKey(block *model.Block) string {
	if key, ok := block.Properties[PropKey]; ok {
		return key
	}
	return block.Name
}

func (w *Writer) writeData(part *model.Part) error {
	data, ok := part.Resource.(*model.Data)
	if !ok {
		return errors.New("properties writer: expected Data resource")
	}

	switch data.Name {
	case "comment":
		comment := data.Properties["comment"]
		w.writeLine()
		_, err := fmt.Fprint(w.Output, comment)
		return err
	case "blank":
		w.writeLine()
		return nil
	}

	return nil
}

func (w *Writer) writeLine() {
	if !w.firstLine {
		fmt.Fprintln(w.Output)
	}
	w.firstLine = false
}

// encodePropertyValue writes a value so that java.util.Properties.load reads
// it back as s. A backslash is doubled. A line feed, a tab, a carriage return
// and a form feed are written as \n, \t, \r and \f, as Properties.store
// writes them. A character beyond ASCII is written as \uXXXX when
// escapeExtended is set, and as itself otherwise, as Okapi's
// setEscapeExtendedChars(false) does.
//
// A space, ':' or '=' that starts the value takes a backslash, as store
// writes it: load skips the white space after the separator, and takes a
// ':' or '=' there for the separator when the line's separator is a space.
// Store also escapes ':', '=', '#' and '!' elsewhere in a value; load needs
// no escape for them there, so the writer writes them as they are and
// writes no other backslash.
func encodePropertyValue(s string, escapeExtended bool) string {
	var buf strings.Builder
	for i, r := range s {
		switch {
		case r == '\\':
			buf.WriteString("\\\\")
		case r == '\n':
			buf.WriteString("\\n")
		case r == '\t':
			buf.WriteString("\\t")
		case r == '\r':
			buf.WriteString("\\r")
		case r == '\f':
			buf.WriteString("\\f")
		case r > 0xFFFF && escapeExtended:
			// \uXXXX holds one UTF-16 unit, so a character beyond the
			// Basic Multilingual Plane is written as its surrogate pair.
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&buf, "\\u%04x\\u%04x", hi, lo)
		case r > 127 && escapeExtended:
			fmt.Fprintf(&buf, "\\u%04x", r)
		case (r == ' ' || r == ':' || r == '=') && i == 0:
			buf.WriteByte('\\')
			buf.WriteRune(r)
		default:
			buf.WriteRune(r)
		}
	}
	return buf.String()
}
