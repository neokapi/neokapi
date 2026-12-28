package odf

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// Writer implements DataFormatWriter for ODF files.
//
// It reconstructs the package's XML streams from the skeleton this package's
// own reader wrote, which is the counterpart of that reader parsing them
// itself: no stream is delegated to a sub-format writer, so none can come back
// as anything but the stream it was.
type Writer struct {
	format.BaseFormatWriter
	skeletonStore *format.SkeletonStore
	// originalContent holds the source archive bytes when handed over via
	// SetOriginalContent. When sourcePath is set instead the source is
	// re-opened from disk in Write, avoiding a full second copy in memory
	// (#608, S2).
	originalContent []byte
	sourcePath      string
}

var _ format.OriginalContentSetter = (*Writer)(nil)
var _ format.SourcePathSetter = (*Writer)(nil)
var _ format.SkeletonStoreConsumer = (*Writer)(nil)

// NewWriter creates a new ODF writer.
func NewWriter() *Writer {
	return &Writer{
		FormatName:       "odf",
		RequiresSkeleton: true,
		Binary:           true,
	}
}

// SetSkeletonStore sets the skeleton store for streaming reconstruction.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
	w.skeletonStore = store
}

// SetOriginalContent sets the original document bytes for reconstruction.
func (w *Writer) SetOriginalContent(content []byte) {
	w.originalContent = content
}

// SetSourcePath records the path to the original ODF so Write can re-open
// it from disk instead of holding a full in-memory copy. When set it
// takes precedence over SetOriginalContent (#608, S2).
func (w *Writer) SetSourcePath(path string) {
	w.sourcePath = path
}

// Write consumes Parts and writes the reconstructed ODF document.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	// Collect all blocks keyed by ID. The document's text sits in XML
	// members, so text XML 1.0 cannot carry is refused before a byte is
	// written.
	blocks := make(map[string]*model.Block)
	var unwritable error
	for part := range parts {
		if part.Type == model.PartBlock {
			if b, ok := part.Resource.(*model.Block); ok {
				blocks[b.ID] = b
				if unwritable == nil {
					unwritable = format.CheckXMLBlock("odf", b)
				}
			}
		}
	}
	if unwritable != nil {
		return unwritable
	}

	// Resolve the source archive: prefer re-opening from the path (no
	// second in-memory copy) and fall back to held bytes.
	if w.sourcePath == "" && w.originalContent == nil {
		return errors.New("odf: writer requires original content for reconstruction")
	}
	var origZR *zip.Reader
	if w.sourcePath != "" {
		zrc, err := zip.OpenReader(w.sourcePath)
		if err != nil {
			return fmt.Errorf("odf: open source %q: %w", w.sourcePath, err)
		}
		defer zrc.Close()
		origZR = &zrc.Reader
	} else {
		zr, err := zip.NewReader(bytes.NewReader(w.originalContent), int64(len(w.originalContent)))
		if err != nil {
			return fmt.Errorf("odf: invalid original ZIP: %w", err)
		}
		origZR = zr
	}

	// Create output ZIP
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// If we have a skeleton store, use skeleton-based reconstruction
	if w.skeletonStore != nil {
		if err := w.skeletonStore.Flush(); err != nil {
			return fmt.Errorf("odf: skeleton flush: %w", err)
		}
		if err := w.writeFromSkeleton(origZR, zw, blocks); err != nil {
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
		_, werr := w.Output.Write(buf.Bytes())
		return werr
	}

	// Fallback: reparse-based reconstruction
	if err := w.writeFromReparse(origZR, zw, blocks); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	_, werr := w.Output.Write(buf.Bytes())
	return werr
}

// writeFromSkeleton reconstructs translatable XML parts using the skeleton store.
func (w *Writer) writeFromSkeleton(origZR *zip.Reader, zw *zip.Writer,
	blocks map[string]*model.Block) error {

	// Read all skeleton entries, splitting by part-boundary markers
	partContents := make(map[string][]byte)
	var currentPart string
	var currentBuf bytes.Buffer
	// pendingOriginal holds the source bytes the next ref may replay, with the
	// rendering that entry expects while the block is unedited. An original
	// applies to the ref that immediately follows it, so any other entry
	// between the two drops it.
	var pendingOriginal, pendingRendered []byte

	for {
		entry, err := w.skeletonStore.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("odf: reading skeleton: %w", err)
		}
		if entry.Type != format.SkeletonOriginal && entry.Type != format.SkeletonRef {
			pendingOriginal, pendingRendered = nil, nil
		}

		switch entry.Type {
		case format.SkeletonText:
			if currentPart != "" {
				currentBuf.Write(entry.Data)
			}

		case format.SkeletonOriginal:
			rendered, original, ok := format.DecodeSkeletonPair(entry.Data)
			if !ok {
				continue
			}
			pendingRendered, pendingOriginal = rendered, original

		case format.SkeletonRef:
			refID := string(entry.Data)
			original, expected := pendingOriginal, pendingRendered
			pendingOriginal, pendingRendered = nil, nil

			// Check for part-boundary markers
			if after, ok := strings.CutPrefix(refID, skelPartStartPrefix); ok {
				currentPart = after
				currentBuf.Reset()
				continue
			}
			if after, ok := strings.CutPrefix(refID, skelPartEndPrefix); ok {
				partPath := after
				if currentBuf.Len() > 0 {
					partContents[partPath] = append([]byte{}, currentBuf.Bytes()...)
				}
				currentPart = ""
				currentBuf.Reset()
				continue
			}

			// Regular block ref: render translated text
			if currentPart != "" {
				if block, ok := blocks[refID]; ok {
					tag := startTagBefore(currentBuf.Bytes())
					text := w.getBlockText(block, tag, "")
					// Extraction resolved markup this element held into plain
					// characters, and nothing has edited the block since:
					// replay the bytes the document had rather than the
					// resolved reading of them.
					if original != nil && text == string(expected) {
						text = string(original)
					} else if quotes := plainQuotes(string(original)); quotes != "" && tag != nil {
						text = w.getBlockText(block, tag, quotes)
					}
					currentBuf.WriteString(text)
				}
			}
		}
	}

	// Write output ZIP: replace translatable parts with skeleton-reconstructed content
	for _, f := range origZR.File {
		if content, ok := partContents[f.Name]; ok && len(content) > 0 {
			if err := safeio.RewriteEntry(zw, f, content); err != nil {
				return err
			}
		} else if f.Name == "mimetype" {
			origData, err := readZipFile(f)
			if err != nil {
				return err
			}
			if err := safeio.WriteStored(zw, f.Name, origData); err != nil {
				return err
			}
		} else {
			// Copy unchanged
			if err := safeio.CopyEntry(zw, f); err != nil {
				return err
			}
		}
	}

	return nil
}

// writeFromReparse copies the original ZIP, replacing translatable content
// in content.xml and styles.xml using XML reparse (fallback without skeleton).
func (w *Writer) writeFromReparse(origZR *zip.Reader, zw *zip.Writer,
	blocks map[string]*model.Block) error {

	for _, f := range origZR.File {
		if f.Name == "content.xml" || f.Name == "styles.xml" || f.Name == "meta.xml" {
			// Replace translatable content in XML files
			origData, err := readZipFile(f)
			if err != nil {
				return fmt.Errorf("odf: reading %s: %w", f.Name, err)
			}

			newData, err := w.replaceContent(origData, blocks)
			if err != nil {
				return fmt.Errorf("odf: replacing content in %s: %w", f.Name, err)
			}

			if err := safeio.RewriteEntry(zw, f, newData); err != nil {
				return err
			}
		} else if f.Name == "mimetype" {
			origData, err := readZipFile(f)
			if err != nil {
				return err
			}
			if err := safeio.WriteStored(zw, f.Name, origData); err != nil {
				return err
			}
		} else {
			// Copy unchanged
			if err := safeio.CopyEntry(zw, f); err != nil {
				return err
			}
		}
	}

	return nil
}

// replaceContent replaces the text of translatable elements in an ODF XML document.
// It walks the XML tree and replaces text in translatable elements
// with target text from the collected blocks.
func (w *Writer) replaceContent(data []byte, blocks map[string]*model.Block) ([]byte, error) {
	// Build a block index by matching source text
	blockByText := make(map[string]*model.Block)
	for _, b := range blocks {
		blockByText[b.SourceText()] = b
	}

	d := xml.NewDecoder(bytes.NewReader(data))
	var output bytes.Buffer
	enc := xml.NewEncoder(&output)

	var elementStack []xml.Name
	var textBuf strings.Builder
	var tokenBuf []xml.Token
	inTranslatable := false
	var translatableDepth int

	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			elementStack = append(elementStack, t.Name)
			t = t.Copy()

			if isTranslatableElement(t.Name) && !inTranslatable {
				inTranslatable = true
				translatableDepth = len(elementStack)
				textBuf.Reset()
				tokenBuf = []xml.Token{t}
			} else if inTranslatable {
				tokenBuf = append(tokenBuf, t)
				// Skip text collection for inline elements; we collect their CharData
			} else {
				if err := enc.EncodeToken(t); err != nil {
					return nil, err
				}
			}

		case xml.CharData:
			if inTranslatable {
				textBuf.Write(t)
				tokenBuf = append(tokenBuf, t.Copy())
			} else {
				if err := enc.EncodeToken(t.Copy()); err != nil {
					return nil, err
				}
			}

		case xml.EndElement:
			if inTranslatable {
				tokenBuf = append(tokenBuf, t)

				if len(elementStack) == translatableDepth {
					// End of translatable element: check for replacement
					text := strings.TrimSpace(textBuf.String())
					if block, ok := blockByText[text]; ok {
						replacement := w.getBlockText(block, nil, "")
						// Write the start element
						if err := enc.EncodeToken(tokenBuf[0]); err != nil {
							return nil, err
						}
						// Write replaced text
						if err := enc.EncodeToken(xml.CharData(replacement)); err != nil {
							return nil, err
						}
						// Write the end element
						if err := enc.EncodeToken(t); err != nil {
							return nil, err
						}
					} else {
						// No replacement: write original tokens
						for _, tok := range tokenBuf {
							if err := enc.EncodeToken(tok); err != nil {
								return nil, err
							}
						}
					}
					inTranslatable = false
					tokenBuf = nil
				}
			} else {
				if err := enc.EncodeToken(t); err != nil {
					return nil, err
				}
			}

			if len(elementStack) > 0 {
				elementStack = elementStack[:len(elementStack)-1]
			}

		case xml.ProcInst:
			if inTranslatable {
				tokenBuf = append(tokenBuf, t.Copy())
			} else {
				if err := enc.EncodeToken(t.Copy()); err != nil {
					return nil, err
				}
			}

		case xml.Comment:
			if inTranslatable {
				tokenBuf = append(tokenBuf, t.Copy())
			} else {
				if err := enc.EncodeToken(t.Copy()); err != nil {
					return nil, err
				}
			}

		case xml.Directive:
			if inTranslatable {
				tokenBuf = append(tokenBuf, t.Copy())
			} else {
				if err := enc.EncodeToken(t.Copy()); err != nil {
					return nil, err
				}
			}
		}
	}

	if err := enc.Flush(); err != nil {
		return nil, err
	}

	return output.Bytes(), nil
}

// startTagBefore returns the start tag at the end of written, whose content a
// block reference holds. It returns nil when the reference is inside a tag,
// in an attribute value.
func startTagBefore(written []byte) []byte {
	if !bytes.HasSuffix(written, []byte(">")) {
		return nil
	}
	return written[max(0, bytes.LastIndexByte(written, '<')):]
}

// getBlockText returns the XML of a block's text: the translation for the
// writer's locale, or the source where the block has none. tag is the start
// tag of the element the block fills, and quotes are the quotation marks to
// write as they are.
func (w *Writer) getBlockText(block *model.Block, tag []byte, quotes string) string {
	if !w.Locale.IsEmpty() && block.HasTarget(w.Locale) {
		return renderRunsForODF(block.TargetRuns(w.Locale), tag, quotes)
	}
	return renderRunsForODF(block.SourceRuns(), tag, quotes)
}

// plainQuotes returns the quotation marks that the content of an element has as
// plain characters in its text. LibreOffice writes a character reference for
// both, and other programs write the character.
func plainQuotes(content string) string {
	quotes := ""
	for content != "" {
		text, rest, _ := strings.Cut(content, "<")
		for _, q := range []string{`"`, `'`} {
			if strings.Contains(text, q) && !strings.Contains(quotes, q) {
				quotes += q
			}
		}
		_, content, _ = strings.Cut(rest, ">")
	}
	return quotes
}

// odfEscapeText XML-escapes the five XML special characters in CharData
// position, except the quotation marks in quotes. Mirrors what an XML writer
// would do for any text emitted between tags. core/xmlesc.Text leaves `"` and
// `'` as they are; this one escapes them too, because the text can go into an
// attribute value.
func odfEscapeText(s, quotes string) string {
	if !strings.ContainsAny(s, "<>&\"'") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	for _, r := range s {
		if strings.ContainsRune(quotes, r) {
			b.WriteRune(r)
			continue
		}
		switch r {
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '&':
			b.WriteString("&amp;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// renderRunsForODF renders one side of a block into the XML of the element
// that tag opens. Text is escaped, with its white space as the element keeps
// it (see [paragraphText]), and each inline code is written as the markup the
// reader read, so a code goes back around the text it was read from. The
// reader calls it too, on the runs it makes a block from, so the text it pairs
// with a SkeletonOriginal is the text this writer compares with. quotes are the
// quotation marks to write as they are.
func renderRunsForODF(runs []model.Run, tag []byte, quotes string) string {
	prefix, flow := paragraphPrefix(tag)
	text := newParagraphText(flow)
	text.quotes = quotes
	var b strings.Builder
	renderRunsForODFTo(&b, text, prefix, runs)
	return b.String()
}

func renderRunsForODFTo(buf *strings.Builder, text *paragraphText, prefix string, runs []model.Run) {
	for _, r := range runs {
		switch {
		case r.Text != nil:
			text.write(buf, prefix, r.Text.Text)
		case r.Ph != nil:
			buf.WriteString(r.Ph.Data)
			if r.Ph.Type == lineBreakType {
				text.visible()
			}
		case r.PcOpen != nil:
			buf.WriteString(r.PcOpen.Data)
			text.open(r.PcOpen.Type)
		case r.PcClose != nil:
			buf.WriteString(r.PcClose.Data)
			text.close()
		case r.Sub != nil:
			buf.WriteString(r.Sub.Ref)
		case r.Plural != nil:
			renderRunsForODFTo(buf, text, prefix, r.Plural.DefaultForm())
		case r.Select != nil:
			renderRunsForODFTo(buf, text, prefix, r.Select.DefaultCase())
		}
	}
}
