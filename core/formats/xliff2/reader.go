package xliff2

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/beevik/etree"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// FileNotePropertyKey is the layer.Properties key that surfaces a
// file-level <note> parsed from an XLIFF 2 <file>. One key is written per
// note, combining category + id so multiple notes coexist:
//
//	file-note:<category>:<id>   (empty category and/or id are kept empty)
//
// The kapi batch id, emitted by kapi extract, is carried as
// "file-note:kapi:batch-id" and read back by kapi merge via
// BatchIDFromLayer.
const FileNotePropertyPrefix = "file-note:"

// Reader implements DataFormatReader for XLIFF 2.x files using a
// DOM-based etree parse. The full source DOM is stashed on the first
// emitted Layer via SourceDOMAnnotation so the writer's round-trip
// mode can patch it in place for byte-equal output on unchanged units.
//
// Parse is lossless to neokapi's content model: every spec attribute is
// either decoded into a typed model field or preserved on the source
// DOM (and module/extension subtrees ride along automatically via the
// DOM). See docs/internals/research/xliff2-design.md.
type Reader struct {
	format.BaseFormatReader
	cfg           *Config
	skeletonStore *format.SkeletonStore
}

// Ensure Reader implements SkeletonStoreEmitter.
var _ format.SkeletonStoreEmitter = (*Reader)(nil)
var _ format.TranslationLanguages = (*Reader)(nil)

// TranslationLanguages names the document's trgLang.
func (r *Reader) TranslationLanguages(in io.Reader) ([]model.LocaleID, error) {
	return format.XMLTranslationLanguages(in, func(e xml.StartElement) (string, bool) {
		for _, a := range e.Attr {
			if a.Name.Local == "trgLang" {
				return a.Value, false
			}
		}
		return "", false
	})
}

// NewReader creates a new XLIFF 2.x reader. The reader accepts the
// OASIS 2.0, 2.1 and 2.2 document namespaces as a compatible family.
func NewReader() *Reader {
	cfg := &Config{}
	cfg.Reset()
	return &Reader{
		FormatName:        "xliff2",
		FormatDisplayName: "XLIFF 2.x",
		FormatMimeType:    "application/xliff+xml",
		FormatExtensions:  []string{".xlf", ".xliff"},
		Cfg:               cfg,
		cfg:               cfg,
	}
}

// SetSkeletonStore sets the skeleton store for streaming skeleton output.
// When set the reader switches to a streaming token-based parse that
// records byte offsets for source/target placeholders. The DOM-based
// parse is bypassed in this mode (skeleton round-trip is a separate
// flow per the design doc).
func (r *Reader) SetSkeletonStore(store *format.SkeletonStore) {
	r.skeletonStore = store
}

// Signature returns detection metadata for this format.
func (r *Reader) Signature() format.FormatSignature {
	return format.FormatSignature{
		MIMETypes:  []string{"application/xliff+xml"},
		Extensions: []string{".xlf", ".xliff"},
		Sniff: func(data []byte) bool {
			s := string(data)
			if !strings.Contains(s, "<xliff") {
				return false
			}
			return strings.Contains(s, "urn:oasis:names:tc:xliff:document:2") ||
				strings.Contains(s, `version="2.0"`) ||
				strings.Contains(s, `version="2.1"`) ||
				strings.Contains(s, `version="2.2"`)
		},
	}
}

// Open opens a RawDocument for reading.
func (r *Reader) Open(ctx context.Context, doc *model.RawDocument) error {
	if doc == nil || doc.Reader == nil {
		return errors.New("xliff2: nil document or reader")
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
	// Bound the whole-input read with the shared safeio byte budget so an
	// unbounded/oversized stream fails with a typed error (identical limit
	// across CLI/server/WASM; see core/safeio).
	content, err := io.ReadAll(safeio.DefaultBudget().XMLReader(r.Doc.Reader, r.Doc.URI))
	if err != nil {
		ch <- model.PartResult{Error: fmt.Errorf("xliff2: reading: %w", err)}
		return
	}
	if r.skeletonStore != nil {
		r.readContentStreaming(ctx, ch, content)
		return
	}

	// Coerce XML 1.1 → 1.0 in the declaration. XLIFF 2.x spec mandates
	// XML 1.0; some real-world tools (and a few okapi-testdata fixtures)
	// emit `version="1.1"` regardless. Rewriting before parse preserves
	// document content and lets stdlib encoding/xml accept it.
	content = coerceXMLDeclTo10(content)

	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(content); err != nil {
		ch <- model.PartResult{Error: fmt.Errorf("xliff2: parsing: %w", err)}
		return
	}

	// We DON'T normalize literal CR (0x0D) → LF here. CRs that originate
	// from numeric character references (&#xD;) survive XML 1.0 §2.11
	// line-end normalization on parse precisely because they were
	// authored as escape sequences; the writer round-trips the DOM by
	// re-escaping every literal CR back to `&#13;` (see
	// writeBytesCREscape), so idempotency holds without us flattening
	// the data here. Flattening here would also lose the entity form
	// that okapi's XLIFFWriter uses for fixtures with explicit CRs in
	// inline markers (e.g. translated.xlf's "IBM Globalization&#xD;
	// Pipeline").

	root := doc.SelectElement("xliff")
	if root == nil {
		// etree's SelectElement is namespace-agnostic by local name.
		// If the XLIFF root isn't found, look for any root element.
		if rootEl := doc.Root(); rootEl != nil && rootEl.Tag == "xliff" {
			root = rootEl
		}
	}
	if root == nil {
		ch <- model.PartResult{Error: errors.New("xliff2: no <xliff> root element found")}
		return
	}

	srcLang := attrValue(root, "srcLang")
	trgLang := attrValue(root, "trgLang")
	langs := documentLanguages{source: model.LocaleID(srcLang), target: model.LocaleID(trgLang)}
	version := attrValue(root, "version")

	// One pair of builders for the whole document. Unit ids are unique within a
	// <file> per the spec and the file id opens every path, so the name's ordinal
	// is reserved for documents that break that rule. The id's separation keeps
	// such a document addressable: a block store keys on (source document, id),
	// and the spec's guarantee stops at the <file>.
	var names model.NameBuilder
	var ids model.IDBuilder

	files := root.SelectElements("file")
	for fileIdx, file := range files {
		fileID := attrValue(file, "id")
		layer := &model.Layer{
			ID:             "file-" + fileID,
			Name:           fileID,
			Format:         "xliff2",
			Locale:         model.LocaleID(srcLang),
			IsMultilingual: true,
			Properties: map[string]string{
				"target-language": trgLang,
			},
		}
		if version != "" {
			layer.Properties["xliff-version"] = version
		}

		// Capture root-level extra attributes (custom namespaces,
		// xml:lang, …) onto the first file's layer for round-trip.
		if fileIdx == 0 {
			setExtraXliffAttrsFromEtree(layer, root)
		}

		// File-level <notes> → file-note:<category>:<id> properties.
		if notesEl := file.SelectElement("notes"); notesEl != nil {
			setFileNotePropertiesFromEtree(layer, notesEl)
		}

		// Stash the source etree.Document AND original bytes on the
		// first file's layer so the writer's round-trip mode can patch
		// it in place, yielding byte-equal output for unmodified
		// inputs (verbatim passthrough of Original) and minimal diffs
		// for modified ones. Only on the first file (single-file XLIFF
		// is the common case; multi-file falls back to generation mode
		// for non-first files).
		if fileIdx == 0 {
			layer.SetAnno("xliff2:source-dom", &SourceDOMAnnotation{
				Doc:      doc,
				Original: content,
			})
		}

		if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerStart, Resource: layer}) {
			return
		}

		// XLIFF 2 spec: `translate` is inheritable from <xliff>/<file>/
		// <group> down to <unit>. Default at the document level is "yes".
		// Compute this file's effective translate state and pass it to
		// children so units that don't override it inherit it.
		fileTranslate := inheritedTranslate(true, file)
		// The slr general profile the file declares, handed down to its
		// groups and units, as the translate flag is.
		fileProfile := ownGeneralProfile(file, "")

		// Walk file children in order, emitting groups/units.
		scope := []string{fileID}
		for _, child := range file.ChildElements() {
			switch child.Tag {
			case "group":
				r.emitGroup(ctx, ch, child, langs, fileTranslate, fileProfile, scope, &names, &ids)
			case "unit":
				r.emitUnit(ctx, ch, child, langs, fileTranslate, fileProfile, scope, &names, &ids)
			}
		}

		r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: layer})
	}
}

// PropUnitName names the property carrying a unit's `name` attribute.
//
// XLIFF 2 gives a unit two attributes: `id`, which is required and unique
// within its <file>, and `name`, an optional human label. The id is the
// identity, so it is what the block's Name is built from; the label is format
// data and rides here, which is also what the writer emits it from.
const PropUnitName = "unit-name"

// unitName builds a unit's structural name: the enclosing <file> id, every
// enclosing <group> id, then the unit's own id. XLIFF already states where a
// unit lives, and that address does not move when a sibling unit is deleted,
// unlike a count of units seen so far.
func unitName(names *model.NameBuilder, scope []string, unitID string) string {
	return names.Name(model.StructuralPath(append(append([]string{}, scope...), unitID)...))
}

// childScope extends a structural scope by one level, tolerating the anonymous
// case: <group> may omit its id, and StructuralPath drops the empty segment
// rather than inventing one.
func childScope(scope []string, id string) []string {
	return append(append([]string{}, scope...), id)
}

// recordUnitNameAttr stashes the unit's `name` attribute so the writer can
// re-emit it. Absent when the unit declared none, so a nameless unit stays
// nameless on the way out.
func recordUnitNameAttr(block *model.Block, name string) {
	if name != "" {
		block.Properties[PropUnitName] = name
	}
}

// emitGroup emits PartGroupStart/PartGroupEnd around the group's
// contents, recursing into nested groups and units. parentTranslate is
// the inheritable translate flag from the enclosing <file>/<group>;
// this group's own translate attribute, if present, overrides it before
// being passed to children.
func (r *Reader) emitGroup(ctx context.Context, ch chan<- model.PartResult, group *etree.Element, langs documentLanguages, parentTranslate bool, parentProfile string, scope []string, names *model.NameBuilder, ids *model.IDBuilder) {
	gs := &model.GroupStart{
		ID:   attrValue(group, "id"),
		Name: attrValue(group, "name"),
		Type: attrValue(group, "type"),
	}
	if !r.emit(ctx, ch, &model.Part{Type: model.PartGroupStart, Resource: gs}) {
		return
	}
	inner := childScope(scope, gs.ID)
	groupTranslate := inheritedTranslate(parentTranslate, group)
	groupProfile := ownGeneralProfile(group, parentProfile)
	for _, child := range group.ChildElements() {
		switch child.Tag {
		case "group":
			r.emitGroup(ctx, ch, child, langs, groupTranslate, groupProfile, inner, names, ids)
		case "unit":
			r.emitUnit(ctx, ch, child, langs, groupTranslate, groupProfile, inner, names, ids)
		}
	}
	r.emit(ctx, ch, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: gs.ID}})
}

// emitUnit builds a Block from a <unit> element and emits it.
// parentTranslate is the inheritable translate flag from the enclosing
// <file>/<group>; the unit's own translate attribute (if present)
// overrides it. Default at the document level is "yes".
func (r *Reader) emitUnit(ctx context.Context, ch chan<- model.PartResult, unit *etree.Element, langs documentLanguages, parentTranslate bool, parentProfile string, scope []string, names *model.NameBuilder, ids *model.IDBuilder) {
	translatable := inheritedTranslate(parentTranslate, unit)

	block := model.NewRunsBlock(attrValue(unit, "id"), nil)
	block.Name = unitName(names, scope, attrValue(unit, "id"))
	block.Translatable = translatable
	ids.Assign(block)
	recordUnitNameAttr(block, attrValue(unit, "name"))
	readUnitMetadata(unit, block)
	readUnitSizeRestriction(unit, parentProfile, block)

	// Unit-level <notes>: store as note-N properties (preserves order).
	if notesEl := unit.SelectElement("notes"); notesEl != nil {
		for _, n := range notesEl.SelectElements("note") {
			block.AddNote(&model.NoteAnnotation{Text: strings.TrimSpace(n.Text())})
		}
	}

	// <originalData> capture.
	if odEl := unit.SelectElement("originalData"); odEl != nil {
		entries := make(map[string]*Content)
		for _, dataEl := range odEl.SelectElements("data") {
			id := attrValue(dataEl, "id")
			if id == "" {
				continue
			}
			entries[id] = &Content{Inlines: parseInlines(dataEl)}
		}
		if len(entries) > 0 {
			block.SetAnno("xliff2:original-data", &OriginalDataAnnotation{Entries: entries})
		}
	}

	// Walk segments and ignorables in document order.
	srcSegs := []seg{}
	tgtSegs := []seg{}

	// Collect explicit segment ids first so synthesized ids for
	// unkeyed elements don't collide with them. xliff2 makes the id
	// attribute optional on <segment>/<ignorable>. A unit can have an
	// unkeyed <ignorable> immediately followed by an explicit
	// <segment id="s2">. Without this guard our synthesized "s2" for
	// the ignorable would shadow the real segment in srcByID lookups.
	explicitIds := make(map[string]bool)
	for _, child := range unit.ChildElements() {
		if child.Tag != "segment" && child.Tag != "ignorable" {
			continue
		}
		if id := attrValue(child, "id"); id != "" {
			explicitIds[id] = true
		}
	}

	segIdx := 0
	for _, child := range unit.ChildElements() {
		if child.Tag != "segment" && child.Tag != "ignorable" {
			continue
		}
		segIdx++
		segID := attrValue(child, "id")
		if segID == "" {
			// Synthesize a non-colliding id: "s<n>" first, then
			// "_xliff2_seg_<n>" if a real segment already claimed it.
			segID = fmt.Sprintf("s%d", segIdx)
			if explicitIds[segID] {
				segID = fmt.Sprintf("_xliff2_seg_%d", segIdx)
			}
		}

		// State on segment becomes a property (last writer wins for
		// multi-segment units; rare to differ). subState is preserved
		// only via the source DOM round-trip.
		if state := attrValue(child, "state"); state != "" {
			block.Properties["state"] = state
		}

		srcEl := child.SelectElement("source")
		if srcEl == nil {
			continue // spec violation but tolerate
		}
		srcInlines := parseInlines(srcEl)
		srcRuns, srcMarks := inlinesToRunsWithMarks(srcInlines)
		srcSeg := seg{
			ID:      segID,
			Runs:    srcRuns,
			Marks:   srcMarks,
			Content: &Content{Inlines: srcInlines},
		}
		// Preserve <ignorable> vs <segment> distinction for downstream
		// pipelines that need it (e.g. parity native engine seeds
		// targets for ignorables only, mirroring okapi's
		// X2ToOkpConverter line 200).
		if child.Tag == "ignorable" {
			srcSeg.Ignorable = true
		}
		srcSegs = append(srcSegs, srcSeg)

		if tgtEl := child.SelectElement("target"); tgtEl != nil {
			tgtInlines := parseInlines(tgtEl)
			if hasNonEmptyInline(tgtInlines) {
				tgtRuns, tgtMarks := inlinesToRunsWithMarks(tgtInlines)
				tgtSegs = append(tgtSegs, seg{
					ID:      segID,
					Runs:    tgtRuns,
					Marks:   tgtMarks,
					Content: &Content{Inlines: tgtInlines},
					// Mirror the source <ignorable> marker onto the
					// target seg so the target segmentation overlay
					// carries the same kind: downstream consumers
					// (e.g. the parity pseudo) must keep an
					// <ignorable>'s target verbatim, never translate it.
					Ignorable: child.Tag == "ignorable",
				})
			}
		}
	}

	applySegmentsToBlock(block, srcSegs, tgtSegs, r.translationLocale(langs, srcSegs, tgtSegs))

	r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
}

// parseInlines walks an etree.Element's children and builds the
// xliff2 Inline IR. Text and CharData come through as Text nodes;
// element children dispatch on local name to typed Inline variants.
// <cp hex="X"/> is resolved to its code point and merged into the
// preceding (or following) Text node.
func parseInlines(parent *etree.Element) []Inline {
	var out []Inline
	for _, tok := range parent.Child {
		switch t := tok.(type) {
		case *etree.CharData:
			s := t.Data
			if s == "" {
				continue
			}
			out = appendText(out, s)
		case *etree.Element:
			switch t.Tag {
			case "cp":
				if hex := attrValue(t, "hex"); hex != "" {
					if n, err := strconv.ParseInt(hex, 16, 32); err == nil {
						out = appendText(out, string(rune(n)))
					}
				}
			case "ph":
				out = append(out, Inline{Ph: &Ph{CodeAttrs: parseCodeAttrs(t)}})
			case "pc":
				out = append(out, Inline{Pc: &Pc{
					CodeAttrs: parseCodeAttrs(t),
					Children:  parseInlines(t),
				}})
			case "sc":
				out = append(out, Inline{Sc: &Sc{CodeAttrs: parseCodeAttrs(t)}})
			case "ec":
				out = append(out, Inline{Ec: &Ec{CodeAttrs: parseCodeAttrs(t)}})
			case "mrk":
				out = append(out, Inline{Mrk: &Mrk{
					MrkAttrs: parseMrkAttrs(t),
					Children: parseInlines(t),
				}})
			case "sm":
				out = append(out, Inline{Sm: &Sm{MrkAttrs: parseMrkAttrs(t)}})
			case "em":
				out = append(out, Inline{Em: &Em{StartRef: attrValue(t, "startRef")}})
			default:
				// Unknown inline element (extension namespace?): skip
				// silently. The source DOM still carries it for
				// round-trip; this just means it won't surface to
				// downstream tools that walk the IR.
			}
		}
	}
	return out
}

// appendText merges adjacent Text nodes so <cp> resolution doesn't
// create text fragmentation. CR characters (0x0D) are preserved as-is:
// they only reach the IR via numeric character references (`&#xD;` /
// `&#x000D;`) on the input side; bare CR bytes were already normalized
// to LF by encoding/xml on parse per XML 1.0 §2.11. The writer's CR
// escape (writeBytesCREscape) round-trips literal `\r` back to `&#13;`,
// so preserving the entity-decoded `\r` in the IR keeps the
// pseudo-translation pipeline transparent: a tool that walks runs and
// rewrites letters won't touch `\r`, and the writer re-emits it.
func appendText(out []Inline, s string) []Inline {
	if n := len(out); n > 0 && out[n-1].Text != nil {
		out[n-1].Text.Content += s
		return out
	}
	return append(out, Inline{Text: &Text{Content: s}})
}

// parseCodeAttrs reads all spec-defined inline-code attributes off
// an etree.Element into a CodeAttrs struct.
func parseCodeAttrs(el *etree.Element) CodeAttrs {
	return CodeAttrs{
		ID:            attrValue(el, "id"),
		CanCopy:       attrValue(el, "canCopy"),
		CanDelete:     attrValue(el, "canDelete"),
		CanReorder:    attrValue(el, "canReorder"),
		CanOverlap:    attrValue(el, "canOverlap"),
		CopyOf:        attrValue(el, "copyOf"),
		DataRef:       attrValue(el, "dataRef"),
		DataRefStart:  attrValue(el, "dataRefStart"),
		DataRefEnd:    attrValue(el, "dataRefEnd"),
		Dir:           attrValue(el, "dir"),
		Disp:          attrValue(el, "disp"),
		DispStart:     attrValue(el, "dispStart"),
		DispEnd:       attrValue(el, "dispEnd"),
		Equiv:         attrValue(el, "equiv"),
		EquivStart:    attrValue(el, "equivStart"),
		EquivEnd:      attrValue(el, "equivEnd"),
		SubFlows:      attrValue(el, "subFlows"),
		SubFlowsStart: attrValue(el, "subFlowsStart"),
		SubFlowsEnd:   attrValue(el, "subFlowsEnd"),
		SubType:       attrValue(el, "subType"),
		Type:          attrValue(el, "type"),
		Isolated:      attrValue(el, "isolated"),
		StartRef:      attrValue(el, "startRef"),
	}
}

// parseMrkAttrs reads annotation-marker attributes off an etree.Element.
func parseMrkAttrs(el *etree.Element) MrkAttrs {
	a := MrkAttrs{
		ID:        attrValue(el, "id"),
		Type:      attrValue(el, "type"),
		Translate: attrValue(el, "translate"),
		Ref:       attrValue(el, "ref"),
		Value:     attrValue(el, "value"),
	}
	// xml:lang wins over its:lang when a marker carries both. A lang
	// attribute counts only in the XML namespace (whose prefix is reserved)
	// or in the ITS namespace, under whatever prefix the document binds to
	// it; LangAttr records the canonical name, never the input's prefix.
	for i := range el.Attr {
		attr := &el.Attr[i]
		if attr.Key != "lang" || strings.TrimSpace(attr.Value) == "" {
			continue
		}
		var name string
		switch {
		case attr.Space == "xml":
			name = langAttrXML
		case attr.Space != "" && attr.NamespaceURI() == itsNamespace:
			name = langAttrITS
		default:
			continue
		}
		if name == langAttrXML || a.Lang == "" {
			a.Lang, a.LangAttr = strings.TrimSpace(attr.Value), name
		}
	}
	return a
}

// markSpan is one annotation marker located in RUN coordinates: the half-open
// span [Start, End) of its segment's run sequence that its content occupies. A
// marker read from a file starts and ends on run boundaries. One the writer
// draws can start or end partway into a text run, once an edit has joined the
// runs the marker once bounded.
//
// The marker itself contributes no run: an <mrk> wraps content rather than
// being content, which is why the model carries it stand-off rather than as a
// run kind (see constructs.yaml meta.terminology, "not a run type"). Recording
// where it sat is the only way its metadata survives the downconversion.
type markSpan struct {
	Attrs MrkAttrs
	Start model.RunPos
	End   model.RunPos
	// Half says the marker is one half of an <sm>/<em> pair whose other half
	// lies outside the sequence: a pair split across segments. Start and End
	// are then both where that half sits.
	Half markHalf
}

// markHalf says which part of a marker pair a markSpan stands for.
type markHalf uint8

const (
	// wholeMark is a marker with both ends in the sequence.
	wholeMark markHalf = iota
	// startHalf is an <sm> whose <em> is not in the sequence.
	startHalf
	// endHalf is an <em> whose <sm> is not in the sequence; its Attrs carry
	// the id the <em> names.
	endHalf
)

// inlinesToRunsWithMarks downconverts the xliff2 Inline IR to the framework's
// generic model.Run sequence, and reports where each annotation marker sat in
// run coordinates.
//
// The run downconversion is lossy by design. Run is a simpler abstraction, and
// the lossless path is the SegmentInlineAnnotation IR. Markers are the part that
// must not be lost anyway: they carry a decision about specific characters (this
// is a term, this must not be translated), and the model has somewhere to put
// such a decision. So they come back as positions rather than as runs.
//
// An <sm> whose <em> is not in the sequence, and an <em> whose <sm> is not,
// come back as halves (markHalf): a pair split across segments, which the
// reader joins into one span over the unit (applyMarkOverlays). A half with no
// partner anywhere marks nothing.
func inlinesToRunsWithMarks(inls []Inline) ([]model.Run, []markSpan) {
	w := &markWalker{open: map[string]markSpan{}}
	w.walk(inls)
	for _, id := range w.openOrder {
		if m, ok := w.open[id]; ok {
			m.End, m.Half = m.Start, startHalf
			w.marks = append(w.marks, m)
			delete(w.open, id)
		}
	}
	return w.runs, w.marks
}

// markWalker counts runs across the WHOLE sequence rather than per nesting
// level, which is what lets an <sm> inside a <pc> pair with an <em> outside it.
// Those are the spans XLIFF 2 has the pair shape for (a term running through a
// paired code), so a walk that could not pair them would drop exactly the case
// they exist to express.
type markWalker struct {
	runs      []model.Run
	marks     []markSpan
	open      map[string]markSpan
	openOrder []string // the ids of <sm> elements, in document order
}

func (w *markWalker) walk(inls []Inline) {
	for _, in := range inls {
		switch {
		case in.Text != nil:
			w.runs = append(w.runs, model.Run{Text: &model.TextRun{Text: in.Text.Content}})
		case in.Ph != nil:
			w.runs = append(w.runs, model.Run{Ph: &model.PlaceholderRun{
				ID:      in.Ph.ID,
				Type:    in.Ph.Type,
				SubType: in.Ph.SubType,
				Equiv:   in.Ph.Equiv,
				Disp:    in.Ph.Disp,
			}})
		case in.Pc != nil:
			w.runs = append(w.runs, model.Run{PcOpen: &model.PcOpenRun{
				ID:      in.Pc.ID,
				Type:    in.Pc.Type,
				SubType: in.Pc.SubType,
				Equiv:   in.Pc.EquivStart,
				Disp:    in.Pc.DispStart,
			}})
			w.walk(in.Pc.Children)
			w.runs = append(w.runs, model.Run{PcClose: &model.PcCloseRun{
				ID:    in.Pc.ID,
				Type:  in.Pc.Type,
				Equiv: in.Pc.EquivEnd,
			}})
		case in.Sc != nil && in.Sc.Isolated != "yes":
			// A start code whose end code is in the unit opens a pair, the way
			// a <bpt> does in XLIFF 1.2. The pair is named by the start code's
			// id, which its <ec startRef> repeats.
			w.runs = append(w.runs, model.Run{PcOpen: &model.PcOpenRun{
				ID:      in.Sc.ID,
				Type:    in.Sc.Type,
				SubType: in.Sc.SubType,
				Equiv:   in.Sc.Equiv,
				Disp:    in.Sc.Disp,
			}})
		case in.Ec != nil && in.Ec.StartRef != "":
			w.runs = append(w.runs, model.Run{PcClose: &model.PcCloseRun{
				ID:    in.Ec.StartRef,
				Type:  in.Ec.Type,
				Equiv: in.Ec.Equiv,
			}})
		case in.Sc != nil:
			w.runs = append(w.runs, model.Run{Ph: &model.PlaceholderRun{
				ID:      in.Sc.ID,
				Type:    in.Sc.Type,
				SubType: in.Sc.SubType,
				Equiv:   in.Sc.Equiv,
				Disp:    in.Sc.Disp,
			}})
		case in.Ec != nil:
			// An isolated end code has an id of its own and no startRef.
			w.runs = append(w.runs, model.Run{Ph: &model.PlaceholderRun{
				ID:      in.Ec.ID,
				Type:    in.Ec.Type,
				SubType: in.Ec.SubType,
				Equiv:   in.Ec.Equiv,
				Disp:    in.Ec.Disp,
			}})
		case in.Mrk != nil:
			// A marker has no Run analogue: it wraps content rather than being
			// content. Its children fold through, and where they landed is
			// recorded so the metadata survives as a stand-off span.
			start := len(w.runs)
			w.walk(in.Mrk.Children)
			w.marks = append(w.marks, markSpan{Attrs: in.Mrk.MrkAttrs, Start: model.RunPos{Run: start}, End: model.RunPos{Run: len(w.runs)}})
		case in.Sm != nil:
			w.open[in.Sm.ID] = markSpan{Attrs: in.Sm.MrkAttrs, Start: model.RunPos{Run: len(w.runs)}}
			w.openOrder = append(w.openOrder, in.Sm.ID)
		case in.Em != nil:
			at := model.RunPos{Run: len(w.runs)}
			if m, ok := w.open[in.Em.StartRef]; ok {
				m.End = at
				w.marks = append(w.marks, m)
				delete(w.open, in.Em.StartRef)
				continue
			}
			w.marks = append(w.marks, markSpan{Attrs: MrkAttrs{ID: in.Em.StartRef}, Start: at, End: at, Half: endHalf})
		}
	}
}

// hasNonEmptyInline reports whether any inline node has actual content.
// Used to suppress empty <target/> from emitting a Targets entry that
// would imply an empty translation.
func hasNonEmptyInline(inls []Inline) bool {
	for _, in := range inls {
		if in.Text != nil && in.Text.Content != "" {
			return true
		}
		if in.Ph != nil || in.Pc != nil || in.Sc != nil || in.Ec != nil ||
			in.Mrk != nil || in.Sm != nil || in.Em != nil {
			return true
		}
	}
	return false
}

// attrValue returns the value of a local-name attribute, ignoring
// namespace. Returns "" when absent.
func attrValue(el *etree.Element, local string) string {
	for _, a := range el.Attr {
		if a.Key == local {
			return a.Value
		}
	}
	return ""
}

// inheritedTranslate returns the effective `translate` flag for an
// XLIFF 2 element (file, group, or unit). XLIFF 2 §3.4.1 makes
// `translate` an inheritable attribute: an element's own `translate`
// attribute (if present) wins, otherwise the parent's effective value
// is inherited. The document default is "yes".
func inheritedTranslate(parent bool, el *etree.Element) bool {
	v := attrValue(el, "translate")
	if v == "" {
		return parent
	}
	return !strings.EqualFold(v, "no")
}

// extraAttrPropKeyPrefix prefixes Layer.Properties keys that carry XLIFF
// root attributes the reader captured but didn't interpret.
const extraAttrPropKeyPrefix = "xliff-xattr-"

// extraAttrPropKey returns the property key for the i-th captured extra attr.
func extraAttrPropKey(i int) string {
	return fmt.Sprintf("%s%d", extraAttrPropKeyPrefix, i)
}

// setExtraXliffAttrsFromEtree captures root-level extra attributes
// (custom namespace declarations, xml:lang, …) into Layer.Properties
// for round-trip via the writer's generation mode. Round-trip mode
// reads them off the source DOM directly and ignores these keys.
func setExtraXliffAttrsFromEtree(layer *model.Layer, root *etree.Element) {
	n := 0
	for _, a := range root.Attr {
		if isXliffCoreAttr(a) {
			continue
		}
		layer.Properties[extraAttrPropKey(n)] = encodeEtreeAttr(a)
		n++
	}
}

// isXliffCoreAttr reports whether an etree.Attr on the <xliff> root is
// one we explicitly interpret (and therefore don't need to preserve as
// an "extra" attribute). The default-namespace xmlns also belongs to
// the writer's responsibility (it picks the right URI for the chosen
// version).
func isXliffCoreAttr(a etree.Attr) bool {
	if a.Space == "" {
		switch a.Key {
		case "version", "srcLang", "trgLang", "xmlns":
			return true
		}
	}
	return false
}

// encodeEtreeAttr serializes an etree.Attr as "space|local=value".
func encodeEtreeAttr(a etree.Attr) string {
	return a.Space + "|" + a.Key + "=" + a.Value
}

// decodeExtraAttr inverts encodeEtreeAttr. Returns an xml.Attr because
// the writer's generation mode currently still uses encoding/xml types
// in some helpers (kept for compatibility).
func decodeExtraAttr(s string) (xml.Attr, bool) {
	bar := strings.IndexByte(s, '|')
	if bar < 0 {
		return xml.Attr{}, false
	}
	eq := strings.IndexByte(s[bar+1:], '=')
	if eq < 0 {
		return xml.Attr{}, false
	}
	space := s[:bar]
	local := s[bar+1 : bar+1+eq]
	value := s[bar+1+eq+1:]
	return xml.Attr{Name: xml.Name{Space: space, Local: local}, Value: value}, true
}

// extraAttrsFromLayer reconstructs captured extra attrs from a Layer's
// Properties, preserving source order via the numeric index.
func extraAttrsFromLayer(layer *model.Layer) []xml.Attr {
	if layer == nil {
		return nil
	}
	var out []xml.Attr
	for i := 0; ; i++ {
		v, ok := layer.Properties[extraAttrPropKey(i)]
		if !ok {
			break
		}
		if a, ok := decodeExtraAttr(v); ok {
			out = append(out, a)
		}
	}
	return out
}

// setFileNotePropertiesFromEtree copies <notes><note>... contents into
// layer.Properties under the file-note:<category>:<id> key convention.
func setFileNotePropertiesFromEtree(layer *model.Layer, notesEl *etree.Element) {
	if layer == nil || notesEl == nil {
		return
	}
	if layer.Properties == nil {
		layer.Properties = make(map[string]string)
	}
	for _, n := range notesEl.SelectElements("note") {
		content := strings.TrimSpace(n.Text())
		if content == "" {
			continue
		}
		category := attrValue(n, "category")
		id := attrValue(n, "id")
		if category == "" && id == "" {
			continue
		}
		layer.Properties[FileNotePropertyPrefix+category+":"+id] = content
	}
}

// coerceXMLDeclTo10 rewrites the XML declaration to version="1.0" if
// the input says 1.1. XLIFF 2.x mandates XML 1.0; XML 1.1 in the wild
// is virtually always a tooling glitch and the document is otherwise
// 1.0-compatible. Returns the input unchanged when the declaration is
// already 1.0 or absent.
func coerceXMLDeclTo10(in []byte) []byte {
	const decl11 = `<?xml version="1.1"`
	const decl10 = `<?xml version="1.0"`
	before, after, ok := bytes.Cut(in, []byte(decl11))
	if !ok {
		return in
	}
	out := make([]byte, 0, len(in))
	out = append(out, before...)
	out = append(out, decl10...)
	out = append(out, after...)
	return out
}

// emit sends a Part downstream, returning false if the context is
// canceled.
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

// =====================================================================
// Streaming skeleton path (preserved from legacy reader)
// =====================================================================

// Element kinds a skeleton ref can name. The first two address bytes that exist
// in the source; the last two are zero-width positions where the writer may put
// something the source does not have.
const (
	elemSource = "source"
	elemTarget = "target"
	// elemTargetInject marks the position, immediately after a `</source>` whose
	// `<segment>` holds no `<target>`, where the writer emits the one it is
	// carrying. The XLIFF 2.0 content model is `<source>` then an optional
	// `<target>` (xliff_core_2.0.xsd declares the pair as an xs:sequence). A
	// source-only extraction is a conforming document, and so is the same
	// document with targets. The position is recorded on the way in because the
	// skeleton can only substitute into elements the reader saw. Without it, a
	// run over a file with no `<target>` anywhere produces a translation that
	// reaches the store and never the file. XLIFF 1.2 records
	// the same position under `target-inject`.
	elemTargetInject = "target-inject"
	// elemTrgLangInject marks the position inside the `<xliff>` start tag where
	// a `trgLang` is added when the document declares none and targets are
	// injected. XLIFF 2.1's Schematron (rule F1) requires trgLang if and only if
	// the document carries `<target>` children of `<segment>`/`<ignorable>`, so
	// writing the first target into a source-only file obliges the attribute.
	elemTrgLangInject = "trglang-inject"
)

// elemPos tracks the byte position of a source or target element's inner
// content, or, when start and end coincide, a position where the writer may
// insert an element the source does not carry.
type elemPos struct {
	startOffset int    // byte offset after opening tag
	endOffset   int    // byte offset before closing tag
	blockIdx    int    // 0-based block index
	segIdx      int    // 0-based segment index within the unit
	elemType    string // one of the elem* constants
	// indent is the whitespace run that precedes the segment's `<source>`, used
	// as the leading whitespace of an injected `<target>` so it lands where a
	// hand-written one would. Empty for a document that is not pretty-printed,
	// and for every elemType but elemTargetInject.
	indent string
	// segID is the id of the segment the position belongs to, as the block's
	// segmentation records it.
	segID string
	// original is the element's inner content as the document spells it, and
	// rendered the markup the writer produces for that content while nothing
	// has edited it. Both are set for elemSource and elemTarget only; the
	// skeleton pairs them so an untouched segment is written as it was read.
	original, rendered string
}

// xliff2StreamState holds the mutable state for streaming XLIFF 2.x parsing.
type xliff2StreamState struct {
	// nsStack holds the prefixed namespace declarations of each open element,
	// outer to inner, so the inner markup of a <source> or <target>, parsed on
	// its own, resolves its prefixes as the document binds them.
	nsStack [][]xml.Attr
	reader  *Reader
	ctx     context.Context
	ch      chan<- model.PartResult
	rawText string
	decoder *xml.Decoder

	srcLang       string
	trgLang       string
	version       string
	extraAttrs    []xml.Attr
	fileID        string
	inFile        bool
	inUnit        bool
	inSegment     bool
	inSource      bool
	inTarget      bool
	inNotes       bool
	inNote        bool
	unitID        string
	unitName      string
	unitTranslate string
	// groupIDs is the open <group> id stack, outer to inner. With the file id
	// it forms a unit's structural address; see unitName.
	groupIDs []string
	// names assigns the structural names for this document.
	names model.NameBuilder
	// ids separates the `unit/@id`s this document repeats, so each unit keeps an
	// identity of its own. The DOM path holds the same pair.
	ids model.IDBuilder
	// translateStack is the inheritable XLIFF 2 `translate` flag stack:
	// one entry per open <file>/<group> from outer to inner. Top of
	// stack is the effective parent value for the current element.
	// Document default is "yes" (true).
	translateStack []bool
	segID          string
	blockCount     int
	elemPositions  []elemPos
	elemStartOff   int64

	// Per-segment bookkeeping for the target the source may not carry.
	// segSourceEnd is the offset just past `</source>` (-1 before one is seen),
	// segIndent the whitespace that preceded `<source>`, segHadTarget whether a
	// `<target>` followed, segIdx the segment's position in its unit, and
	// segSID the id the segment's source was recorded under.
	segSourceEnd int
	segIndent    string
	segHadTarget bool
	segIdx       int
	segSID       string
	// rootTagEnd is the offset of the `>` closing the `<xliff>` start tag, where
	// a trgLang is inserted when the document declares none.
	rootTagEnd int

	// Accumulators
	noteBuilder strings.Builder

	// Current unit data
	sourceSegs []seg
	targetSegs []seg
	notes      []string
	states     []string
	// meta holds the unit's metadata by UnitMetaKey; metaGroups is the open
	// metaGroup category stack, and metaType the type of the open meta.
	meta        map[string]string
	metaGroups  []string
	metaType    string
	inMeta      bool
	metaBuilder strings.Builder
	// unitPosStart is the index in elemPositions of the current unit's first
	// position.
	unitPosStart int

	// profileStack holds the slr general profile each open <file> and
	// <group> declares, outer to inner ("" where none), and unitProfile the
	// one the open unit declares. unitSize is the unit's slr:sizeRestriction.
	profileStack []string
	unitProfile  string
	unitSize     string
}

// generalProfile is the slr general profile in force for the open unit: its
// own, else the nearest enclosing <group> or <file>.
func (s *xliff2StreamState) generalProfile() string {
	if s.unitProfile != "" {
		return s.unitProfile
	}
	for _, p := range slices.Backward(s.profileStack) {
		if p != "" {
			return p
		}
	}
	return ""
}

// parentTranslate returns the effective `translate` flag inherited
// from the closest enclosing <file>/<group> on the stack. Document
// default ("yes") is returned when the stack is empty.
func (s *xliff2StreamState) parentTranslate() bool {
	if n := len(s.translateStack); n > 0 {
		return s.translateStack[n-1]
	}
	return true
}

// documentLanguages are the srcLang and trgLang a document declares.
type documentLanguages struct{ source, target model.LocaleID }

// translationLocale is the language the targets of a unit are filed under in a
// document that declares langs.
func (r *Reader) translationLocale(langs documentLanguages, source, targets []seg) model.LocaleID {
	return format.TranslationLocale(r.Doc, langs.source, langs.target, func() bool {
		return !slices.ContainsFunc(targets, func(t seg) bool {
			return !slices.ContainsFunc(source, func(s seg) bool { return s.ID == t.ID && format.SameText(s.Runs, t.Runs) })
		})
	})
}

// readContentStreaming uses streaming XML parsing for skeleton byte-offset tracking.
func (r *Reader) readContentStreaming(ctx context.Context, ch chan<- model.PartResult, content []byte) {
	rawText := string(content)
	decoder := xml.NewDecoder(strings.NewReader(rawText))
	decoder.Strict = false
	decoder.CharsetReader = format.XMLCharsetReader(r.Doc)

	s := &xliff2StreamState{
		reader:       r,
		ctx:          ctx,
		ch:           ch,
		rawText:      rawText,
		decoder:      decoder,
		segSourceEnd: -1,
		rootTagEnd:   -1,
	}

	for {
		tok, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			ch <- model.PartResult{Error: fmt.Errorf("xliff2: parsing: %w", err)}
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			s.pushNamespaces(t)
			s.handleStartElement(t)
		case xml.EndElement:
			s.handleEndElement(t)
			s.nsStack = s.nsStack[:max(len(s.nsStack)-1, 0)]
		case xml.CharData:
			if s.inNote {
				s.noteBuilder.WriteString(string(t))
			}
			if s.inMeta {
				s.metaBuilder.WriteString(string(t))
			}
		}
	}
	s.buildSkeleton()
}

func (s *xliff2StreamState) handleStartElement(t xml.StartElement) {
	switch t.Name.Local {
	case "xliff":
		for _, a := range t.Attr {
			switch a.Name.Local {
			case "srcLang":
				s.srcLang = a.Value
			case "trgLang":
				s.trgLang = a.Value
			case "version":
				s.version = a.Value
			default:
				if isXliffExtraAttrLegacy(a) {
					s.extraAttrs = append(s.extraAttrs, a)
				}
			}
		}
		// The decoder is past the `>` that closes the start tag; the byte
		// before it is where another attribute goes. `<xliff>` always has
		// children, so the tag is never self-closing and the byte before `>` is
		// never the `/` of one.
		if end := int(s.decoder.InputOffset()) - 1; end > 0 && end <= len(s.rawText) {
			s.rootTagEnd = end
		}
	case "file":
		s.inFile = true
		s.fileID = ""
		fileTranslate := true
		for _, a := range t.Attr {
			if a.Name.Local == "id" {
				s.fileID = a.Value
			}
			if a.Name.Local == "translate" && strings.EqualFold(a.Value, "no") {
				fileTranslate = false
			}
		}
		s.translateStack = append(s.translateStack, fileTranslate)
		s.profileStack = append(s.profileStack, "")
		layer := &model.Layer{
			ID:             "file-" + s.fileID,
			Name:           s.fileID,
			Format:         "xliff2",
			Locale:         model.LocaleID(s.srcLang),
			IsMultilingual: true,
			Properties: map[string]string{
				"target-language": s.trgLang,
			},
		}
		if s.version != "" {
			layer.Properties["xliff-version"] = s.version
		}
		for i, a := range s.extraAttrs {
			layer.Properties[extraAttrPropKey(i)] = encodeXMLAttr(a)
		}
		s.reader.emit(s.ctx, s.ch, &model.Part{Type: model.PartLayerStart, Resource: layer})
	case "group":
		gs := &model.GroupStart{ID: attrValueXML(t, "id"), Name: attrValueXML(t, "name")}
		s.reader.emit(s.ctx, s.ch, &model.Part{Type: model.PartGroupStart, Resource: gs})
		s.groupIDs = append(s.groupIDs, gs.ID)
		groupTranslate := s.parentTranslate()
		if v := attrValueXML(t, "translate"); v != "" {
			groupTranslate = !strings.EqualFold(v, "no")
		}
		s.translateStack = append(s.translateStack, groupTranslate)
		s.profileStack = append(s.profileStack, "")
	case "unit":
		s.inUnit = true
		s.unitID = ""
		s.unitName = ""
		s.unitTranslate = ""
		s.segIdx = -1
		s.unitPosStart = len(s.elemPositions)
		s.sourceSegs = nil
		s.targetSegs = nil
		s.notes = nil
		s.states = nil
		s.meta = nil
		s.metaGroups = nil
		s.unitProfile = ""
		s.unitSize = ""
		for _, a := range t.Attr {
			if a.Name.Local == "sizeRestriction" && isSizeRestrictionSpace(a.Name.Space) {
				s.unitSize = a.Value
			}
			switch a.Name.Local {
			case "id":
				s.unitID = a.Value
			case "name":
				s.unitName = a.Value
			case "translate":
				s.unitTranslate = a.Value
			}
		}
	case "profiles":
		if isSizeRestrictionSpace(t.Name.Space) {
			if p := attrValueXML(t, "generalProfile"); p != "" {
				if s.inUnit {
					s.unitProfile = p
				} else if n := len(s.profileStack); n > 0 {
					s.profileStack[n-1] = p
				}
			}
		}
	case "metaGroup":
		if s.inUnit && isMetadataSpace(t.Name.Space) {
			s.metaGroups = append(s.metaGroups, attrValueXML(t, "category"))
		}
	case "meta":
		if s.inUnit && isMetadataSpace(t.Name.Space) {
			s.inMeta = true
			s.metaType = attrValueXML(t, "type")
			s.metaBuilder.Reset()
		}
	case "notes":
		if s.inUnit {
			s.inNotes = true
		}
	case "note":
		if s.inNotes {
			s.inNote = true
			s.noteBuilder.Reset()
		}
	case "segment":
		if s.inUnit {
			s.inSegment = true
			s.segID = ""
			s.segIdx++
			s.segSourceEnd = -1
			s.segIndent = ""
			s.segHadTarget = false
			segState := ""
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "id":
					s.segID = a.Value
				case "state":
					segState = a.Value
				}
			}
			if segState != "" {
				s.states = append(s.states, segState)
			}
		}
	case "source":
		if s.inSegment && !s.inSource && !s.inTarget {
			s.inSource = true
			s.elemStartOff = s.decoder.InputOffset()
		}
	case "target":
		if s.inSegment && !s.inSource && !s.inTarget {
			s.inTarget = true
			s.elemStartOff = s.decoder.InputOffset()
		}
	}
}

func (s *xliff2StreamState) handleEndElement(t xml.EndElement) {
	switch t.Name.Local {
	case "file":
		if s.inFile {
			layer := &model.Layer{ID: "file-" + s.fileID, Name: s.fileID}
			s.reader.emit(s.ctx, s.ch, &model.Part{Type: model.PartLayerEnd, Resource: layer})
			s.inFile = false
		}
		if n := len(s.translateStack); n > 0 {
			s.translateStack = s.translateStack[:n-1]
		}
		if n := len(s.profileStack); n > 0 {
			s.profileStack = s.profileStack[:n-1]
		}
	case "group":
		s.reader.emit(s.ctx, s.ch, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{}})
		if n := len(s.groupIDs); n > 0 {
			s.groupIDs = s.groupIDs[:n-1]
		}
		if n := len(s.translateStack); n > 0 {
			s.translateStack = s.translateStack[:n-1]
		}
		if n := len(s.profileStack); n > 0 {
			s.profileStack = s.profileStack[:n-1]
		}
	case "unit":
		if s.inUnit {
			s.emitUnit()
		}
	case "metaGroup":
		if n := len(s.metaGroups); n > 0 && isMetadataSpace(t.Name.Space) {
			s.metaGroups = s.metaGroups[:n-1]
		}
	case "meta":
		if s.inMeta {
			s.inMeta = false
			if s.metaType != "" {
				category := ""
				if n := len(s.metaGroups); n > 0 {
					category = s.metaGroups[n-1]
				}
				if s.meta == nil {
					s.meta = map[string]string{}
				}
				s.meta[UnitMetaKey(category, s.metaType)] = strings.TrimSpace(s.metaBuilder.String())
			}
		}
	case "notes":
		s.inNotes = false
	case "note":
		if s.inNote {
			s.notes = append(s.notes, s.noteBuilder.String())
			s.inNote = false
		}
	case "segment":
		// A segment carrying no <target> gets the position where one goes, so a
		// writer holding a translation has somewhere to put it. The position is
		// zero-width: with nothing to write the skeleton replays the source
		// bytes unchanged and the round trip stays byte-exact.
		if s.inSegment && !s.segHadTarget && s.segSourceEnd >= 0 {
			s.elemPositions = append(s.elemPositions, elemPos{
				startOffset: s.segSourceEnd,
				endOffset:   s.segSourceEnd,
				blockIdx:    s.blockCount,
				segIdx:      s.segIdx,
				elemType:    elemTargetInject,
				indent:      s.segIndent,
				segID:       s.segSID,
			})
		}
		s.inSegment = false
	case "source":
		if s.inSource {
			s.finishSource()
		}
	case "target":
		if s.inTarget {
			s.finishTarget()
		}
	}
}

func (s *xliff2StreamState) emitUnit() {
	// Inherit translate from the enclosing <file>/<group> stack;
	// the unit's own attribute (if present) overrides.
	translatable := s.parentTranslate()
	if s.unitTranslate != "" {
		translatable = !strings.EqualFold(s.unitTranslate, "no")
	}
	block := model.NewRunsBlock(s.unitID, nil)
	block.Name = unitName(&s.names, append([]string{s.fileID}, s.groupIDs...), s.unitID)
	block.Translatable = translatable
	s.ids.Assign(block)
	recordUnitNameAttr(block, s.unitName)
	for _, st := range s.states {
		if st != "" {
			block.Properties["state"] = st
		}
	}
	for _, note := range s.notes {
		block.AddNote(&model.NoteAnnotation{Text: note})
	}
	maps.Copy(block.Properties, s.meta)
	if s.unitSize != "" {
		applySizeRestriction(block, s.generalProfile(), s.unitSize)
	}
	trgLang := s.reader.translationLocale(documentLanguages{source: model.LocaleID(s.srcLang), target: model.LocaleID(s.trgLang)}, s.sourceSegs, s.targetSegs)
	applySegmentsToBlock(block, s.sourceSegs, s.targetSegs, trgLang)
	// Each element's skeleton reference is paired with the markup the writer
	// renders for the block as read, so a segment nothing edits is written with
	// the document's own bytes. A segment the read itself cannot render leaves
	// the pairing empty, and the writer reports it when it renders the segment.
	for i := s.unitPosStart; i < len(s.elemPositions); i++ {
		ep := &s.elemPositions[i]
		switch ep.elemType {
		case elemSource:
			ep.rendered, _ = renderSourceRef(block, ep.segIdx, ep.segID)
		case elemTarget:
			ep.rendered, _, _ = renderTargetRef(block, trgLang, ep.segIdx, ep.segID)
		}
	}
	s.reader.emit(s.ctx, s.ch, &model.Part{Type: model.PartBlock, Resource: block})
	s.blockCount++
	s.inUnit = false
}

func (s *xliff2StreamState) finishSource() {
	endOff := s.decoder.InputOffset()
	closeTag := "</source>"
	endPos := max(int(endOff)-len(closeTag), 0)
	sid := s.segID
	if sid == "" {
		sid = fmt.Sprintf("s%d", len(s.sourceSegs)+1)
	}
	inner := s.innerContent(endPos)
	s.elemPositions = append(s.elemPositions, elemPos{
		startOffset: int(s.elemStartOff),
		endOffset:   endPos,
		blockIdx:    s.blockCount,
		segIdx:      s.segIdx,
		elemType:    elemSource,
		segID:       sid,
		original:    inner,
	})
	s.segSourceEnd = int(endOff)
	s.segIndent = s.indentBefore(int(s.elemStartOff))
	s.segSID = sid
	s.sourceSegs = append(s.sourceSegs, inlineSeg(sid, inner, s.namespacesInScope()))
	s.inSource = false
}

// innerContent returns the document's bytes between the current element's
// start tag and the end tag that begins at endPos.
func (s *xliff2StreamState) innerContent(endPos int) string {
	start := int(s.elemStartOff)
	if start < 0 || start > endPos || endPos > len(s.rawText) {
		return ""
	}
	return s.rawText[start:endPos]
}

// inlineSeg builds the segment record for one <source> or <target> from the
// element's inner markup, through the same inline parse the DOM path uses: its
// codes become runs and its full inline structure rides on the segment as IR.
func inlineSeg(id, inner, namespaces string) seg {
	inls := parseInlineMarkup(inner, namespaces)
	runs, marks := inlinesToRunsWithMarks(inls)
	return seg{ID: id, Runs: runs, Marks: marks, Content: &Content{Inlines: inls}}
}

// parseInlineMarkup parses the inner markup of a <source> or <target>. Markup
// that does not parse is kept as one text node, so its characters still reach
// the block and the skeleton pairing still writes the element as read.
// namespaces holds the declarations in scope, as attribute markup the wrapper
// element carries.
func parseInlineMarkup(inner, namespaces string) []Inline {
	doc := etree.NewDocument()
	doc.ReadSettings.Permissive = true
	if err := doc.ReadFromString("<inline" + namespaces + ">" + inner + "</inline>"); err != nil || doc.Root() == nil {
		if inner == "" {
			return nil
		}
		return []Inline{{Text: &Text{Content: inner}}}
	}
	return parseInlines(doc.Root())
}

// indentBefore returns the whitespace run that precedes the start tag whose
// inner content begins at innerStart. Attribute values cannot hold a `<` in
// well-formed XML, so the last one before the content opens the tag.
func (s *xliff2StreamState) indentBefore(innerStart int) string {
	if innerStart <= 0 || innerStart > len(s.rawText) {
		return ""
	}
	tagStart := strings.LastIndexByte(s.rawText[:innerStart], '<')
	if tagStart < 0 {
		return ""
	}
	wsStart := tagStart
	for wsStart > 0 && isXMLSpaceByte(s.rawText[wsStart-1]) {
		wsStart--
	}
	return s.rawText[wsStart:tagStart]
}

func isXMLSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func (s *xliff2StreamState) finishTarget() {
	endOff := s.decoder.InputOffset()
	closeTag := "</target>"
	endPos := max(int(endOff)-len(closeTag), 0)
	sid := s.segID
	if sid == "" {
		sid = fmt.Sprintf("s%d", len(s.sourceSegs))
	}
	inner := s.innerContent(endPos)
	s.elemPositions = append(s.elemPositions, elemPos{
		startOffset: int(s.elemStartOff),
		endOffset:   endPos,
		blockIdx:    s.blockCount,
		segIdx:      s.segIdx,
		elemType:    elemTarget,
		segID:       sid,
		original:    inner,
	})
	s.segHadTarget = true
	if tgt := inlineSeg(sid, inner, s.namespacesInScope()); hasTargetContent(tgt.Content.Inlines) {
		s.targetSegs = append(s.targetSegs, tgt)
	}
	s.inTarget = false
}

// hasTargetContent reports whether a <target> holds a translation: an inline
// code, or text that is not only whitespace. An empty or blank <target> is a
// slot with nothing in it yet.
func hasTargetContent(inls []Inline) bool {
	for _, in := range inls {
		if in.Text != nil {
			if strings.TrimSpace(in.Text.Content) != "" {
				return true
			}
			continue
		}
		return true
	}
	return false
}

func (s *xliff2StreamState) buildSkeleton() {
	if len(s.elemPositions) == 0 {
		return
	}
	positions := s.elemPositions
	// The trgLang position sits inside the root start tag, ahead of every
	// element position, and is only worth recording when the document declares
	// no trgLang of its own.
	if s.trgLang == "" && s.rootTagEnd >= 0 {
		positions = append([]elemPos{{
			startOffset: s.rootTagEnd,
			endOffset:   s.rootTagEnd,
			elemType:    elemTrgLangInject,
		}}, positions...)
	}
	skelPos := 0
	for _, ep := range positions {
		if ep.startOffset > skelPos {
			s.reader.skelText(s.rawText[skelPos:ep.startOffset])
		}
		if (ep.elemType == elemSource || ep.elemType == elemTarget) && s.reader.skeletonStore != nil {
			s.reader.skeletonStore.WriteOriginal([]byte(ep.rendered), []byte(ep.original))
		}
		s.reader.skelRef(encodeSkelRef(ep))
		skelPos = ep.endOffset
	}
	if skelPos < len(s.rawText) {
		s.reader.skelText(s.rawText[skelPos:])
	}
	s.reader.skelFlush()
}

// encodeSkelRef spells one skeleton reference: block index, segment index,
// element kind, the segment's id in hex, and the leading whitespace an injected
// target is written with. A segment id may hold a colon, so it is hex-encoded.
// The whitespace is last because it is the only field that may be empty or
// hold anything but digits and letters, and it never holds a colon.
func encodeSkelRef(ep elemPos) string {
	return fmt.Sprintf("%d:%d:%s:%s:%s", ep.blockIdx, ep.segIdx, ep.elemType, hex.EncodeToString([]byte(ep.segID)), ep.indent)
}

// Reader-side skeleton helpers (used only in streaming mode).
var _ = bytes.Equal

func (r *Reader) skelText(s string) {
	if r.skeletonStore != nil && s != "" {
		r.skeletonStore.WriteText([]byte(s))
	}
}

func (r *Reader) skelRef(id string) {
	if r.skeletonStore != nil {
		r.skeletonStore.WriteRef(id)
	}
}

func (r *Reader) skelFlush() {
	// no-op: nothing is buffered; each text write goes straight through
}

// isXliffExtraAttrLegacy is the legacy streaming-path equivalent of
// isXliffCoreAttr (negated). Kept distinct because the streaming path
// uses encoding/xml types whereas the DOM path uses etree types.
func isXliffExtraAttrLegacy(a xml.Attr) bool {
	if a.Name.Space == "" {
		switch a.Name.Local {
		case "version", "srcLang", "trgLang", "xmlns":
			return false
		}
	}
	return true
}

func attrValueXML(t xml.StartElement, local string) string {
	for _, a := range t.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func encodeXMLAttr(a xml.Attr) string {
	return a.Name.Space + "|" + a.Name.Local + "=" + a.Value
}

// pushNamespaces records the prefixed namespace declarations t makes.
func (s *xliff2StreamState) pushNamespaces(t xml.StartElement) {
	var decls []xml.Attr
	for _, a := range t.Attr {
		if a.Name.Space == "xmlns" && a.Name.Local != "" {
			decls = append(decls, a)
		}
	}
	s.nsStack = append(s.nsStack, decls)
}

// namespacesInScope renders the prefixed namespace declarations in scope as
// attribute markup, the innermost declaration of a prefix winning.
func (s *xliff2StreamState) namespacesInScope() string {
	bound := map[string]string{}
	var order []string
	for _, decls := range s.nsStack {
		for _, a := range decls {
			if _, seen := bound[a.Name.Local]; !seen {
				order = append(order, a.Name.Local)
			}
			bound[a.Name.Local] = a.Value
		}
	}
	var b strings.Builder
	for _, prefix := range order {
		b.WriteString(" xmlns:")
		b.WriteString(prefix)
		b.WriteString(`="`)
		_ = xml.EscapeText(&b, []byte(bound[prefix]))
		b.WriteString(`"`)
	}
	return b.String()
}
