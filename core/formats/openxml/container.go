package openxml

import (
	"archive/zip"
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/safeio"
	"github.com/neokapi/neokapi/core/xmlesc"
)

// docType identifies the OpenXML document type.
type docType int

const (
	docTypeUnknown docType = iota
	docTypeDOCX
	docTypePPTX
	docTypeXLSX
)

func (dt docType) String() string {
	switch dt {
	case docTypeDOCX:
		return "docx"
	case docTypePPTX:
		return "pptx"
	case docTypeXLSX:
		return "xlsx"
	default:
		return "unknown"
	}
}

// containerInfo holds parsed metadata about an OpenXML ZIP container.
type containerInfo struct {
	docType           docType
	translatableParts []string // ordered list of XML part paths to extract
	mainDocumentPart  string   // e.g., "word/document.xml"
	corePropsPart     string   // the core properties, e.g., "docProps/core.xml"
	relationships     map[string][]relationship
	partTypes         map[string]string // the relationship type each part is named with
	// sheetNames maps an XLSX worksheet part path to the sheet's display name.
	// The name is in xl/workbook.xml and the part path is behind a relationship
	// id, so only joining the two yields "which sheet is this part".
	sheetNames map[string]string
	// cellStyles resolves an XLSX cell's style index to its number-format
	// code, and carries the workbook's date epoch.
	cellStyles *cellStyles
	// slideOrder is a presentation's slide parts in show order, read from
	// presentation.xml's sldIdLst. Part names follow creation order (a slide
	// moved to the front keeps its number), so the list is the only source
	// of the order the deck plays in. Nil when it could not be read.
	slideOrder []string
	// hiddenParts holds the parts of every slide marked <p:sld show="0">:
	// the slide itself, its speaker notes, its comments and what it draws
	// (drawnParts). PowerPoint skips such a slide in a show. In a workbook it
	// holds what the hidden sheets draw. Nil when nothing is hidden.
	hiddenParts map[string]bool
	// hiddenSheets holds the worksheet parts xl/workbook.xml marks
	// state="hidden" or state="veryHidden". Nil when no sheet is hidden.
	hiddenSheets map[string]bool
	// sheetOrder is the worksheet parts in the order of their tabs. Part names
	// follow creation order, so the workbook's list is the only source of it.
	sheetOrder []string
	// placeholders resolves the frame a slide placeholder inherits from its
	// layout and master. Nil when the package has none.
	placeholders *placeholderGeometry
}

// relationship represents an OpenXML relationship entry.
type relationship struct {
	ID   string
	Type string
	// Target is the target as the package writes it: a path relative to the
	// part the relationship is from, a path from the root of the package, or,
	// for a target outside it, a URL.
	Target string
	// Part is the package part Target names, spelled as the package's entry
	// is, or "" for a target outside the package. A part is always looked up by
	// this name.
	Part string
}

// contentType represents an entry in [Content_Types].xml.
type contentType struct {
	PartName    string
	ContentType string
}

// Well-known content type prefixes for detection.
const (
	ctWordDoc    = "application/vnd.openxmlformats-officedocument.wordprocessingml"
	ctPresentDoc = "application/vnd.openxmlformats-officedocument.presentationml"
	ctSpreadDoc  = "application/vnd.openxmlformats-officedocument.spreadsheetml"
)

// Well-known relationship types, in the Transitional form (ECMA-376 Part 1
// §A.1). parseRelationships gives a relationship of a Strict package
// (ISO/IEC 29500-1 §A.1) the Transitional type of the same name, so nothing
// else tells the two apart. Word, Excel and PowerPoint write the Strict form
// for a file saved as "Strict Open XML", even where [Content_Types].xml still
// declares Transitional content types (859.docx is the canonical fixture).
const (
	transitionalRelTypes = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	strictRelTypes       = strictNamespaceBase + "officeDocument/relationships/"

	relTypeMainDoc       = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument"
	relTypeHeader        = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/header"
	relTypeFooter        = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer"
	relTypeFootnotes     = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/footnotes"
	relTypeEndnotes      = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/endnotes"
	relTypeComments      = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments"
	relTypeHyperlink     = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink"
	relTypeChart         = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/chart"
	relTypeDiagramData   = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/diagramData"
	relTypeStyles        = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles"
	relTypeTheme         = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme"
	relTypeSettings      = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/settings"
	relTypeWorksheet     = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet"
	relTypeSharedStrings = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings"
	relTypeTable         = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/table"
	relTypeDrawing       = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/drawing"
	// The core properties belong to the packaging standard (ECMA-376 Part 2
	// §11), whose types have one form.
	relTypeCoreProps = "http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties"
	// Glossary document: a parallel WordprocessingML package containing
	// AutoText/building-block entries (ECMA-376 Part 1 §17.12.7). The
	// translatable content is the building-block run text inside
	// <w:docParts><w:docPart><w:docPartBody>. Okapi's WordDocument.java
	// adds /glossaryDocument to its styled-text-part set, so the same
	// reader path handles it (the GLOSSARY_DOCUMENT relationship at
	// line 100-107 and isGlossaryStyledTextPart at line 208-211).
	relTypeGlossaryDocument = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/glossaryDocument"
)

// parseContainer analyzes the ZIP archive and returns container metadata.
func parseContainer(zr *zip.Reader, cfg *Config) (*containerInfo, error) {
	info := &containerInfo{
		relationships: make(map[string][]relationship),
		partTypes:     make(map[string]string),
	}

	// Parse [Content_Types].xml
	ctypes, err := parseContentTypes(zr)
	if err != nil {
		return nil, fmt.Errorf("openxml: %w", err)
	}

	// Detect document type from content types
	info.docType = detectDocType(ctypes)
	if info.docType == docTypeUnknown {
		return nil, errors.New("openxml: unable to determine document type from [Content_Types].xml")
	}

	// Parse all .rels files
	names := entryNames(zr)
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, ".rels") {
			rels, err := parseRelationships(f, names)
			if err != nil {
				return nil, fmt.Errorf("openxml: parsing %s: %w", f.Name, err)
			}
			info.relationships[partRelsPath(names.entry(relsSourcePart(f.Name)))] = rels
			for _, rel := range rels {
				info.partTypes[rel.Part] = rel.Type
			}
		}
	}

	// Find main document part
	info.mainDocumentPart = info.related("", relTypeMainDoc)
	if info.mainDocumentPart == "" {
		return nil, errors.New("openxml: the package has no main part in _rels/.rels")
	}
	info.corePropsPart = info.related("", relTypeCoreProps)
	if info.corePropsPart == "" {
		info.corePropsPart = "docProps/core.xml"
	}
	if info.docType == docTypeXLSX {
		info.sheetNames, info.hiddenSheets, info.sheetOrder = parseSheets(zr, info)
		info.hiddenParts = hiddenSheetDrawings(info)
	}
	if info.docType == docTypePPTX {
		info.slideOrder = parseSlideOrder(zr, info)
		info.hiddenParts = parseHiddenSlideParts(zr, info)
		info.placeholders = parsePlaceholderGeometry(zr, info)
	}

	// Build ordered list of translatable parts
	info.translatableParts = buildTranslatableParts(info, cfg)

	// A part a relationship names and the package does not hold is text the
	// reader would leave out unsaid. A package may have no core properties.
	for _, part := range append([]string{info.mainDocumentPart}, info.translatableParts...) {
		if part != info.corePropsPart && zipFileByName(zr, part) == nil {
			return nil, fmt.Errorf("openxml: the package refers to the part %s and does not contain it", part)
		}
	}
	return info, nil
}

// parseContentTypes parses [Content_Types].xml from the ZIP.
func parseContentTypes(zr *zip.Reader) ([]contentType, error) {
	var ctFile *zip.File
	for _, f := range zr.File {
		if f.Name == "[Content_Types].xml" {
			ctFile = f
			break
		}
	}
	if ctFile == nil {
		return nil, errors.New("missing [Content_Types].xml")
	}

	rc, err := safeio.DefaultZipLimits.OpenXML(ctFile)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	var result []contentType
	d := xml.NewDecoder(rc)
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if se, ok := tok.(xml.StartElement); ok {
			switch se.Name.Local {
			case "Override":
				ct := contentType{}
				for _, a := range se.Attr {
					switch a.Name.Local {
					case "PartName":
						ct.PartName = strings.TrimPrefix(a.Value, "/")
					case "ContentType":
						ct.ContentType = a.Value
					}
				}
				if ct.PartName != "" {
					result = append(result, ct)
				}
			}
		}
	}
	return result, nil
}

// detectDocType determines the document type from content type entries.
func detectDocType(ctypes []contentType) docType {
	for _, ct := range ctypes {
		switch {
		case strings.HasPrefix(ct.ContentType, ctWordDoc):
			return docTypeDOCX
		case strings.HasPrefix(ct.ContentType, ctPresentDoc):
			return docTypePPTX
		case strings.HasPrefix(ct.ContentType, ctSpreadDoc):
			return docTypeXLSX
		}
	}
	return docTypeUnknown
}

// partNames finds the entry of the package that holds a part. The packaging
// standard compares part names without regard to case (ECMA-376 Part 2, part
// name equivalence), and a part name is a URI, so a package can name
// slide%201.xml and hold "Slide 1.xml". Each name is resolved once, to the
// entry's own spelling, where the relationships are read.
type partNames map[string]string

func entryNames(zr *zip.Reader) partNames {
	names := make(partNames, 2*len(zr.File))
	for _, f := range zr.File {
		names[partNameKey(f.Name)] = f.Name
	}
	// An entry of exactly the name asked for is always the one.
	for _, f := range zr.File {
		names[f.Name] = f.Name
	}
	return names
}

// entry returns the name of the entry that holds part, or part itself when the
// package holds none.
func (names partNames) entry(part string) string {
	if name, ok := names[part]; ok {
		return name
	}
	if name, ok := names[partNameKey(part)]; ok {
		return name
	}
	return part
}

func partNameKey(name string) string {
	if decoded, err := url.PathUnescape(name); err == nil {
		name = decoded
	}
	return strings.ToLower(name)
}

// parseRelationships parses a .rels XML file.
func parseRelationships(f *zip.File, names partNames) ([]relationship, error) {
	rc, err := safeio.DefaultZipLimits.OpenXML(f)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	var rels []relationship
	d := xml.NewDecoder(rc)
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "Relationship" {
			rel := relationship{}
			external := false
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "Id":
					rel.ID = a.Value
				case "Type":
					rel.Type = a.Value
				case "Target":
					rel.Target = a.Value
				case "TargetMode":
					external = a.Value == "External"
				}
			}
			if name, ok := strings.CutPrefix(rel.Type, strictRelTypes); ok {
				rel.Type = transitionalRelTypes + name
			}
			if !external {
				rel.Part = names.entry(resolveRelTarget(f.Name, rel.Target))
			}
			rels = append(rels, rel)
		}
	}
	return rels, nil
}

// related returns the part that source, a part of the package, names with a
// relationship of this type, or "" when it names none. The source "" is the
// package itself.
func (info *containerInfo) related(source, relType string) string {
	for _, rel := range info.relationships[partRelsPath(source)] {
		if rel.Type == relType {
			return rel.Part
		}
	}
	return ""
}

// glossaryPart is a Word file's part of building blocks, or "".
func (info *containerInfo) glossaryPart() string {
	return info.related(info.mainDocumentPart, relTypeGlossaryDocument)
}

// buildTranslatableParts returns an ordered list of the package parts that contain
// translatable XML content for the given document type.
func buildTranslatableParts(info *containerInfo, cfg *Config) []string {
	switch info.docType {
	case docTypeDOCX:
		return buildDOCXParts(info, cfg)
	case docTypePPTX:
		return buildPPTXParts(info, cfg)
	case docTypeXLSX:
		return buildXLSXParts(info, cfg)
	default:
		if info.mainDocumentPart != "" {
			return []string{info.mainDocumentPart}
		}
		return nil
	}
}

// buildDOCXParts returns the ordered translatable parts for a DOCX document.
func buildDOCXParts(info *containerInfo, cfg *Config) []string {
	parts := docxTextParts(info, cfg)

	// Chart and diagram parts. These contain DrawingML <a:p> paragraphs
	// with text (chart titles, axis labels, SmartArt node
	// labels). Mirrors okapi WordDocument.java line 202-203 / 369:
	//
	//	type.equals(Drawing.DIAGRAM_DATA_TYPE) ||
	//	type.equals(Drawing.CHART_TYPE) ||
	//
	// Charts and diagrams can be referenced from the main document OR
	// from header/footer parts (a header containing a chart is rare but
	// allowed by ECMA-376). We scan every .rels file for the relevant
	// relationship types and de-duplicate.
	parts = appendChartAndDiagramParts(parts, info, cfg)

	// Document properties (core.xml)
	if cfg.TranslateDocProperties {
		parts = append(parts, info.corePropsPart)
	}

	return parts
}

// docxTextParts returns the WordprocessingML parts cfg takes text from, in
// order: the main document and the parts its relationships name. A part has the
// name its producer gave it, so the main document can be word/document2.xml.
func docxTextParts(info *containerInfo, cfg *Config) []string {
	var parts []string

	// Main document is always first
	if info.mainDocumentPart != "" {
		parts = append(parts, info.mainDocumentPart)
	}

	// Collect parts by type
	var headers, footers []string
	var footnotes, endnotes, comments, glossary string

	for _, rel := range info.relationships[partRelsPath(info.mainDocumentPart)] {
		switch rel.Type {
		case relTypeHeader:
			if cfg.TranslateHeadersFooters {
				headers = append(headers, rel.Part)
			}
		case relTypeFooter:
			if cfg.TranslateHeadersFooters {
				footers = append(footers, rel.Part)
			}
		case relTypeFootnotes:
			if cfg.TranslateFootnotes {
				footnotes = rel.Part
			}
		case relTypeEndnotes:
			if cfg.TranslateFootnotes {
				endnotes = rel.Part
			}
		case relTypeComments:
			if cfg.TranslateComments {
				comments = rel.Part
			}
		case relTypeGlossaryDocument:
			// Glossary part contains AutoText/building-block runs
			// (ECMA-376-1 §17.12.7); Okapi's WordDocument treats it
			// as just another styled-text part (see the `[Type text]`
			// placeholder in Practice2.docx glossary/document.xml).
			glossary = rel.Part
		}
	}

	// Sort headers/footers for deterministic order
	slices.Sort(headers)
	slices.Sort(footers)

	parts = append(parts, headers...)
	parts = append(parts, footers...)
	if footnotes != "" {
		parts = append(parts, footnotes)
	}
	if endnotes != "" {
		parts = append(parts, endnotes)
	}
	if comments != "" {
		parts = append(parts, comments)
	}
	if glossary != "" {
		parts = append(parts, glossary)
	}
	return parts
}

// wmlParts returns a test for the parts of a Word package the writer accepts
// the revisions of: every part the reader can take text from, whatever a
// configuration leaves out, their styles, and the parts wmlProcessedPart names.
func wmlParts(info *containerInfo) func(name string) bool {
	if info.docType != docTypeDOCX {
		return func(string) bool { return false }
	}
	parts := docxTextParts(info, &Config{TranslateHeadersFooters: true, TranslateFootnotes: true, TranslateComments: true})
	parts = append(parts, info.related(info.mainDocumentPart, relTypeStyles), info.related(info.glossaryPart(), relTypeStyles))
	return func(name string) bool { return wmlProcessedPart(name) || slices.Contains(parts, name) }
}

// appendChartAndDiagramParts scans every .rels file for chart and
// diagramData relationship targets, sorts them deterministically, and
// appends them (de-duplicated against `parts`). The same chart can be
// referenced from multiple parts (e.g. linked across header + body),
// so de-duplication is essential.
// isCommentPartPath reports whether the ZIP entry path is a reviewer-comment
// part whose body text is surfaced as informational Data (#928): PowerPoint
// ppt/comments/comment*.xml (legacy <p:cm><p:text>) or Excel xl/comments*.xml
// (<comment><text>). Threaded comments (xl/threadedComments/, modern PPTX
// comments) use a different schema and are not handled. Excludes /_rels/.
func isCommentPartPath(name string) bool {
	if !strings.HasSuffix(name, ".xml") || strings.Contains(name, "/_rels/") {
		return false
	}
	switch {
	case strings.HasPrefix(name, "ppt/comments/"):
		return true
	case strings.HasPrefix(name, "xl/comments"):
		return true
	}
	return false
}

func appendChartAndDiagramParts(parts []string, info *containerInfo, cfg *Config) []string {
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		seen[p] = struct{}{}
	}
	var charts, diagrams []string
	for _, rels := range info.relationships {
		for _, rel := range rels {
			target := rel.Part
			if _, dup := seen[target]; dup {
				continue
			}
			switch rel.Type {
			case relTypeChart, relTypeChartEx, relTypeChartShapes:
				if cfg.TranslateCharts {
					charts = append(charts, target)
					seen[target] = struct{}{}
				}
			case relTypeDiagramData:
				if cfg.TranslateDiagrams {
					diagrams = append(diagrams, target)
					seen[target] = struct{}{}
				}
			}
		}
	}
	slices.Sort(charts)
	slices.Sort(diagrams)
	parts = append(parts, charts...)
	parts = append(parts, diagrams...)
	return parts
}

// PresentationML relationship types (ECMA-376-1 §13.3): the parts a deck
// reaches from presentation.xml and from each slide.
const (
	relTypeSlide       = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide"
	relTypeNotesSlide  = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide"
	relTypeSlideMaster = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster"
	relTypeSlideLayout = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout"
)

// buildPPTXParts returns the ordered translatable parts for a PPTX document:
// the slides in show order, each followed by the charts and diagrams on it and
// by its speaker notes, then (with the masters option on) the masters and
// layouts with theirs, the comments, and the document properties.
//
// Every relationship list in the package is scanned, so a part reachable from
// two places is seen twice: a slide is the target of presentation.xml and of
// its own notes slide. Each part is collected once.
//
// A layout is template furniture like the master it derives from: its text is
// the editor's prompt ("Click to edit Master title style"), drawn on no slide.
// Upstream Okapi extracts layouts and masters under the one masters option
// (PowerpointDocument.slideFragmentsFor), and so does this.
func buildPPTXParts(info *containerInfo, cfg *Config) []string {
	seen := make(map[string]bool)
	leftOut := info.slidesLeftOut(cfg)
	var slides, notes, masters, layouts, comments []string
	collect := func(list *[]string, target string) {
		if seen[target] {
			return
		}
		// What is left out goes back to the package as it was in the source.
		if leftOut[target] {
			return
		}
		seen[target] = true
		*list = append(*list, target)
	}

	for _, rels := range info.relationships {
		for _, rel := range rels {
			target := rel.Part
			switch rel.Type {
			case relTypeSlide:
				collect(&slides, target)
			case relTypeNotesSlide:
				if cfg.TranslateSlideNotes {
					collect(&notes, target)
				}
			case relTypeSlideMaster:
				if cfg.TranslateSlideMasters {
					collect(&masters, target)
				}
			case relTypeSlideLayout:
				if cfg.TranslateSlideMasters {
					collect(&layouts, target)
				}
			case relTypeComments:
				if cfg.TranslateComments {
					collect(&comments, target)
				}
			}
		}
	}

	slides = inOrder(slides, info.slideOrder)
	slices.SortFunc(masters, naturalCompare)
	slices.SortFunc(layouts, naturalCompare)
	slices.SortFunc(comments, naturalCompare)

	// Each slide is followed by its speaker notes, so the notes sit under
	// the slide they are about in any export; a notes part no slide claims
	// follows the deck.
	var parts []string
	withDrawn := func(part string) {
		parts = append(parts, part)
		for _, drawn := range info.drawnParts(part, cfg) {
			if !seen[drawn] {
				seen[drawn] = true
				parts = append(parts, drawn)
			}
		}
	}
	for _, slide := range slides {
		withDrawn(slide)
		parts = append(parts, notesOf(slide, notes, info.relationships)...)
	}
	parts = append(parts, orderNotes(notes, slides, info.relationships)...)
	for _, part := range slices.Concat(masters, layouts) {
		withDrawn(part)
	}
	parts = append(parts, comments...)

	// Document properties
	if cfg.TranslateDocProperties {
		parts = append(parts, info.corePropsPart)
	}

	return parts
}

// inOrder puts the parts of a package in the order its main part lists them. A
// part the list does not name follows the named ones, and with no list at all
// the parts sort by their number.
func inOrder(parts, order []string) []string {
	present := make(map[string]bool, len(parts))
	for _, s := range parts {
		present[s] = true
	}
	placed := make(map[string]bool, len(parts))
	var out []string
	for _, s := range order {
		if present[s] && !placed[s] {
			placed[s] = true
			out = append(out, s)
		}
	}
	var rest []string
	for _, s := range parts {
		if !placed[s] {
			rest = append(rest, s)
		}
	}
	slices.SortFunc(rest, naturalCompare)
	return append(out, rest...)
}

// notesOf returns the notes parts a slide's own relationships name, among
// those collected for the deck.
func notesOf(slide string, notes []string, rels map[string][]relationship) []string {
	var out []string
	for _, rel := range rels[partRelsPath(slide)] {
		if rel.Type == relTypeNotesSlide && slices.Contains(notes, rel.Part) {
			out = append(out, rel.Part)
		}
	}
	return out
}

// orderNotes returns the notes parts no slide claims, by number.
func orderNotes(notes, slides []string, rels map[string][]relationship) []string {
	claimed := make(map[string]bool, len(notes))
	for _, slide := range slides {
		for _, n := range notesOf(slide, notes, rels) {
			claimed[n] = true
		}
	}
	var rest []string
	for _, n := range notes {
		if !claimed[n] {
			rest = append(rest, n)
		}
	}
	slices.SortFunc(rest, naturalCompare)
	return rest
}

// partRelsPath is the relationships part of a package part:
// ppt/slides/slide1.xml → ppt/slides/_rels/slide1.xml.rels.
func partRelsPath(part string) string {
	dir, base := "", part
	if idx := strings.LastIndex(part, "/"); idx >= 0 {
		dir, base = part[:idx+1], part[idx+1:]
	}
	return dir + "_rels/" + base + ".rels"
}

// parseSlideOrder reads the presentation part's <p:sldIdLst> and resolves each
// <p:sldId r:id> through the part's relationships to a slide part, in show
// order. Nil when the part or the list cannot be read; buildPPTXParts then
// falls back to the parts' numbering.
func parseSlideOrder(zr *zip.Reader, info *containerInfo) []string {
	main := info.mainDocumentPart
	if main == "" {
		return nil
	}
	f := zipFileByName(zr, main)
	if f == nil {
		return nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()

	byID := make(map[string]string)
	for _, rel := range info.relationships[partRelsPath(main)] {
		byID[rel.ID] = rel.Part
	}

	dec := xml.NewDecoder(rc)
	var order []string
	inList := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return order
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "sldIdLst":
				inList = true
			case "sldId":
				if !inList {
					continue
				}
				// <p:sldId id="256" r:id="rId2"/>: the bare id is the slide's
				// own number; the relationship id names the part.
				for _, a := range t.Attr {
					if a.Name.Local == "id" && a.Name.Space != "" {
						if target, ok := byID[a.Value]; ok {
							order = append(order, target)
						}
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "sldIdLst" {
				return order
			}
		}
	}
}

// partsOfSlide returns the parts that belong to a slide: the slide, its notes and
// comments, and the charts and diagrams on it.
func (info *containerInfo) partsOfSlide(slide string) []string {
	parts := []string{slide}
	for _, r := range info.relationships[partRelsPath(slide)] {
		if r.Type == relTypeNotesSlide || r.Type == relTypeComments {
			parts = append(parts, r.Part)
		}
	}
	return append(parts, info.drawnParts(slide, nil)...)
}

// slidesLeftOut returns the parts of the slides that are not extracted: the
// hidden ones, unless translate_hidden_slides is set, and with included_slides
// each one whose number is not in the list. The number of a slide is its place in
// the show, as PowerPoint counts it, so a hidden slide has a number too.
func (info *containerInfo) slidesLeftOut(cfg *Config) map[string]bool {
	out := make(map[string]bool)
	if !cfg.TranslateHiddenSlides {
		maps.Copy(out, info.hiddenParts)
	}
	if len(cfg.IncludedSlides) == 0 {
		return out
	}
	for _, rels := range info.relationships {
		for _, rel := range rels {
			if rel.Type != relTypeSlide {
				continue
			}
			i := slices.Index(info.slideOrder, rel.Part)
			if i >= 0 && slices.Contains(cfg.IncludedSlides, i+1) {
				continue
			}
			for _, part := range info.partsOfSlide(rel.Part) {
				out[part] = true
			}
		}
	}
	return out
}

// parseHiddenSlideParts returns the parts that belong to a hidden slide: each
// slide whose root element is <p:sld show="0"> (ECMA-376-1 §19.3.1.38), the
// notes slide and the comments its relationships name. Nil when no slide is
// hidden.
func parseHiddenSlideParts(zr *zip.Reader, info *containerInfo) map[string]bool {
	var out map[string]bool
	// A slide is the target of presentation.xml and of its notes slide, so
	// each part is read once whatever the number of relationships naming it.
	checked := make(map[string]bool)
	for _, rels := range info.relationships {
		for _, rel := range rels {
			if rel.Type != relTypeSlide {
				continue
			}
			slide := rel.Part
			if checked[slide] {
				continue
			}
			checked[slide] = true
			if !slideIsHidden(zr, slide) {
				continue
			}
			if out == nil {
				out = make(map[string]bool)
			}
			for _, part := range info.partsOfSlide(slide) {
				out[part] = true
			}
		}
	}
	return out
}

// slideIsHidden reports whether a slide part's root element carries
// show="0" (or "false"). Only the root start tag is read.
func slideIsHidden(zr *zip.Reader, slide string) bool {
	f := zipFileByName(zr, slide)
	if f == nil {
		return false
	}
	rc, err := safeio.DefaultZipLimits.OpenXML(f)
	if err != nil {
		return false
	}
	defer rc.Close()
	dec := xml.NewDecoder(rc)
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if se, ok := tok.(xml.StartElement); ok {
			v := attrLocalVal(se, "show")
			return v == "0" || v == "false"
		}
	}
}

// naturalCompare orders part names with their digit runs compared as numbers,
// so slide2.xml sorts before slide10.xml.
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		da, db := leadingDigits(a), leadingDigits(b)
		if da > 0 && db > 0 {
			na, _ := strconv.Atoi(a[:da])
			nb, _ := strconv.Atoi(b[:db])
			if na != nb {
				return cmp.Compare(na, nb)
			}
			a, b = a[da:], b[db:]
			continue
		}
		if a[0] != b[0] {
			return cmp.Compare(a[0], b[0])
		}
		a, b = a[1:], b[1:]
	}
	return cmp.Compare(len(a), len(b))
}

// leadingDigits is the length of the digit run s starts with.
func leadingDigits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

// resolveRelTarget resolves a relationship target relative to a .rels file path.
// E.g., relsPath="ppt/_rels/presentation.xml.rels", target="slides/slide1.xml"
// → "ppt/slides/slide1.xml"
func resolveRelTarget(relsPath, target string) string {
	if after, ok := strings.CutPrefix(target, "/"); ok {
		return cleanZipPath(after)
	}
	// The .rels file is in a _rels/ subdirectory. The base dir for resolution
	// is the parent of _rels/. E.g., "ppt/_rels/foo.xml.rels" → base is "ppt/".
	dir := ""
	if idx := strings.LastIndex(relsPath, "/"); idx >= 0 {
		dir = relsPath[:idx+1] // e.g., "ppt/_rels/"
	}
	// Strip _rels/ suffix to get the actual base directory
	dir = strings.Replace(dir, "_rels/", "", 1)
	resolved := dir + target
	// Normalize ".." path segments (e.g., "xl/worksheets/../tables/t.xml" → "xl/tables/t.xml")
	return cleanZipPath(resolved)
}

// cleanZipPath normalizes a ZIP-internal path by resolving ".." segments.
func cleanZipPath(p string) string {
	parts := strings.Split(p, "/")
	var out []string
	for _, seg := range parts {
		if seg == ".." && len(out) > 0 {
			out = out[:len(out)-1]
		} else if seg != "." && seg != ".." {
			out = append(out, seg)
		}
	}
	return strings.Join(out, "/")
}

// workbookSheet is one <sheet> entry in xl/workbook.xml: the display name a
// user sees on the tab, and the relationship id that leads to its part.
var workbookSheetRE = regexp.MustCompile(`<sheet\b[^>]*>`)

// parseSheets reads the workbook's <sheet name= r:id= state=> entries against
// the workbook's relationships: the display name of each worksheet part, the
// parts whose sheet is marked hidden or veryHidden (ECMA-376-1 §18.2.19), and
// the parts in the order of their tabs. Each is nil when the workbook part is
// absent or unreadable, or has none to give.
func parseSheets(zr *zip.Reader, info *containerInfo) (names map[string]string, hidden map[string]bool, order []string) {
	f := zipFileByName(zr, info.mainDocumentPart)
	if f == nil {
		return nil, nil, nil
	}
	data, err := safeio.DefaultZipLimits.ReadXML(f)
	if err != nil {
		return nil, nil, nil
	}
	byID := map[string]string{}
	for _, rel := range info.relationships[partRelsPath(info.mainDocumentPart)] {
		byID[rel.ID] = rel.Part
	}
	for _, tag := range workbookSheetRE.FindAllString(string(data), -1) {
		relID := attrFromTag(tag, "r:id")
		part, ok := byID[relID]
		if relID == "" || !ok {
			continue
		}
		order = append(order, part)
		if state := attrFromTag(tag, "state"); state == "hidden" || state == "veryHidden" {
			if hidden == nil {
				hidden = make(map[string]bool)
			}
			hidden[part] = true
		}
		if name := attrFromTag(tag, "name"); name != "" {
			if names == nil {
				names = make(map[string]string)
			}
			names[part] = name
		}
	}
	return names, hidden, order
}

// attrFromTag reads one attribute value out of a serialized start tag.
func attrFromTag(tag, name string) string {
	i := strings.Index(tag, " "+name+`="`)
	if i < 0 {
		return ""
	}
	rest := tag[i+len(name)+3:]
	before, _, ok := strings.Cut(rest, "\"")
	if !ok {
		return ""
	}
	return xmlesc.UnescapeAttr(before)
}

// buildXLSXParts returns the ordered translatable parts for an XLSX document.
// What the sheets draw follows their tables, in the order of the tabs.
func buildXLSXParts(info *containerInfo, cfg *Config) []string {
	var strs, sheets, chartSheets, tables, comments []string
	for _, rels := range info.relationships {
		for _, rel := range rels {
			switch rel.Type {
			case relTypeSharedStrings:
				strs = append(strs, rel.Part)
			case relTypeWorksheet:
				sheets = append(sheets, rel.Part)
			case relTypeChartSheet:
				chartSheets = append(chartSheets, rel.Part)
			case relTypeTable:
				tables = append(tables, rel.Part)
			case relTypeComments:
				comments = append(comments, rel.Part)
			}
		}
	}
	sheets = inOrder(sheets, info.sheetOrder)
	slices.Sort(tables)

	if !cfg.TranslateSharedStrings {
		strs = nil
	}
	// The cells that show a shared text give it its place, so the table comes
	// after the sheets with what is left. It comes first where no cell is read
	// for that.
	parts := slices.Concat(strs, sheets, tables)
	if cfg.ExtractNonTranslatableContent() {
		parts = slices.Concat(sheets, strs, tables)
	}
	seen := make(map[string]bool)
	for _, sheet := range inOrder(slices.Concat(sheets, chartSheets), info.sheetOrder) {
		for _, part := range info.drawnParts(sheet, cfg) {
			if !seen[part] {
				seen[part] = true
				parts = append(parts, part)
			}
		}
	}
	if cfg.TranslateComments {
		parts = append(parts, comments...)
	}
	if cfg.TranslateDocProperties {
		parts = append(parts, info.corePropsPart)
	}
	return parts
}

// relsByID returns a map of relationship ID → relationship for a given rels path.
func relsByID(info *containerInfo, relsPath string) map[string]relationship {
	m := make(map[string]relationship)
	for _, rel := range info.relationships[relsPath] {
		m[rel.ID] = rel
	}
	return m
}

// zipFileByName returns the zip.File for a given path, or nil.
func zipFileByName(zr *zip.Reader, name string) *zip.File {
	for _, f := range zr.File {
		if f.Name == name {
			return f
		}
	}
	return nil
}
