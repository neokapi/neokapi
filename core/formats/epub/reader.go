package epub

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/formats/internal/css"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// Reader implements DataFormatReader for EPUB e-book files.
type Reader struct {
	format.BaseFormatReader
	cfg           *Config
	resolver      format.SubfilterResolver
	tmpFile       string // path to temp file backing the ZIP
	skeletonStore *format.SkeletonStore
	layerSeq      int // counter for generating unique child layer IDs
	sheets        styleSheets
}

var _ format.SkeletonStoreEmitter = (*Reader)(nil)
var _ format.SubfilterAware = (*Reader)(nil)

// NewReader creates a new EPUB reader.
func NewReader() *Reader {
	cfg := &Config{}
	return &Reader{
		FormatName:        "epub",
		FormatDisplayName: "EPUB E-Book",
		FormatMimeType:    "application/epub+zip",
		FormatExtensions:  []string{".epub"},
		Cfg:               cfg,
		cfg:               cfg,
	}
}

// SetSubfilterResolver sets the resolver for creating sub-format readers.
func (r *Reader) SetSubfilterResolver(resolver format.SubfilterResolver) {
	r.resolver = resolver
}

// SetSkeletonStore sets the skeleton store for streaming skeleton output.
func (r *Reader) SetSkeletonStore(store *format.SkeletonStore) {
	r.skeletonStore = store
}

// Signature returns detection metadata for this format.
func (r *Reader) Signature() format.FormatSignature {
	return format.FormatSignature{
		MIMETypes:  []string{"application/epub+zip"},
		Extensions: []string{".epub"},
		MagicBytes: [][]byte{{0x50, 0x4B, 0x03, 0x04}},
		Sniff: func(data []byte) bool {
			// Check for "mimetype" entry with "application/epub+zip"
			return bytes.Contains(data, []byte("application/epub+zip"))
		},
		Binary: true,
	}
}

// Open opens a RawDocument for reading.
//
// A document that offers random access (a file handle) is read where it lies.
// Otherwise its bytes are spilled to a temp file rather than buffered: a ZIP
// needs random access either way, and disk is the cheaper place to hold a
// package whose bulk is embedded media.
func (r *Reader) Open(ctx context.Context, doc *model.RawDocument) error {
	if doc == nil || doc.Reader == nil {
		return errors.New("epub: nil document or reader")
	}
	r.Doc = doc

	if _, _, ok := doc.RandomAccess(); ok {
		return nil
	}

	// Write content to a temp file so zip.OpenReader can use it
	f, err := os.CreateTemp("", "neokapi-epub-*.zip")
	if err != nil {
		return fmt.Errorf("epub: creating temp file: %w", err)
	}
	r.tmpFile = f.Name()

	if _, err := io.Copy(f, doc.Reader); err != nil {
		f.Close()
		os.Remove(r.tmpFile)
		r.tmpFile = ""
		return fmt.Errorf("epub: writing temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(r.tmpFile)
		r.tmpFile = ""
		return fmt.Errorf("epub: closing temp file: %w", err)
	}

	return nil
}

// Read returns a channel of PartResults.
func (r *Reader) Read(ctx context.Context) <-chan model.PartResult {
	return format.StreamParts(ctx, func(ctx context.Context, ch chan<- model.PartResult) error {
		r.readContent(ctx, ch)
		return nil
	})
}

// container.xml structure
type container struct {
	Rootfiles []rootfile `xml:"rootfiles>rootfile"`
}

type rootfile struct {
	FullPath  string `xml:"full-path,attr"`
	MediaType string `xml:"media-type,attr"`
}

// OPF package document structure
type opfPackage struct {
	Metadata opfMetadata `xml:"metadata"`
	Manifest opfManifest `xml:"manifest"`
	Spine    opfSpine    `xml:"spine"`
}

// opfMetadata captures the Dublin Core bibliographic fields the reader
// surfaces as non-translatable context blocks (visible to ingestion/LLM
// consumers, skipped by MT). dc:identifier is intentionally NOT captured,
// it is an opaque ID, not prose, and stays buried in skeleton.
type opfMetadata struct {
	Title       []string `xml:"http://purl.org/dc/elements/1.1/ title"`
	Creator     []string `xml:"http://purl.org/dc/elements/1.1/ creator"`
	Subject     []string `xml:"http://purl.org/dc/elements/1.1/ subject"`
	Description []string `xml:"http://purl.org/dc/elements/1.1/ description"`
}

type opfManifest struct {
	Items []opfItem `xml:"item"`
}

type opfItem struct {
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	MediaType  string `xml:"media-type,attr"`
	Properties string `xml:"properties,attr"`
}

// opfInfo is the parsed view of the Package Document the reader needs:
// the resolved reading-order spine, the bibliographic metadata, and a
// manifest indexed by resolved ZIP-entry path (for NCX/nav detection).
type opfInfo struct {
	spine          []string
	metadata       opfMetadata
	manifestByPath map[string]opfItem
}

type opfSpine struct {
	ItemRefs []opfItemRef `xml:"itemref"`
}

type opfItemRef struct {
	IDRef string `xml:"idref,attr"`
}

// Skeleton part-boundary markers. The writer uses these to split the
// single skeleton stream into per-ZIP-entry segments.
const (
	skelPartStartPrefix = "@@SKEL_PART_START@@"
	skelPartEndPrefix   = "@@SKEL_PART_END@@"
)

// propXHTMLText names the capture under which the reader records a block's text
// exactly as it stood in the original XHTML. Only the witness is recorded (via
// format.RecordVerbatimText), there are no separate verbatim bytes, because the
// bytes the writer preserves are the surrounding XHTML entry, not the block.
//
// The package-rewrite write path (Writer.writeEPUB, taken when no skeleton store
// was wired) locates the span to replace by matching text against the original
// entry. That needle must be this witness, not the block's live source: keyed on
// the live source the match is tautological and an edited block silently fails to
// match anything (#1482). See format.VerbatimText.
const propXHTMLText = "epub.xhtml"

// openArchive opens the document's ZIP: in place over the caller's random
// access when Open found some, otherwise from the temp file Open spilled it to.
// The returned func releases the archive and is always safe to call.
func (r *Reader) openArchive() (*zip.Reader, func(), error) {
	noop := func() {}

	var zr *zip.Reader
	closeArchive := noop
	if ra, size, ok := r.Doc.RandomAccess(); ok {
		if err := safeio.DefaultBudget().CheckSize(size); err != nil {
			return nil, noop, fmt.Errorf("epub: %w", err)
		}
		var err error
		if zr, err = zip.NewReader(ra, size); err != nil {
			return nil, noop, fmt.Errorf("epub: opening zip: %w", err)
		}
	} else {
		zrc, err := zip.OpenReader(r.tmpFile)
		if err != nil {
			return nil, noop, fmt.Errorf("epub: opening zip: %w", err)
		}
		zr, closeArchive = &zrc.Reader, func() { zrc.Close() }
	}

	// Validate the archive against the shared safeio budget before reading any
	// entry; per-entry reads are additionally bounded in readEntry.
	if err := safeio.DefaultZipLimits.CheckReader(zr); err != nil {
		closeArchive()
		return nil, noop, fmt.Errorf("epub: %w", err)
	}
	return zr, closeArchive, nil
}

func (r *Reader) readContent(ctx context.Context, ch chan<- model.PartResult) {
	locale := r.Doc.SourceLocale
	if locale.IsEmpty() {
		locale = model.LocaleEnglish
	}

	rootLayer := &model.Layer{
		ID:       "doc1",
		Name:     r.Doc.URI,
		Format:   "epub",
		Locale:   locale,
		Encoding: r.Doc.Encoding,
		MimeType: "application/epub+zip",
	}
	if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerStart, Resource: rootLayer}) {
		return
	}

	zr, closeArchive, err := r.openArchive()
	if err != nil {
		r.emitError(ch, err)
		return
	}
	defer closeArchive()

	// Build file map
	fileMap := make(map[string]*zip.File)
	for _, f := range zr.File {
		fileMap[f.Name] = f
	}
	r.sheets = styleSheets{files: fileMap, read: map[string]*css.Sheet{}}

	// Parse container.xml to find OPF
	opfPath, err := r.findOPF(fileMap)
	if err != nil {
		r.emitError(ch, err)
		return
	}

	// Parse OPF to find spine items, metadata, and the manifest index.
	info, err := r.parseOPF(fileMap, opfPath)
	if err != nil {
		r.emitError(ch, err)
		return
	}
	spineItems := info.spine

	blockCounter := 0
	layerCounter := 1
	dataCounter := 0

	// Surface OPF Dublin Core metadata (dc:title/dc:creator/dc:subject/
	// dc:description) as non-translatable context blocks. dc:identifier stays
	// in skeleton. Gated behind the surfacing flag so the flag-off (parity)
	// part stream stays byte-identical (the OPF is otherwise skipped entirely).
	if r.cfg.ExtractNonTranslatableContent() {
		if !r.emitOPFMetadata(ctx, ch, info.metadata, opfPath, &blockCounter) {
			return
		}
	}

	// Process each spine item (content document)
	for _, itemPath := range spineItems {
		file, ok := fileMap[itemPath]
		if !ok {
			continue
		}

		content, err := r.readEntry(file)
		if err != nil {
			r.emitError(ch, fmt.Errorf("epub: reading %s: %w", itemPath, err))
			return
		}

		// When a subfilter resolver is available, route XHTML through the HTML reader
		if r.resolver != nil {
			r.layerSeq++
			childLayerID := fmt.Sprintf("sf%d", r.layerSeq)

			childLayer := &model.Layer{
				ID:       childLayerID,
				Name:     itemPath,
				Format:   "html",
				Locale:   locale,
				ParentID: rootLayer.ID,
				MimeType: "application/xhtml+xml",
				Properties: map[string]string{
					"subfilter.source": "epub",
					"entry":            itemPath,
				},
			}

			// Emit skeleton part-boundary marker for subfiltered content
			r.skelPartStart(itemPath)
			if r.skeletonStore != nil {
				r.skeletonStore.WriteRef("layer:" + itemPath)
			}
			r.skelPartEnd(itemPath)

			r.emitSubfiltered(ctx, ch, content, itemPath, rootLayer.ID, childLayer, &blockCounter)
			continue
		}

		// Fallback: extract XHTML text directly
		layerCounter++
		childLayer := &model.Layer{
			ID:       fmt.Sprintf("layer%d", layerCounter),
			Name:     itemPath,
			Format:   "epub",
			Locale:   locale,
			ParentID: rootLayer.ID,
			MimeType: "application/xhtml+xml",
		}
		if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerStart, Resource: childLayer}) {
			return
		}

		// Emit skeleton part-boundary marker
		r.skelPartStart(itemPath)

		r.extractAndEmitXHTML(ctx, ch, content, itemPath, &blockCounter)

		// Flush and close skeleton part
		r.skelFlush()
		r.skelPartEnd(itemPath)

		if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: childLayer}) {
			return
		}
	}

	// Emit non-content files as Data
	spineSet := make(map[string]bool)
	for _, item := range spineItems {
		spineSet[item] = true
	}
	for _, file := range zr.File {
		if file.FileInfo().IsDir() || spineSet[file.Name] {
			continue
		}
		// Skip structural EPUB files (container.xml, OPF).
		if file.Name == "META-INF/container.xml" || file.Name == opfPath {
			continue
		}
		if file.Name == "mimetype" {
			continue
		}

		// Surface navigation labels (NCX <navLabel><text>, EPUB3 nav-doc <a>
		// link text) as non-translatable context blocks. The file itself still
		// rides through unchanged as the Data part below, so the round-trip is
		// byte-exact and (flag off) the part stream is unchanged for parity.
		if r.cfg.ExtractNonTranslatableContent() {
			switch {
			case isNCXEntry(file.Name, info.manifestByPath):
				if content, err := r.readEntry(file); err == nil {
					if !r.emitNCXLabels(ctx, ch, content, file.Name, &blockCounter) {
						return
					}
				}
			case isNavEntry(file.Name, info.manifestByPath):
				if content, err := r.readEntry(file); err == nil {
					if !r.emitNavLabels(ctx, ch, content, file.Name, &blockCounter) {
						return
					}
				}
			}
		}

		dataCounter++
		data := &model.Data{
			ID:   fmt.Sprintf("d%d", dataCounter),
			Name: file.Name,
			Properties: map[string]string{
				"entry": file.Name,
				"size":  strconv.FormatUint(file.UncompressedSize64, 10),
			},
		}
		if !r.emit(ctx, ch, &model.Part{Type: model.PartData, Resource: data}) {
			return
		}
	}

	r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: rootLayer})
}

func (r *Reader) findOPF(fileMap map[string]*zip.File) (string, error) {
	containerFile, ok := fileMap["META-INF/container.xml"]
	if !ok {
		return "", errors.New("epub: missing META-INF/container.xml")
	}

	data, err := r.readEntry(containerFile)
	if err != nil {
		return "", fmt.Errorf("epub: reading container.xml: %w", err)
	}

	var cont container
	if err := xml.Unmarshal(data, &cont); err != nil {
		return "", fmt.Errorf("epub: parsing container.xml: %w", err)
	}

	if len(cont.Rootfiles) == 0 {
		return "", errors.New("epub: no rootfile in container.xml")
	}

	return cont.Rootfiles[0].FullPath, nil
}

func (r *Reader) parseOPF(fileMap map[string]*zip.File, opfPath string) (*opfInfo, error) {
	opfFile, ok := fileMap[opfPath]
	if !ok {
		return nil, fmt.Errorf("epub: OPF file not found: %s", opfPath)
	}

	data, err := r.readEntry(opfFile)
	if err != nil {
		return nil, fmt.Errorf("epub: reading OPF: %w", err)
	}

	var pkg opfPackage
	if err := xml.Unmarshal(data, &pkg); err != nil {
		return nil, fmt.Errorf("epub: parsing OPF: %w", err)
	}

	// Resolve an href (relative to the OPF directory) to its ZIP-entry path.
	opfDir := path.Dir(opfPath)
	resolve := func(href string) string {
		if opfDir != "." && opfDir != "" {
			return opfDir + "/" + href
		}
		return href
	}

	// Build manifest ID -> href map and a path -> item index.
	idToHref := make(map[string]string)
	manifestByPath := make(map[string]opfItem, len(pkg.Manifest.Items))
	for _, item := range pkg.Manifest.Items {
		idToHref[item.ID] = item.Href
		if item.Href != "" {
			manifestByPath[resolve(item.Href)] = item
		}
	}

	// Resolve spine items to file paths. A book names each of its parts once, and
	// one that names a part again gets it once.
	var items []string
	named := map[string]bool{}
	for _, ref := range pkg.Spine.ItemRefs {
		href, ok := idToHref[ref.IDRef]
		if !ok || named[href] {
			continue
		}
		named[href] = true
		items = append(items, resolve(href))
	}

	return &opfInfo{spine: items, metadata: pkg.Metadata, manifestByPath: manifestByPath}, nil
}

// styleSheets are the style sheets of a book. Its chapters share them, so each
// is read once.
type styleSheets struct {
	files map[string]*zip.File
	read  map[string]*css.Sheet
	// budget is what they, and the ones inside the chapters, may cost together.
	budget css.Budget
}

// open is the style sheet that href names in a chapter, nil where the book has
// none there.
func (s *styleSheets) open(chapter, href string) *css.Sheet {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" {
		return nil
	}
	name := path.Join(path.Dir(chapter), u.Path)
	if strings.HasPrefix(u.Path, "/") {
		name = strings.TrimPrefix(path.Clean(u.Path), "/")
	}
	sheet, ok := s.read[name]
	if ok {
		return sheet
	}
	file, ok := s.files[name]
	if !ok || !s.budget.Fits(file.UncompressedSize64) {
		return nil
	}
	if data, err := safeio.DefaultZipLimits.ReadEntry(file); err == nil {
		sheet = css.Parse(string(data), &s.budget)
	}
	s.read[name] = sheet
	return sheet
}

func (r *Reader) readEntry(file *zip.File) ([]byte, error) {
	// Bounded by the shared safeio zip limits (per-entry uncompressed size +
	// inflate-ratio zip-bomb guard on the actual decompressed stream).
	return safeio.DefaultZipLimits.ReadEntry(file)
}

// emitContextBlock emits a single non-translatable context block carrying
// verbatim text (a single run, NOT inline-parsed) so an ingestion/LLM consumer
// can see the contextual content while MT skips it (Translatable=false). These
// blocks are surfacing-only: they ride no skeleton ref, so the originating file
// is reconstructed/copied unchanged and the round-trip stays byte-exact. The
// `kind` is recorded under the `epub.context` property for downstream tools.
func (r *Reader) emitContextBlock(ctx context.Context, ch chan<- model.PartResult,
	source, name, text, kind, role string, blockCounter *int) bool {

	text = strings.TrimSpace(text)
	if text == "" {
		return true
	}
	*blockCounter++
	block := model.NewBlock(fmt.Sprintf("tu%d", *blockCounter), text)
	block.Name = name
	block.Translatable = false
	block.Properties["epub.source"] = source
	block.Properties["epub.context"] = kind
	if role != "" {
		block.SetSemanticRole(role, 0)
	}
	return r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
}

// emitOPFMetadata surfaces the Dublin Core bibliographic fields as
// non-translatable context blocks. dc:identifier is intentionally excluded.
func (r *Reader) emitOPFMetadata(ctx context.Context, ch chan<- model.PartResult,
	meta opfMetadata, opfPath string, blockCounter *int) bool {

	groups := []struct {
		kind  string
		role  string
		texts []string
	}{
		{"dc:title", model.RoleTitle, meta.Title},
		{"dc:description", "", meta.Description},
		{"dc:creator", "", meta.Creator},
		{"dc:subject", "", meta.Subject},
	}
	// A Dublin Core field is a natural key, and it is the name. Repeats, two
	// creators, several subjects, are ordinaled within their own field, so
	// adding a subject cannot rename a creator.
	for _, g := range groups {
		for i, t := range g.texts {
			name := model.StructuralPath(opfPath, ordinalStep(g.kind, i+1))
			if !r.emitContextBlock(ctx, ch, opfPath, name, t, g.kind, g.role, blockCounter) {
				return false
			}
		}
	}
	return true
}

// isNCXEntry reports whether a ZIP entry is an NCX navigation document
// (legacy EPUB2 table of contents), by media-type or `.ncx` extension.
func isNCXEntry(name string, manifest map[string]opfItem) bool {
	if strings.HasSuffix(strings.ToLower(name), ".ncx") {
		return true
	}
	if it, ok := manifest[name]; ok && it.MediaType == "application/x-dtbncx+xml" {
		return true
	}
	return false
}

// isNavEntry reports whether a ZIP entry is an EPUB3 navigation document,
// an XHTML manifest item carrying the `nav` property.
func isNavEntry(name string, manifest map[string]opfItem) bool {
	it, ok := manifest[name]
	if !ok || it.MediaType != "application/xhtml+xml" {
		return false
	}
	return slices.Contains(strings.Fields(it.Properties), "nav")
}

// emitNCXLabels surfaces NCX <navLabel><text> labels as non-translatable
// context blocks. Best-effort: a parse error yields no blocks.
func (r *Reader) emitNCXLabels(ctx context.Context, ch chan<- model.PartResult,
	content []byte, entry string, blockCounter *int) bool {

	dec := xml.NewDecoder(bytes.NewReader(content))
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose
	dec.Entity = xml.HTMLEntity

	navLabelDepth := 0
	inText := false
	// navLabelSeq scopes a label's ordinal to the navigation document it is
	// in, so a chapter added to one book file cannot rename labels in another.
	navLabelSeq := 0
	var text strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "navLabel":
				navLabelDepth++
			case "text":
				if navLabelDepth > 0 {
					inText = true
					text.Reset()
				}
			}
		case xml.CharData:
			if inText {
				text.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "text":
				if inText {
					inText = false
					navLabelSeq++
					name := model.StructuralPath(entry, ordinalStep("nav-label", navLabelSeq))
					if !r.emitContextBlock(ctx, ch, entry, name, text.String(), "nav-label", model.RoleTitle, blockCounter) {
						return false
					}
				}
			case "navLabel":
				if navLabelDepth > 0 {
					navLabelDepth--
				}
			}
		}
	}
	return true
}

// emitNavLabels surfaces EPUB3 nav-doc anchor text (the <a> labels inside a
// <nav>) as non-translatable context blocks. Best-effort.
func (r *Reader) emitNavLabels(ctx context.Context, ch chan<- model.PartResult,
	content []byte, entry string, blockCounter *int) bool {

	dec := xml.NewDecoder(bytes.NewReader(content))
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose
	dec.Entity = xml.HTMLEntity

	navDepth := 0
	inAnchor := false
	navLabelSeq := 0
	var text strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "nav":
				navDepth++
			case "a":
				if navDepth > 0 && !inAnchor {
					inAnchor = true
					text.Reset()
				}
			}
		case xml.CharData:
			if inAnchor {
				text.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "a":
				if inAnchor {
					inAnchor = false
					navLabelSeq++
					name := model.StructuralPath(entry, ordinalStep("nav-label", navLabelSeq))
					if !r.emitContextBlock(ctx, ch, entry, name, text.String(), "nav-label", model.RoleTitle, blockCounter) {
						return false
					}
				}
			case "nav":
				if navDepth > 0 {
					navDepth--
				}
			}
		}
	}
	return true
}

// extractAndEmitXHTML parses XHTML content and extracts its text,
// writing skeleton data (structure) and emitting blocks (text).
func (r *Reader) extractAndEmitXHTML(ctx context.Context, ch chan<- model.PartResult, content []byte, itemPath string, blockCounter *int) {
	decoder := xml.NewDecoder(bytes.NewReader(content))
	decoder.Strict = false
	decoder.AutoClose = xml.HTMLAutoClose
	decoder.Entity = xml.HTMLEntity

	var skelBuf bytes.Buffer // accumulates skeleton text between block refs
	var textBuf strings.Builder
	inBlock := false
	depth := 0

	// path addresses each block by spine item plus its position in this
	// document's markup, see structural_name.go.
	path := newXHTMLPath(itemPath)

	// Pending tokens for skeleton reconstruction within a block
	var pendingTokens []xml.Token

	blockElements := map[string]bool{
		"p": true, "h1": true, "h2": true, "h3": true,
		"h4": true, "h5": true, "h6": true, "li": true,
		"dt": true, "dd": true, "th": true, "td": true,
		"figcaption": true, "caption": true, "summary": true,
		"blockquote": true, "title": true,
	}

	// verbatimElements are preformatted/code listings that are NOT in
	// blockElements (so their bodies currently fall straight to skeleton when
	// they appear standalone, i.e. not inside a translatable block). When
	// ExtractNonTranslatableContent() is on we surface their text body as a
	// non-translatable RoleCode content block instead of burying it in opaque
	// skeleton, visible to ingestion/LLM consumers, skipped by MT.
	verbatimElements := map[string]bool{
		"pre": true, "code": true, "kbd": true, "samp": true,
	}

	// bareProseContainers are sectioning/grouping elements whose DIRECT text
	// children are bare prose the block-element walk would otherwise bury in
	// skeleton. When the surfacing flag is on, that text is surfaced as a
	// non-translatable context block (the body rides as a Ref so the round-trip
	// stays byte-exact). containerStack tracks the current skeleton-level
	// (outside any translatable block) element nesting so we know the immediate
	// parent of a bare text node.
	bareProseContainers := map[string]bool{
		"div": true, "section": true, "aside": true,
	}
	var containerStack []string

	// writeSkelToken serializes a token to skeleton-format XML text.
	writeSkelToken := func(tok xml.Token) {
		if r.skeletonStore == nil {
			return
		}
		skelBuf.WriteString(xmlTokenString(tok))
	}

	flushBlock := func() {
		if textBuf.Len() > 0 {
			text := strings.TrimSpace(textBuf.String())
			if text != "" {
				*blockCounter++
				blockID := fmt.Sprintf("tu%d", *blockCounter)
				block := model.NewBlock(blockID, text)
				block.Name = path.textRun()
				block.Properties["entry"] = itemPath
				format.RecordVerbatimText(block, propXHTMLText, text)

				frame := splitBlockFrame(pendingTokens)
				block.SetSourceRuns(frame.runs)
				if r.skeletonStore != nil {
					// The block element's tags, and any element wrapping all
					// of its content, frame the ref; the markup inside it
					// rides in the runs as inline codes, so it stays where
					// the text has it.
					skelBuf.WriteString(frame.lead)
					if skelBuf.Len() > 0 {
						r.skeletonStore.WriteText(skelBuf.Bytes())
						skelBuf.Reset()
					}
					r.skeletonStore.WriteRef(blockID)
					skelBuf.WriteString(frame.trail)
				}

				r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
			} else {
				// Empty block, write all pending tokens as skeleton text
				for _, tok := range pendingTokens {
					writeSkelToken(tok)
				}
			}
			textBuf.Reset()
			pendingTokens = nil
		} else {
			// No text accumulated, write any pending tokens as skeleton text
			for _, tok := range pendingTokens {
				writeSkelToken(tok)
			}
			pendingTokens = nil
		}
	}

	// consumeVerbatim handles a standalone verbatim element (<pre>, <code>,
	// <kbd> or <samp> outside a translatable block, with the surfacing flag
	// on). It consumes the element's subtree. A clean text body inside only
	// delimiter tags becomes one non-translatable RoleCode content block:
	// the tags stay in the skeleton and the body rides as a Ref. Mixed
	// markup, comments, an unterminated element or a block element inside
	// write every token to the skeleton, and no translatable block is lost.
	consumeVerbatim := func(start xml.StartElement, step string) {
		consumed := []xml.Token{xml.CopyToken(start)}
		opens := []xml.Token{consumed[0]}
		var body strings.Builder
		var closes []xml.Token
		phase := 0 // 0 = collecting opens, 1 = body, 2 = closes
		shapeOK := true
		elemDepth := 1

		for elemDepth > 0 {
			tok, err := decoder.Token()
			if err != nil {
				// Unterminated, fall back without swallowing any siblings.
				for _, c := range consumed {
					writeSkelToken(c)
				}
				return
			}
			switch tt := tok.(type) {
			case xml.StartElement:
				if blockElements[tt.Name.Local] {
					// A translatable block element appeared (malformed or
					// unclosed verbatim). Emit what we collected as skeleton,
					// then hand the block element to the normal block path so
					// the translatable payload is preserved exactly.
					for _, c := range consumed {
						writeSkelToken(c)
					}
					inBlock = true
					depth = 1
					pendingTokens = append(pendingTokens, xml.CopyToken(tt))
					return
				}
				elemDepth++
				c := xml.CopyToken(tok)
				consumed = append(consumed, c)
				if phase == 0 {
					opens = append(opens, c)
				} else {
					shapeOK = false
				}
			case xml.EndElement:
				elemDepth--
				c := xml.CopyToken(tok)
				consumed = append(consumed, c)
				if phase < 2 {
					phase = 2
				}
				closes = append(closes, c)
			case xml.CharData:
				c := xml.CopyToken(tok)
				consumed = append(consumed, c)
				if phase == 0 {
					phase = 1
				}
				if phase == 1 {
					body.Write(tt)
				} else {
					shapeOK = false
				}
			default:
				// ProcInst/Comment/Directive inside, not a clean body.
				consumed = append(consumed, xml.CopyToken(tok))
				shapeOK = false
			}
		}

		if shapeOK && len(opens) >= 1 && len(opens) == len(closes) &&
			strings.TrimSpace(body.String()) != "" {
			*blockCounter++
			blockID := fmt.Sprintf("tu%d", *blockCounter)
			block := model.NewBlock(blockID, body.String())
			block.Name = path.name(step)
			block.Translatable = false
			block.PreserveWhitespace = true
			block.SetSemanticRole(model.RoleCode, 0)
			block.Properties["entry"] = itemPath
			format.RecordVerbatimText(block, propXHTMLText, body.String())

			if r.skeletonStore != nil {
				for _, c := range opens {
					writeSkelToken(c)
				}
				if skelBuf.Len() > 0 {
					r.skeletonStore.WriteText(skelBuf.Bytes())
					skelBuf.Reset()
				}
				r.skeletonStore.WriteRef(blockID)
				for _, c := range closes {
					writeSkelToken(c)
				}
			}

			r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
			return
		}

		// Mixed content, preserve the exact prior skeleton-only behavior.
		for _, c := range consumed {
			writeSkelToken(c)
		}
	}

	// emitImageAttrs surfaces an <img>'s alt/title/aria-label attributes as
	// non-translatable context blocks (visible to ingestion, skipped by MT).
	// Surfacing-only: the attributes stay verbatim in the image tag's skeleton,
	// so the round-trip is unaffected.
	emitImageAttrs := func(start xml.StartElement, step string) {
		for _, a := range start.Attr {
			switch a.Name.Local {
			case "alt", "title", "aria-label":
				r.emitContextBlock(ctx, ch, itemPath, path.name(step)+"@"+a.Name.Local,
					a.Value, "img-"+a.Name.Local, "", blockCounter)
			}
		}
	}

	// emitBareProse surfaces a bare text node (the direct text child of a
	// div/section/aside) as a non-translatable context block. The body rides as
	// a Ref while the surrounding whitespace stays in skeleton, so the
	// reconstructed bytes are identical to the prior skeleton-only path
	// (xmlEscape distributes over the lead/core/trail split).
	emitBareProse := func(raw string) {
		trimmedLeft := strings.TrimLeft(raw, " \t\r\n")
		lead := raw[:len(raw)-len(trimmedLeft)]
		core := strings.TrimRight(trimmedLeft, " \t\r\n")
		trail := trimmedLeft[len(core):]
		if core == "" {
			writeSkelToken(xml.CharData(raw))
			return
		}
		*blockCounter++
		blockID := fmt.Sprintf("tu%d", *blockCounter)
		block := model.NewBlock(blockID, core)
		block.Name = path.textRun()
		block.Translatable = false
		block.Properties["epub.source"] = itemPath
		block.Properties["epub.context"] = "bare-prose"

		if r.skeletonStore != nil {
			if lead != "" {
				skelBuf.WriteString(xmlEscape(lead))
			}
			if skelBuf.Len() > 0 {
				r.skeletonStore.WriteText(skelBuf.Bytes())
				skelBuf.Reset()
			}
			r.skeletonStore.WriteRef(blockID)
			if trail != "" {
				skelBuf.WriteString(xmlEscape(trail))
			}
		}
		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
	}

	for {
		tok, err := decoder.Token()
		if err != nil {
			break
		}

		switch t := tok.(type) {
		case xml.StartElement:
			localName := t.Name.Local
			if blockElements[localName] {
				// Flush the enclosing element's pending text FIRST, while it
				// is still the innermost open element, the block being
				// flushed belongs to it, not to the one now opening.
				if inBlock && textBuf.Len() > 0 {
					flushBlock()
				}
				path.push(localName, path.reserve(localName))
				inBlock = true
				depth++
				pendingTokens = append(pendingTokens, xml.CopyToken(t))
			} else if inBlock {
				path.push(localName, path.reserve(localName))
				depth++
				pendingTokens = append(pendingTokens, xml.CopyToken(t))
			} else if verbatimElements[localName] && r.cfg.ExtractNonTranslatableContent() {
				// The subtree is consumed whole below, so the element never
				// becomes an ancestor: it takes a step but is not pushed.
				consumeVerbatim(t, path.reserve(localName))
			} else {
				// Skeleton-level element (outside any translatable block).
				step := path.reserve(localName)
				if r.cfg.ExtractNonTranslatableContent() && localName == "img" {
					emitImageAttrs(t, step)
				}
				path.push(localName, step)
				containerStack = append(containerStack, localName)
				writeSkelToken(t)
			}
		case xml.EndElement:
			localName := t.Name.Local
			if blockElements[localName] {
				pendingTokens = append(pendingTokens, xml.CopyToken(t))
				// Flush before popping: the block is this element's.
				flushBlock()
				path.pop(localName)
				depth--
				if depth <= 0 {
					inBlock = false
					depth = 0
				}
			} else if inBlock {
				path.pop(localName)
				depth--
				pendingTokens = append(pendingTokens, xml.CopyToken(t))
			} else {
				path.pop(localName)
				if len(containerStack) > 0 {
					containerStack = containerStack[:len(containerStack)-1]
				}
				writeSkelToken(t)
			}
		case xml.CharData:
			if inBlock {
				textBuf.Write(t)
				pendingTokens = append(pendingTokens, xml.CopyToken(t))
			} else if r.cfg.ExtractNonTranslatableContent() &&
				len(containerStack) > 0 &&
				bareProseContainers[containerStack[len(containerStack)-1]] &&
				strings.TrimSpace(string(t)) != "" {
				emitBareProse(string(t))
			} else {
				writeSkelToken(t)
			}
		case xml.ProcInst:
			writeSkelToken(t)
		case xml.Comment:
			writeSkelToken(t)
		case xml.Directive:
			writeSkelToken(t)
		}
	}

	// Flush remaining
	flushBlock()

	// Flush any trailing skeleton accumulated after the last block ref (the
	// final block's close tag, sibling whitespace, and the closing structural
	// tags). Without this the reconstruction would truncate at the last block.
	if r.skeletonStore != nil && skelBuf.Len() > 0 {
		r.skeletonStore.WriteText(skelBuf.Bytes())
		skelBuf.Reset()
	}
}

// emitSubfiltered emits a child layer with content parsed by the HTML sub-format reader.
func (r *Reader) emitSubfiltered(ctx context.Context, ch chan<- model.PartResult,
	content []byte, entryName, parentLayerID string,
	childLayer *model.Layer, blockCounter *int) {

	subReader, err := r.resolver.ResolveReader("html")
	if err != nil {
		// Fall back to direct XHTML extraction if HTML reader is unavailable
		if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerStart, Resource: childLayer}) {
			return
		}
		r.extractAndEmitXHTML(ctx, ch, content, entryName, blockCounter)
		r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: childLayer})
		return
	}

	locale := r.Doc.SourceLocale
	if locale.IsEmpty() {
		locale = model.LocaleEnglish
	}

	// Emit child layer start
	if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerStart, Resource: childLayer}) {
		return
	}

	memberStore := r.wireMemberSkeleton(subReader)
	if s, ok := subReader.(interface {
		SetStyleSheets(sheet func(href string) *css.Sheet, budget *css.Budget)
	}); ok {
		s.SetStyleSheets(func(href string) *css.Sheet { return r.sheets.open(entryName, href) }, &r.sheets.budget)
	}

	// Open sub-reader and emit its parts
	subDoc := &model.RawDocument{
		URI:          entryName,
		SourceLocale: locale,
		Encoding:     "UTF-8",
		Reader:       io.NopCloser(bytes.NewReader(content)),
	}
	if err := subReader.Open(ctx, subDoc); err != nil {
		ch <- model.PartResult{Error: fmt.Errorf("epub: subfilter open for %s: %w", entryName, err)}
		r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: childLayer})
		return
	}

	// Read sub-reader parts, skipping the sub-reader's own root layer start/end
	for pr := range subReader.Read(ctx) {
		if pr.Error != nil {
			ch <- model.PartResult{Error: fmt.Errorf("epub: subfilter read for %s: %w", entryName, pr.Error)}
			break
		}
		if pr.Part.Type == model.PartLayerStart || pr.Part.Type == model.PartLayerEnd {
			if layer, ok := pr.Part.Resource.(*model.Layer); ok && layer.IsRoot() {
				continue
			}
		}
		// Record the as-read text and owning entry on every block the
		// sub-reader produced, as the direct-extraction path does. The writer
		// splices translated text into the entry's bytes by matching the
		// as-read text, so without it an edit would be lost. The sub-reader
		// does not know it is inside a container, so it records neither.
		//
		// The html reader is a fresh instance per spine item and counts from
		// one, so every chapter's first paragraph arrives as `tu1`. Qualifying
		// ids by the item's layer keeps them in the book's one id space, as
		// the direct-extraction path's shared counter does.
		if pr.Part.Type == model.PartBlock {
			if b, ok := pr.Part.Resource.(*model.Block); ok {
				model.QualifyMemberID(b, childLayer.ID)
				format.RecordVerbatimText(b, propXHTMLText, b.SourceText())
				if b.Properties == nil {
					b.Properties = make(map[string]string)
				}
				b.Properties["entry"] = entryName
			}
		}
		r.emit(ctx, ch, pr.Part)
	}
	subReader.Close()

	// Emit child layer end
	r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: layerWithMemberSkeleton(childLayer, memberStore)})
}

func (r *Reader) skelPartStart(partPath string) {
	if r.skeletonStore != nil {
		r.skeletonStore.WriteRef(skelPartStartPrefix + partPath)
	}
}

func (r *Reader) skelPartEnd(partPath string) {
	if r.skeletonStore != nil {
		r.skeletonStore.WriteRef(skelPartEndPrefix + partPath)
	}
}

func (r *Reader) skelFlush() {
	// No-op: skeleton buffer is flushed inline during extractAndEmitXHTML
}

func (r *Reader) emit(ctx context.Context, ch chan<- model.PartResult, part *model.Part) bool {
	select {
	case ch <- model.PartResult{Part: part}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (r *Reader) emitError(ch chan<- model.PartResult, err error) {
	ch <- model.PartResult{Error: err}
}

// Close releases resources.
func (r *Reader) Close() error {
	if r.tmpFile != "" {
		os.Remove(r.tmpFile)
		r.tmpFile = ""
	}
	if r.Doc != nil && r.Doc.Reader != nil {
		return r.Doc.Reader.Close()
	}
	return nil
}

// xmlTokenString serializes a token as skeleton-format XML text.
func xmlTokenString(tok xml.Token) string {
	var buf bytes.Buffer
	switch t := tok.(type) {
	case xml.StartElement:
		buf.WriteString("<")
		writeXMLName(&buf, t.Name)
		for _, a := range t.Attr {
			buf.WriteString(" ")
			writeXMLName(&buf, a.Name)
			buf.WriteString(`="`)
			buf.WriteString(xmlEscapeAttr(a.Value))
			buf.WriteString(`"`)
		}
		buf.WriteString(">")
	case xml.EndElement:
		buf.WriteString("</")
		writeXMLName(&buf, t.Name)
		buf.WriteString(">")
	case xml.CharData:
		buf.WriteString(xmlEscape(string(t)))
	case xml.ProcInst:
		buf.WriteString("<?" + t.Target)
		if len(t.Inst) > 0 {
			buf.WriteString(" " + string(t.Inst))
		}
		buf.WriteString("?>")
	case xml.Comment:
		buf.WriteString("<!--" + string(t) + "-->")
	case xml.Directive:
		buf.WriteString("<!" + string(t) + ">")
	}
	return buf.String()
}

// writeXMLName writes an xml.Name as a prefixed string (e.g. "ns:local").
func writeXMLName(buf *bytes.Buffer, name xml.Name) {
	if name.Space != "" {
		// For well-known XHTML namespace, omit prefix
		if name.Space == "http://www.w3.org/1999/xhtml" {
			buf.WriteString(name.Local)
			return
		}
		buf.WriteString(name.Space)
		buf.WriteString(":")
	}
	buf.WriteString(name.Local)
}

// xmlEscape escapes text for XML content.
//
// DELIBERATELY not core/xmlesc.Text. It escapes the same three
// characters, but this pair walks runes, so invalid UTF-8 in the input becomes
// U+FFFD rather than passing through byte-for-byte, a real difference for a
// reader that carries raw bytes out of a zip entry.
func xmlEscape(s string) string {
	var buf strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			buf.WriteString("&amp;")
		case '<':
			buf.WriteString("&lt;")
		case '>':
			buf.WriteString("&gt;")
		default:
			buf.WriteRune(r)
		}
	}
	return buf.String()
}

// xmlEscapeAttr escapes text for XML attribute values. Rune-walking, so
// U+FFFD-substituting on invalid UTF-8, see xmlEscape above.
func xmlEscapeAttr(s string) string {
	var buf strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			buf.WriteString("&amp;")
		case '<':
			buf.WriteString("&lt;")
		case '>':
			buf.WriteString("&gt;")
		case '"':
			buf.WriteString("&quot;")
		default:
			buf.WriteRune(r)
		}
	}
	return buf.String()
}
