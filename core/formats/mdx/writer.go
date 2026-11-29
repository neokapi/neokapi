package mdx

import (
	"context"
	"fmt"
	"io"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/markdown"
	"github.com/neokapi/neokapi/core/model"
)

// BlockPropLinePrefix is the markdown reader's per-block continuation-prefix
// property. The MDX reader delegates Markdown spans to the markdown reader,
// which stamps this property on multi-line paragraph/list/blockquote
// blocks; the MDX writer re-applies it the same way so those blocks keep
// their line shape on round-trip. Kept as a local constant (string value
// identical to markdown.BlockPropLinePrefix) so the MDX package needs no
// extra import surface. The markdown reader sets the property by this key.
const BlockPropLinePrefix = "md:line-prefix"

// BlockPropVerbatim marks a block the MDX reader surfaced as a verbatim slice
// of the source: a JSX text child or a GFM table cell (see content.go). Its
// runs already carry the source spelling, escapes included, so the writer
// emits them unchanged.
//
// The markdown writer's rendering re-escapes `|` in a table cell, which is
// right for the markdown reader (whose cells arrive unescaped) and wrong here:
// a cell holding `enum=fast\|thorough` would come back with a doubled
// backslash and break the byte round-trip.
const BlockPropVerbatim = "mdx:verbatim"

// BlockPropAttr names the JSX attribute whose quoted value a block is. A
// block of type jsx-text without it is a text child of an element.
const BlockPropAttr = "mdx:attr"

// blockTypeJSXText is the type of a JSX text child and of a JSX attribute
// value.
const blockTypeJSXText = "jsx-text"

// Writer implements DataFormatWriter for MDX files.
//
// It replays the MDX skeleton (built by the reader from the spliced
// per-span markdown skeletons plus verbatim opaque MDX regions),
// substituting each block ref with the block's rendered runs (target
// locale when present, source otherwise). Because opaque MDX regions were
// captured byte-for-byte and Markdown-span blocks render back to their
// source text when untranslated, an untranslated read→write reproduces the
// document exactly.
type Writer struct {
	format.BaseFormatWriter
	skeletonStore *format.SkeletonStore
	firstBlock    bool
}

// Ensure Writer implements SkeletonStoreConsumer.
var _ format.SkeletonStoreConsumer = (*Writer)(nil)

// NewWriter creates a new MDX writer.
//
// The writer is skeleton-bound: it replays an MDX file's own skeleton, with
// its ESM, JSX and expressions kept byte for byte, and has no way to write
// those from the content model. Without a skeleton it could only emit the
// Markdown spans, which is what the Markdown writer is for, so MDX is not a
// conversion target: `kconv --to mdx` is refused, and a document that should
// become MDX converts to Markdown.
func NewWriter() *Writer {
	return &Writer{
		FormatName:       "mdx",
		RequiresSkeleton: true,
		firstBlock:       true,
	}
}

// SetSkeletonStore sets the skeleton store for byte-exact output.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
	w.skeletonStore = store
}

// Write consumes Parts and writes reconstructed MDX.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	blocksByID := make(map[string]*model.Block)
	var orderedBlocks []*model.Block
	var dataParts []*model.Data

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
					orderedBlocks = append(orderedBlocks, block)
				}
			case model.PartData:
				if data, ok := part.Resource.(*model.Data); ok {
					dataParts = append(dataParts, data)
				}
			}
		}
	}
done:
	// Mode 1: Skeleton store (byte-exact, streaming-friendly).
	if w.skeletonStore != nil {
		return w.writeFromSkeleton(w.skeletonStore, blocksByID, w.Output)
	}

	// Mode 2: Build from blocks + data (fallback, best-effort ordering).
	return w.writeFromParts(orderedBlocks, dataParts, w.Output)
}

// writeFromSkeleton reads skeleton entries and fills in block content.
func (w *Writer) writeFromSkeleton(store *format.SkeletonStore, blocks map[string]*model.Block, out io.Writer) error {
	return format.BufferedSkeletonWrite(store, blocks, out, w.renderRef, nil)
}

// renderRef returns the bytes a SkeletonRef contributes for the given block.
// A nil block contributes nothing, matching a map miss.
func (w *Writer) renderRef(block *model.Block) ([]byte, error) {
	if block == nil {
		return nil, nil
	}
	return []byte(w.blockText(block)), nil
}

// writeFromParts reconstructs MDX without a skeleton store. It interleaves
// opaque MDX-region Data and code-block Data with rendered blocks in the
// order they were emitted is not tracked here, so this fallback
// concatenates the verbatim Data content and rendered block text. It is a
// best-effort path; the skeleton path is the faithful one and is always
// used by the pipeline (the reader registers as a SkeletonStoreEmitter).
func (w *Writer) writeFromParts(blocks []*model.Block, data []*model.Data, out io.Writer) error {
	// Without a skeleton there is no positional information linking opaque
	// regions to surrounding prose, so emit each block's text separated by
	// blank lines (mirrors the markdown writer's no-skeleton fallback) and
	// append opaque Data verbatim. This path is not exercised by the
	// pipeline but keeps the writer total.
	for _, block := range blocks {
		text := w.blockText(block)
		if !w.firstBlock {
			if _, err := fmt.Fprint(out, "\n\n"); err != nil {
				return err
			}
		}
		w.firstBlock = false
		if _, err := fmt.Fprint(out, text); err != nil {
			return err
		}
	}
	for _, d := range data {
		if content, ok := d.Properties["content"]; ok {
			if _, err := io.WriteString(out, content); err != nil {
				return err
			}
		}
	}
	return nil
}

// blockText returns the rendered text for a block, preferring the target
// locale's translation if available, falling back to source. Multi-line
// blocks whose source carried a per-line continuation prefix (set by the
// markdown reader via BlockPropLinePrefix) have that prefix re-inserted
// after every "\n" so blockquotes and indented continuations retain their
// original line shape, as the markdown writer does.
//
// A source an edit rewrote has the markup the edit added escaped (see
// editSyntax), so an edit's wording reaches the page as text and never as JSX,
// an expression or an import.
func (w *Writer) blockText(block *model.Block) string {
	runs := w.blockRuns(block)
	if runs == nil {
		return ""
	}
	usesSource := w.Locale.IsEmpty() || !block.HasTarget(w.Locale) || len(block.TargetRuns(w.Locale)) == 0
	if read, edited := block.SourceAsRead(); usesSource && edited {
		if isJSXTextChild(block) {
			return format.RenderEditedRuns(w.KeptRuns(block, runs), read, editSyntax)
		}
		rendered := markdown.RenderEditedSource(block, read, editSyntax)
		if block.Properties[BlockPropVerbatim] != "" {
			return rendered
		}
		return markdown.FinishBlockContent(block, rendered)
	}
	if block.Properties[BlockPropVerbatim] != "" {
		return model.RenderRunsWithData(w.KeptRuns(block, runs))
	}
	// Shared with the markdown writer and the reader's faithfulness
	// check: original-data rendering, front matter quoting, line-prefix.
	return markdown.RenderBlockContent(block, runs)
}

// blockRuns returns the target Run sequence for the configured locale, or
// the source Run sequence if no target is available.
func (w *Writer) blockRuns(block *model.Block) []model.Run {
	if !w.Locale.IsEmpty() && block.HasTarget(w.Locale) {
		if runs := block.TargetRuns(w.Locale); len(runs) > 0 {
			return runs
		}
	}
	if source := format.AuthoritativeRuns(block); len(source) > 0 {
		return source
	}
	return nil
}

var _ format.ContentKeeper = (*Writer)(nil)

// jsxEdgeSpace is the white space the reader leaves in the skeleton at the
// ends of a JSX text child.
const jsxEdgeSpace = " \t\r\n"

// KeptRuns implements format.ContentKeeper. MDX reads its prose through the
// Markdown reader, so a block of prose holds what Markdown keeps of it.
//
// A JSX text child holds no white space at its ends. The reader leaves the
// white space between a tag and the text beside it in the skeleton, so the
// space of `Click <Link>` stays when the text is translated, and the writer
// writes a translation or an edit without white space at its ends. A JSX
// attribute value is kept whole: its quotes hold every character.
func (w *Writer) KeptRuns(b *model.Block, runs []model.Run) []model.Run {
	if isJSXTextChild(b) {
		return format.TrimRunEdges(runs, jsxEdgeSpace)
	}
	return markdown.KeptRuns(b, runs)
}

// isJSXTextChild reports whether b is the text child of a JSX element.
func isJSXTextChild(b *model.Block) bool {
	return b != nil && b.Type == blockTypeJSXText && b.Properties[BlockPropAttr] == ""
}
