package yaml

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
	yamlv3 "gopkg.in/yaml.v3"
)

// yamlLineRe extracts the 1-based line number yaml.v3 embeds in its parse-error
// messages ("yaml: line 3: …"). yaml.v3 exposes no struct field for the
// position, so RVM diagnostics best-effort it from the message.
var yamlLineRe = regexp.MustCompile(`line (\d+)`)

// Reader implements DataFormatReader for YAML files.
type Reader struct {
	format.BaseFormatReader
	cfg           *Config
	skeletonStore *format.SkeletonStore
	skelBuf       bytes.Buffer // coalesces skeleton text between refs
	eol           string       // detected dominant line ending ("\n" or "\r\n")

	// depth bounds how deep the walk goes into the document, aliases included,
	// repeated counts the nodes it reached through an alias, and limitErr is the
	// first limit it passed.
	depth    *safeio.DepthGuard
	repeated int
	limitErr error
}

// maxRepeatedNodes bounds the nodes a document can repeat through its aliases.
// Aliases to aliases multiply, so a few lines can stand for any number of them.
// yaml.v3 lets a document repeat as many before it looks at their share.
const maxRepeatedNodes = 400_000

// Ensure Reader implements SkeletonStoreEmitter.
var _ format.SkeletonStoreEmitter = (*Reader)(nil)

// NewReader creates a new YAML reader.
func NewReader() *Reader {
	cfg := &Config{}
	return &Reader{
		FormatName:        "yaml",
		FormatDisplayName: "YAML",
		FormatMimeType:    "application/yaml",
		FormatExtensions:  []string{".yaml", ".yml"},
		Cfg:               cfg,
		cfg:               cfg,
	}
}

// SetSkeletonStore sets the skeleton store for streaming skeleton output.
func (r *Reader) SetSkeletonStore(store *format.SkeletonStore) {
	r.skeletonStore = store
}

// skelBytes appends raw bytes to the skeleton buffer if active.
func (r *Reader) skelBytes(b []byte) {
	if r.skeletonStore != nil {
		r.skelBuf.Write(b)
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

// skelFlush writes any remaining buffered text to the skeleton store.
func (r *Reader) skelFlush() {
	if r.skeletonStore != nil && r.skelBuf.Len() > 0 {
		r.skeletonStore.WriteText(r.skelBuf.Bytes())
		r.skelBuf.Reset()
	}
}

// Signature returns detection metadata for this format.
func (r *Reader) Signature() format.FormatSignature {
	return format.FormatSignature{
		MIMETypes:  []string{"application/yaml", "text/yaml", "application/x-yaml"},
		Extensions: []string{".yaml", ".yml"},
	}
}

// Open opens a RawDocument for reading.
func (r *Reader) Open(ctx context.Context, doc *model.RawDocument) error {
	if doc == nil || doc.Reader == nil {
		return errors.New("yaml: nil document or reader")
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
	locale := r.Doc.SourceLocale
	if locale.IsEmpty() {
		locale = model.LocaleEnglish
	}

	layer := &model.Layer{
		ID:         "doc1",
		Name:       r.Doc.URI,
		Format:     "yaml",
		Locale:     locale,
		Encoding:   r.Doc.Encoding,
		MimeType:   "application/yaml",
		Properties: make(map[string]string),
	}
	// Bound the whole-input read with the shared safeio byte budget so an
	// unbounded/oversized stream fails with a typed error (identical limit
	// across CLI/server/WASM — see core/safeio).
	content, err := io.ReadAll(safeio.DefaultBudget().Reader(r.Doc.Reader))
	if err != nil {
		ch <- model.PartResult{Error: fmt.Errorf("yaml: reading: %w", err)}
		return
	}
	bom, content := format.SplitBOM(content)
	r.skelBytes(bom)

	// Detect the source's dominant line-ending convention so the writer
	// can re-emit re-encoded (translated) multi-line scalars with the
	// same convention. This mirrors Okapi's YamlFilter, which records the
	// BOMNewlineEncodingDetector's newline type on open and replays it via
	// getEncoderManager().getLineBreak() in YamlSkeletonWriter — every
	// emitted line break follows the source's convention, never a mix.
	// Set the property before the layer part is emitted: once a part is on
	// the channel the consumer may read it concurrently, so mutating the
	// layer afterwards is a data race.
	r.eol = detectDominantEOL(content)
	layer.Properties["yaml.eol"] = r.eol

	if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerStart, Resource: layer}) {
		return
	}

	blockCounter := 0
	r.depth, r.repeated, r.limitErr = safeio.DefaultBudget().DepthGuard(r.Doc.URI), 0, nil

	// Use a Decoder to support multi-document YAML (--- separators).
	decoder := yamlv3.NewDecoder(strings.NewReader(string(content)))

	// notes accumulates YAML comments in document order so they attach as
	// parity-safe NoteAnnotations to the adjacent translatable block.
	notes := &noteState{}

	if r.skeletonStore != nil {
		// Skeleton mode: collect translatable scalar byte ranges, then
		// build skeleton from raw bytes.
		lineOffsets := buildLineOffsets(content)
		var ranges []scalarRange

		for {
			var node yamlv3.Node
			if err := decoder.Decode(&node); err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				r.addSyntaxDiagnostic(content, err)
				ch <- model.PartResult{Error: fmt.Errorf("yaml: parsing: %w", err)}
				return
			}
			r.collectScalarRanges(ctx, ch, &node, nil, &blockCounter, content, lineOffsets, &ranges, nil, false, notes)
			if r.limitErr != nil {
				ch <- model.PartResult{Error: fmt.Errorf("yaml: parsing: %w", r.limitErr)}
				return
			}
		}

		// Build skeleton from raw bytes and collected ranges.
		r.buildSkeleton(content, ranges)
	} else {
		for {
			var node yamlv3.Node
			if err := decoder.Decode(&node); err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				r.addSyntaxDiagnostic(content, err)
				ch <- model.PartResult{Error: fmt.Errorf("yaml: parsing: %w", err)}
				return
			}
			r.walkNode(ctx, ch, &node, nil, &blockCounter, nil, notes)
			if r.limitErr != nil {
				ch <- model.PartResult{Error: fmt.Errorf("yaml: parsing: %w", r.limitErr)}
				return
			}
		}
	}

	r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: layer})
}

// addSyntaxDiagnostic records an RVM structure.yaml-syntax diagnostic for a
// decode error, best-effort locating it from the line number yaml.v3 embeds in
// the message (doc-level when no line is parseable). No-op when validation is
// off, so the lenient path is byte-identical.
func (r *Reader) addSyntaxDiagnostic(content []byte, err error) {
	if r.ValidationMode() == format.ValidationOff {
		return
	}
	line := yamlErrorLine(err)
	d := format.Diagnostic{
		Severity: format.SeverityMajor,
		Category: "structure.yaml-syntax",
		Message:  err.Error(),
		Line:     line,
	}
	if line > 0 {
		off := lineStartOffset(content, line)
		d.ByteOffset = off
		d.Snippet = format.SnippetAround(content, off, 0)
	}
	r.AddDiagnostic(d)
}

// yamlErrorLine extracts the 1-based line from a yaml.v3 decode error, unwrapping
// *yaml.TypeError (which carries per-field messages) first. Returns 0 when no
// line is present.
func yamlErrorLine(err error) int {
	msg := err.Error()
	var te *yamlv3.TypeError
	if errors.As(err, &te) && len(te.Errors) > 0 {
		msg = te.Errors[0]
	}
	if m := yamlLineRe.FindStringSubmatch(msg); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// lineStartOffset returns the byte offset of the start of the 1-based line in
// content (clamped to len(content)).
func lineStartOffset(content []byte, line int) int {
	if line <= 1 {
		return 0
	}
	cur := 1
	for i, b := range content {
		if b == '\n' {
			cur++
			if cur == line {
				return i + 1
			}
		}
	}
	return len(content)
}

// scalarRange records the byte range of a translatable scalar in the raw YAML content.
type scalarRange struct {
	start   int    // byte offset of the scalar value representation (including quotes)
	end     int    // byte offset past the scalar
	blockID string // block ID (e.g. "tu1")
	style   yamlv3.Style
}

// noteState accumulates YAML comments in document order so they can be
// attached as NoteAnnotations to the adjacent translatable block.
//
// yaml.v3 records comments on three node fields: HeadComment (the full-line
// `# …` lines ABOVE a mapping entry, stored on the entry's KEY node — or
// directly on a sequence-item / document scalar), LineComment (the trailing
// inline `value # …` comment, stored on the value node), and FootComment
// (the full-line `# …` lines BELOW an entry). The reader reads all three, so
// this context survives ingestion. The raw `#` text also rides the skeleton,
// so round-trip stays byte-exact either way.
//
// Comments are markup that stays verbatim in the skeleton; the note is an
// ingestion-only copy of the comment prose. Annotations are NOT part of the
// parity canonical part stream, so this is parity-safe and needs no opt-out
// flag (treatment B.1 of #928).
type noteState struct {
	// pending holds head/standalone comments awaiting the next block, in
	// document order.
	pending []*model.NoteAnnotation
}

// queueComment cleans a raw yaml.v3 comment field and, if it carries prose,
// queues it to attach to the next block emitted in document order.
func (ns *noteState) queueComment(raw string) {
	if ns == nil {
		return
	}
	if n := newCommentNote(raw); n != nil {
		ns.pending = append(ns.pending, n)
	}
}

// attach drains the queued head/standalone comments onto block (in document
// order) and appends the block's own inline and foot comments. Callers must
// invoke this BEFORE emitting the block's Part so the channel never observes
// a block mutated after send.
func (ns *noteState) attach(block *model.Block, inline, foot string) {
	if ns == nil || block == nil {
		return
	}
	for _, n := range ns.pending {
		block.AddNote(n)
	}
	ns.pending = nil
	if n := newCommentNote(inline); n != nil {
		block.AddNote(n)
	}
	if n := newCommentNote(foot); n != nil {
		block.AddNote(n)
	}
}

// newCommentNote converts a raw yaml.v3 comment field (e.g.
// "# line one\n# line two") into a NoteAnnotation, returning nil for an
// empty or whitespace-only comment.
func newCommentNote(raw string) *model.NoteAnnotation {
	text := cleanComment(raw)
	if text == "" {
		return nil
	}
	return &model.NoteAnnotation{Text: text, From: "yaml"}
}

// cleanComment strips the leading `#` marker and a single following space
// from each line of a raw yaml.v3 comment field and drops blank lines,
// yielding the comment prose. Multi-line comments are rejoined with "\n".
func cleanComment(raw string) string {
	if raw == "" {
		return ""
	}
	lines := strings.Split(raw, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		trimmed = strings.TrimPrefix(trimmed, "#")
		trimmed = strings.TrimPrefix(trimmed, " ")
		cleaned = append(cleaned, trimmed)
	}
	return strings.Join(cleaned, "\n")
}

// detectDominantEOL inspects the raw content and returns the source's
// dominant line-ending convention: "\r\n" when CRLF breaks outnumber
// bare LF breaks, otherwise "\n". A file with no line breaks (or pure
// LF) yields "\n", so the LF-source common case is never rewritten.
//
// This mirrors Okapi's BOMNewlineEncodingDetector.getNewlineType(),
// which classifies the whole document by the first / dominant break and
// then YamlSkeletonWriter replays that single convention on every line.
func detectDominantEOL(data []byte) string {
	crlf := 0
	lf := 0
	for i := range data {
		if data[i] == '\n' {
			if i > 0 && data[i-1] == '\r' {
				crlf++
			} else {
				lf++
			}
		}
	}
	if crlf > lf {
		return "\r\n"
	}
	return "\n"
}

type sourceLines struct {
	starts []int
	// For each UTF-8 continuation byte, record the column of its rune.
	wideColumns map[int][]int
}

func buildLineOffsets(data []byte) sourceLines {
	lines := sourceLines{starts: []int{0}, wideColumns: make(map[int][]int)}
	column := 0
	for i, b := range data {
		switch {
		case b == '\n':
			lines.starts = append(lines.starts, i+1)
			column = 0
		case utf8.RuneStart(b):
			column++
		default:
			line := len(lines.starts)
			lines.wideColumns[line] = append(lines.wideColumns[line], column)
		}
	}
	return lines
}

// offset translates yaml.v3's one-based character column to a source byte offset.
func (lines sourceLines) offset(line, column int) int {
	if line < 1 || line > len(lines.starts) || column < 1 {
		return -1
	}
	extra, _ := slices.BinarySearch(lines.wideColumns[line], column)
	return lines.starts[line-1] + column - 1 + extra
}

// descend takes the walk one node deeper. It reports false past a limit, and
// from then on, so the walk stops there.
func (r *Reader) descend(insideAlias bool) bool {
	if r.limitErr != nil {
		return false
	}
	if insideAlias {
		if r.repeated++; r.repeated > maxRepeatedNodes {
			r.limitErr = fmt.Errorf("the aliases repeat more than %d values", maxRepeatedNodes)
			return false
		}
	}
	r.limitErr = r.depth.Enter()
	return r.limitErr == nil
}

// collectScalarRanges walks the yaml.v3 node tree and collects translatable
// scalar byte ranges while also emitting Part events to the channel. This
// mirrors walkNode but additionally records byte positions for skeleton
// construction.
//
// `visiting` tracks alias targets currently on the recursion stack so
// self-referential anchors (e.g. snakeyaml's beanring fixtures where a
// mapping's value aliases back to its own root) terminate instead of
// looping forever.
func (r *Reader) collectScalarRanges(ctx context.Context, ch chan<- model.PartResult,
	node *yamlv3.Node, path []string, blockCounter *int,
	content []byte, lineOffsets sourceLines, ranges *[]scalarRange,
	visiting map[*yamlv3.Node]bool, insideAlias bool, notes *noteState) {

	if !r.descend(insideAlias) {
		return
	}
	defer r.depth.Leave()

	switch node.Kind {
	case yamlv3.DocumentNode:
		for _, child := range node.Content {
			r.collectScalarRanges(ctx, ch, child, path, blockCounter, content, lineOffsets, ranges, visiting, insideAlias, notes)
		}

	case yamlv3.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			keyNode := node.Content[i]
			valNode := node.Content[i+1]
			key := keyNode.Value
			newPath := append(append([]string{}, path...), key)
			notes.queueComment(keyNode.HeadComment)
			r.collectScalarRanges(ctx, ch, valNode, newPath, blockCounter, content, lineOffsets, ranges, visiting, insideAlias, notes)
			notes.queueComment(keyNode.LineComment)
			notes.queueComment(keyNode.FootComment)
		}

	case yamlv3.SequenceNode:
		for i, child := range node.Content {
			indexPath := append(append([]string{}, path...), fmt.Sprintf("[%d]", i))
			r.collectScalarRanges(ctx, ch, child, indexPath, blockCounter, content, lineOffsets, ranges, visiting, insideAlias, notes)
		}

	case yamlv3.ScalarNode:
		// Scalars reached via alias resolution share their source bytes
		// with the original anchor target — we must NOT record a second
		// scalarRange for them, or buildSkeleton would emit the anchor's
		// surrounding skeleton text twice (duplicate keys/values inline)
		// while the alias position (`*id`) stays untouched. Emit the
		// model.Block so callers see the value, but skip the range.
		r.collectScalarRange(ctx, ch, node, path, blockCounter, content, lineOffsets, ranges, insideAlias, notes)

	case yamlv3.AliasNode:
		if node.Alias == nil || visiting[node.Alias] {
			return
		}
		if visiting == nil {
			visiting = map[*yamlv3.Node]bool{}
		}
		visiting[node.Alias] = true
		r.collectScalarRanges(ctx, ch, node.Alias, path, blockCounter, content, lineOffsets, ranges, visiting, true, notes)
		delete(visiting, node.Alias)
	}
}

// collectScalarRange checks if a scalar should be extracted and records
// its byte range. When `insideAlias` is true, emits the Block but does
// not append a scalarRange (the alias's source bytes are at the alias
// position, not the original anchor position).
func (r *Reader) collectScalarRange(ctx context.Context, ch chan<- model.PartResult,
	node *yamlv3.Node, path []string, blockCounter *int,
	content []byte, lineOffsets sourceLines, ranges *[]scalarRange,
	insideAlias bool, notes *noteState) {

	// The value node's own head comment (sequence items / document scalars)
	// joins the pending queue, so it attaches to this block when extracted
	// or rides to the next block otherwise. Aliased scalars share the
	// anchor's node — its comments belong to the definition, so skip them
	// to avoid duplicating the note onto the alias block.
	inline, foot := node.LineComment, node.FootComment
	if insideAlias {
		inline, foot = "", ""
	} else {
		notes.queueComment(node.HeadComment)
	}

	isString := isStringScalar(node)
	if !isString && !r.cfg.ExtractNonStrings {
		return
	}

	text := node.Value
	if node.Style&yamlv3.FoldedStyle != 0 {
		text = foldMoreIndentedRuns(text)
	}
	if strings.TrimSpace(text) == "" {
		return
	}

	keyPath := strings.Join(path, ".")
	if !r.matchesKeyPath(keyPath) {
		return
	}

	// Compute the byte range of this scalar value in the raw content.
	start := lineOffsets.offset(node.Line, node.Column)
	if start < 0 || start >= len(content) {
		// Fallback: emit block without span tracking.
		*blockCounter++
		block := model.NewBlock(fmt.Sprintf("tu%d", *blockCounter), text)
		block.Name = keyPath
		r.classifyBlock(block)
		notes.attach(block, inline, foot)
		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
		return
	}

	start = skipNodeProperties(content, start)
	style := node.Style &^ yamlv3.TaggedStyle
	end := scanScalarEnd(content, start, style, node.Value)

	*blockCounter++
	blockID := fmt.Sprintf("tu%d", *blockCounter)

	block := model.NewBlock(blockID, text)
	block.Name = keyPath

	// Store the scalar style so the writer can re-encode in the same style.
	block.Properties["yaml.style"] = scalarStyleName(style)
	// Store the raw original bytes so the writer can reproduce them byte-exact
	// while they still represent the scalar's text. The text is recorded
	// alongside them: a YAML scalar's bytes cannot be decoded back to text
	// without re-parsing (quoting style, block-scalar chomping and indent all
	// bear on it), so the writer's "are these bytes still current?" test has to
	// be against the text captured here. See core/format.RecordVerbatim.
	if start >= 0 && end <= len(content) && start < end {
		format.RecordVerbatim(block, "yaml.raw", string(content[start:end]), text)
	}
	// Record the source's dominant line ending so the writer re-emits
	// multi-line re-encoded (translated) block scalars with the same
	// convention instead of yaml.v3's hardcoded LF. Only set when CRLF;
	// the LF default needs no rewrite and keeps Properties lean.
	if r.eol == "\r\n" {
		block.Properties["yaml.eol"] = r.eol
	}
	// For block scalars (literal `|`, folded `>`), capture the indicator
	// line (`|`, `|-`, `|+`, `|2`, `>-`, …) so the writer can preserve
	// the chomp / explicit-indent indicator on round-trip. Default in
	// the writer is plain `|`/`>` which loses any modifier.
	//
	// Also capture the content's leading-space indent so the writer can
	// re-emit the body at the same column. Without this, the writer
	// hardcodes 2-space indent and a `street: |\n            123…\n…`
	// fixture round-trips to `street: |\n  123…\n…`, diverging from the
	// upstream byte-exact output.
	if style == yamlv3.LiteralStyle || style == yamlv3.FoldedStyle {
		if start < len(content) && (content[start] == '|' || content[start] == '>') {
			j := start
			for j < len(content) && content[j] != '\n' {
				j++
			}
			block.Properties["yaml.indicator"] = string(content[start:j])
			if j < len(content) {
				if indent := blockContentIndent(content, j+1, node.Value); indent > 0 {
					block.Properties["yaml.indent"] = strconv.Itoa(indent)
				}
			}
		}
	}

	r.classifyBlock(block)

	if !insideAlias {
		*ranges = append(*ranges, scalarRange{
			start:   start,
			end:     end,
			blockID: blockID,
			style:   style,
		})
	}

	notes.attach(block, inline, foot)

	r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
}

// scanScalarEnd determines the end byte offset of a scalar value in raw YAML.
func scanScalarEnd(content []byte, start int, style yamlv3.Style, value string) int {
	if start >= len(content) {
		return start
	}

	switch style &^ yamlv3.TaggedStyle {
	case yamlv3.DoubleQuotedStyle:
		// Scan past the opening quote to find the closing quote.
		return scanQuotedEnd(content, start, '"')

	case yamlv3.SingleQuotedStyle:
		return scanQuotedEnd(content, start, '\'')

	case yamlv3.LiteralStyle, yamlv3.FoldedStyle:
		return scanBlockScalarEnd(content, start, value)

	default:
		// Plain scalar: extends to end of line (before comment), or
		// multi-line plain scalar with continuation lines.
		return scanPlainScalarEnd(content, start, value)
	}
}

// scanTagPrefix returns the byte length of a YAML tag prefix at start
// (`!handle ` or `!`+`<verbatim>`+` `), including any trailing
// whitespace separating the tag from the value. Returns 0 when content
// at start does not begin with `!`.
//
// Examples (ret = bytes consumed):
//
//	"! 'value'"        → 2 ("! ")
//	"!str 'value'"     → 5 ("!str ")
//	"!!str 'value'"    → 6 ("!!str ")
//	"!<verbatim> v"    → 12 ("!<verbatim> ")
func scanTagPrefix(content []byte, start int) int {
	if start >= len(content) || content[start] != '!' {
		return 0
	}
	i := start + 1
	// `!<verbatim>` form.
	if i < len(content) && content[i] == '<' {
		for i < len(content) && content[i] != '>' {
			i++
		}
		if i < len(content) {
			i++ // past `>`
		}
	} else {
		// `!`, `!handle`, or `!!handle` — read up to whitespace or EOL.
		for i < len(content) && content[i] != ' ' && content[i] != '\t' &&
			content[i] != '\n' && content[i] != '\r' {
			i++
		}
	}
	// Consume separating whitespace (but not the line terminator).
	for i < len(content) && (content[i] == ' ' || content[i] == '\t') {
		i++
	}
	return i - start
}

// scanQuotedEnd finds the end of a quoted string (handling escapes).
func scanQuotedEnd(content []byte, start int, quote byte) int {
	if start >= len(content) || content[start] != quote {
		return start
	}
	i := start + 1
	for i < len(content) {
		if content[i] == '\\' && quote == '"' {
			i += 2 // skip escape sequence
			continue
		}
		if content[i] == '\'' && quote == '\'' && i+1 < len(content) && content[i+1] == '\'' {
			i += 2 // skip escaped single quote ''
			continue
		}
		if content[i] == quote {
			return i + 1 // past closing quote
		}
		i++
	}
	return i
}

// blockContentIndent excludes any leading spaces that belong to the value.
func blockContentIndent(content []byte, at int, value string) int {
	for at < len(content) {
		start := at
		for at < len(content) && content[at] == ' ' {
			at++
		}
		indent := at - start
		if at < len(content) && content[at] == '\r' {
			at++
		}
		if at == len(content) || content[at] != '\n' {
			for line := range strings.SplitSeq(value, "\n") {
				if text := strings.TrimLeft(line, " "); text != "" {
					return max(0, indent-(len(line)-len(text)))
				}
			}
			return 0
		}
		at++
	}
	return 0
}

// scanBlockScalarEnd finds the end of a literal (|) or folded (>) block scalar.
func scanBlockScalarEnd(content []byte, start int, value string) int {
	// The indicator line: |, |+, |-, |2, >+, >-, etc., up to and including its newline.
	i := start
	// Skip the indicator character (| or >)
	if i < len(content) && (content[i] == '|' || content[i] == '>') {
		i++
	}
	// Skip optional chomp/indent indicators and inline comment on indicator line
	for i < len(content) && content[i] != '\n' {
		i++
	}
	if i < len(content) && content[i] == '\n' {
		i++ // past the newline after indicator
	}

	contentIndent := blockContentIndent(content, i, value)
	if contentIndent == 0 {
		return i // no content lines
	}

	// Consume all lines that are indented at least contentIndent spaces, or are empty.
	for i < len(content) {
		lineStart := i
		// Check indentation
		spaces := 0
		for i < len(content) && content[i] == ' ' {
			spaces++
			i++
		}
		if i >= len(content) {
			// Trailing spaces at EOF
			return i
		}
		if content[i] == '\r' && i+1 < len(content) && content[i+1] == '\n' {
			i++
		}
		if content[i] == '\n' {
			// Blank lines belong to the block scalar.
			i++
			continue
		}
		if spaces < contentIndent {
			// A less-indented line closes the block scalar.
			return lineStart
		}
		// Skip to end of line
		for i < len(content) && content[i] != '\n' {
			i++
		}
		if i < len(content) {
			i++ // past newline
		}
	}
	return i
}

// scanPlainScalarEnd finds the end of a plain (unquoted) scalar.
func scanPlainScalarEnd(content []byte, start int, value string) int {
	i := start

	// Detect flow context by scanning backwards for unmatched { or [.
	inFlow := isInFlowContext(content, start)

	if inFlow {
		// In flow context, plain scalars are terminated by , } ] or newline.
		for i < len(content) {
			ch := content[i]
			if ch == ',' || ch == '}' || ch == ']' || ch == '\n' {
				break
			}
			i++
		}
		// Trim trailing whitespace
		for i > start && content[i-1] == ' ' {
			i--
		}
		return i
	}

	// Block context: extends to end of line (before comment).
	lineEnd := i
	for lineEnd < len(content) && content[lineEnd] != '\n' {
		lineEnd++
	}

	// A trailing carriage return is part of the CRLF line break, not the
	// scalar value (YAML 1.2 §5.4: a CR immediately preceding the LF is
	// consumed as the line break and never appears in the parsed value).
	// Excluding it here keeps the `\r` in the skeleton so the writer
	// reproduces the source's CRLF around the (possibly translated)
	// scalar, instead of smuggling the CR into the scalar range where it
	// is lost the moment the scalar is re-encoded.
	commentScanEnd := lineEnd
	if commentScanEnd > i && content[commentScanEnd-1] == '\r' {
		commentScanEnd--
	}

	// Trim trailing comment: find " #" pattern
	effectiveEnd := commentScanEnd
	for j := i; j < commentScanEnd; j++ {
		if j+1 < commentScanEnd && content[j] == ' ' && content[j+1] == '#' {
			effectiveEnd = j
			break
		}
	}

	// Decide whether the scalar continues onto subsequent lines.
	//
	// Plain scalars in YAML may carry continuation lines whose
	// content is folded into single spaces in the parsed value — so
	// `strings.Contains(value, "\n")` is *not* a reliable continuation
	// detector. Instead, check whether the next line is indented
	// strictly deeper than the key's column. When it isn't, the
	// scalar is single-line and we trim trailing whitespace.
	startCol := scalarStartColumn(content, start)
	hasContinuation := false
	if lineEnd < len(content) && content[lineEnd] == '\n' {
		next := lineEnd + 1
		nextIndent := 0
		for next < len(content) && content[next] == ' ' {
			nextIndent++
			next++
		}
		if next < len(content) && content[next] != '\n' && nextIndent > startCol {
			hasContinuation = true
		}
	}
	if !hasContinuation {
		end := effectiveEnd
		for end > i && content[end-1] == ' ' {
			end--
		}
		return end
	}

	// Multi-line plain scalar: include continuation lines.
	//
	// Continuations come in two forms in plain YAML scalars:
	//   1. Hard line breaks: the parsed value contains literal `\n`
	//      between lines (rare for plain scalars, but possible).
	//   2. Folded continuations: subsequent lines indented MORE than
	//      the key column. yaml.v3 folds these into single spaces in
	//      the parsed value, so `value` carries no `\n` for them —
	//      the previous `\n`-counting heuristic under-consumed, left
	//      continuation bytes in the skeleton, and the writer
	//      re-emitted them AFTER the substituted translation, causing
	//      duplicate content.
	//
	// Use indentation-based detection so both cases work: walk
	// forward while subsequent lines are either blank or indented
	// strictly deeper than the key column. Stop at the first line
	// indented at-or-below that column.
	i = lineEnd
	if i < len(content) {
		i++ // past newline
	}
	for i < len(content) {
		lineStart := i
		// Measure indent of this line.
		indent := 0
		for i < len(content) && content[i] == ' ' {
			indent++
			i++
		}
		if i >= len(content) {
			// EOF inside trailing indent — include it.
			i = lineStart
			break
		}
		if content[i] == '\n' {
			// Empty line — part of plain scalar continuation if the
			// next non-empty line is indented enough; consume and
			// keep scanning.
			i++
			continue
		}
		if indent <= startCol {
			// Less- or equal-indented than scalar start — not a
			// continuation. Rewind to start of this line.
			i = lineStart
			break
		}
		// Continuation line — consume to end-of-line.
		for i < len(content) && content[i] != '\n' {
			i++
		}
		if i < len(content) {
			i++ // past newline
		}
	}
	if !strings.HasSuffix(value, "\n") && i > 0 && content[i-1] == '\n' {
		i--
	}
	return i
}

// scalarStartColumn returns the 0-based indent threshold a follow-on
// line must exceed to count as a plain-scalar continuation.
//
// For a mapping-value scalar (`key: value` or `- key: value`) the
// threshold is the column of `key` — sibling keys at that column close
// the scalar.
//
// For a list-item-value scalar (`- value`) the threshold is the column
// of `-` — sibling list items at that column close the scalar.
//
// Without the mapping-vs-list distinction a `- key: value\n  sibkey: …`
// pattern (mapping inside a sequence) would mis-classify the sibling
// `sibkey` line as a continuation of the first value, swallowing it
// from the skeleton and producing concatenated output on round-trip.
func scalarStartColumn(content []byte, start int) int {
	// Walk back to the start of the line.
	lineStart := start
	for lineStart > 0 && content[lineStart-1] != '\n' {
		lineStart--
	}
	// Skip leading whitespace.
	col := 0
	for lineStart+col < len(content) && (content[lineStart+col] == ' ' || content[lineStart+col] == '\t') {
		col++
	}
	// If the line is a list item (`- ` after the indent), and a `:` lives
	// between the dash and the scalar value, the scalar is a mapping
	// value embedded in a sequence — the threshold is the key's column
	// (right after `- `), not the dash's column.
	if lineStart+col+1 < len(content) && content[lineStart+col] == '-' && content[lineStart+col+1] == ' ' {
		keyCol := col + 2
		// Look for `:` between key and scalar start (which is at `start`,
		// already past tag prefix). Presence of `:` => mapping value.
		hasColon := false
		for i := lineStart + keyCol; i < start && i < len(content) && content[i] != '\n'; i++ {
			if content[i] == ':' {
				hasColon = true
				break
			}
		}
		if hasColon {
			return keyCol
		}
	}
	return col
}

// isInFlowContext checks if a position is inside a YAML flow context (within { } or [ ]).
func isInFlowContext(content []byte, pos int) bool {
	depth := 0
	for i := pos - 1; i >= 0; i-- {
		switch content[i] {
		case '}', ']':
			depth++
		case '{', '[':
			if depth > 0 {
				depth--
			} else {
				return true
			}
		case '\n':
			// In block context, flow indicators on previous lines don't count
			// unless we're inside a nested flow. If depth > 0 we're still inside
			// a flow started on a previous line.
			if depth == 0 {
				return false
			}
		}
	}
	return false
}

// scalarStyleName returns a string identifier for the yaml scalar style.
func scalarStyleName(style yamlv3.Style) string {
	switch style {
	case yamlv3.DoubleQuotedStyle:
		return "double-quoted"
	case yamlv3.SingleQuotedStyle:
		return "single-quoted"
	case yamlv3.LiteralStyle:
		return "literal"
	case yamlv3.FoldedStyle:
		return "folded"
	case yamlv3.FlowStyle:
		return "flow"
	default:
		return "plain"
	}
}

// buildSkeleton constructs skeleton entries from raw bytes and sorted
// scalar byte ranges.
func (r *Reader) buildSkeleton(content []byte, ranges []scalarRange) {
	// Sort by start offset (they should already be in order from tree walk).
	// SortStableFunc preserves the prior insertion-sort's stable ordering for
	// any equal-start entries, keeping output byte-identical.
	slices.SortStableFunc(ranges, func(a, b scalarRange) int {
		return cmp.Compare(a.start, b.start)
	})

	pos := 0
	for _, sr := range ranges {
		if sr.start > pos {
			r.skelBytes(content[pos:sr.start])
		}
		r.skelRef(sr.blockID)
		pos = sr.end
	}
	// Trailing content
	if pos < len(content) {
		r.skelBytes(content[pos:])
	}
	r.skelFlush()
}

// walkNode emits scalar Parts from the parsed YAML tree.
//
// `visiting` tracks alias targets currently on the recursion stack so
// self-referential anchors terminate instead of looping forever (see
// collectScalarRanges for the same pattern).
func (r *Reader) walkNode(ctx context.Context, ch chan<- model.PartResult, node *yamlv3.Node, path []string, blockCounter *int, visiting map[*yamlv3.Node]bool, notes *noteState) {
	if !r.descend(len(visiting) > 0) {
		return
	}
	defer r.depth.Leave()

	switch node.Kind {
	case yamlv3.DocumentNode:
		// Multi-document: each document node wraps content
		for _, child := range node.Content {
			r.walkNode(ctx, ch, child, path, blockCounter, visiting, notes)
		}

	case yamlv3.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			keyNode := node.Content[i]
			valNode := node.Content[i+1]
			key := keyNode.Value
			newPath := append(append([]string{}, path...), key)
			notes.queueComment(keyNode.HeadComment)
			r.walkNode(ctx, ch, valNode, newPath, blockCounter, visiting, notes)
			notes.queueComment(keyNode.LineComment)
			notes.queueComment(keyNode.FootComment)
		}

	case yamlv3.SequenceNode:
		for i, child := range node.Content {
			indexPath := append(append([]string{}, path...), fmt.Sprintf("[%d]", i))
			r.walkNode(ctx, ch, child, indexPath, blockCounter, visiting, notes)
		}

	case yamlv3.ScalarNode:
		r.emitScalar(ctx, ch, node, path, blockCounter, notes)

	case yamlv3.AliasNode:
		if node.Alias == nil || visiting[node.Alias] {
			return
		}
		if visiting == nil {
			visiting = map[*yamlv3.Node]bool{}
		}
		visiting[node.Alias] = true
		r.walkNode(ctx, ch, node.Alias, path, blockCounter, visiting, notes)
		delete(visiting, node.Alias)
	}
}

func (r *Reader) emitScalar(ctx context.Context, ch chan<- model.PartResult, node *yamlv3.Node, path []string, blockCounter *int, notes *noteState) {
	// The value node's own head comment (sequence items / document scalars)
	// joins the pending queue, so it attaches to this block when extracted
	// or rides to the next block otherwise.
	notes.queueComment(node.HeadComment)

	isString := isStringScalar(node)

	if !isString && !r.cfg.ExtractNonStrings {
		return
	}

	text := node.Value
	if node.Style&yamlv3.FoldedStyle != 0 {
		text = foldMoreIndentedRuns(text)
	}
	if strings.TrimSpace(text) == "" {
		return
	}

	keyPath := strings.Join(path, ".")
	if !r.matchesKeyPath(keyPath) {
		return
	}

	*blockCounter++
	block := model.NewBlock(fmt.Sprintf("tu%d", *blockCounter), text)
	block.Name = keyPath
	r.classifyBlock(block)
	notes.attach(block, node.LineComment, node.FootComment)
	r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
}

// matchesKeyPath checks whether a key path matches the configured patterns.
// If no patterns are configured, all paths match.
func (r *Reader) matchesKeyPath(keyPath string) bool {
	if len(r.cfg.KeyPathPatterns) == 0 {
		return true
	}
	for _, pattern := range r.cfg.KeyPathPatterns {
		if matchGlobPath(pattern, keyPath) {
			return true
		}
	}
	return false
}

// matchGlobPath matches a dot-separated key path against a glob pattern.
// Supports * (matches one segment) and ** (matches zero or more segments).
func matchGlobPath(pattern, path string) bool {
	patParts := strings.Split(pattern, ".")
	pathParts := strings.Split(path, ".")
	return matchParts(patParts, pathParts)
}

// matchParts matches the segments of a path against those of a pattern. After a
// segment that does not match, it continues from the last `**` with one more
// segment in it, so the time it takes grows with the length of the two and not
// with the number of `**` in the pattern.
func matchParts(pat, path []string) bool {
	p, star, from := 0, -1, 0
	for s := 0; s < len(path); {
		switch {
		case p < len(pat) && pat[p] == "**":
			star, from = p, s
			p++
		case p < len(pat) && (pat[p] == "*" || pat[p] == path[s]):
			p++
			s++
		case star >= 0:
			from++
			p, s = star+1, from
		default:
			return false
		}
	}
	for p < len(pat) && pat[p] == "**" {
		p++
	}
	return p == len(pat)
}

func (r *Reader) emit(ctx context.Context, ch chan<- model.PartResult, part *model.Part) bool {
	select {
	case ch <- model.PartResult{Part: part}:
		return true
	case <-ctx.Done():
		return false
	}
}

// classifyBlock applies the configured inline-code rules to a freshly
// built block and marks a value that is only an absolute URL
// non-translatable unless translate_urls is on. A value the inline-code
// rules read as codes alone, with no letter or digit between them, is
// non-translatable too: a translation of it is the value itself.
func (r *Reader) classifyBlock(block *model.Block) {
	if r.cfg.UseCodeFinder {
		r.applyCodeFinder(block)
		if model.RunsHaveInlineCodes(block.SourceRuns()) && !hasLetterOrDigit(block.SourceText()) {
			block.Translatable = false
		}
	}
	if !r.cfg.TranslateURLs && isBareURL(block.SourceText()) {
		block.Translatable = false
	}
}

// hasLetterOrDigit reports whether text holds a letter or a digit.
func hasLetterOrDigit(text string) bool {
	return strings.ContainsFunc(text, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) })
}

// bareURLRe matches a value that is one absolute URL and nothing else:
// a scheme, `://`, and no whitespace.
var bareURLRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://\S+$`)

// isBareURL reports whether text, trimmed, is a single absolute URL.
func isBareURL(text string) bool {
	return bareURLRe.MatchString(strings.TrimSpace(text))
}

// yaml11Bools are the YAML 1.1 boolean spellings that YAML 1.2 (and so
// yaml.v3) resolves as strings. YAML 1.1 parsers, Ruby's Psych among
// them, read these as booleans, so a Rails locale file's `enabled: yes`
// is a flag, not text. `y` and `n` are left out, as Psych and PyYAML
// do, because a one-letter value is more often a real string.
var yaml11Bools = map[string]bool{
	"yes": true, "Yes": true, "YES": true,
	"no": true, "No": true, "NO": true,
	"on": true, "On": true, "ON": true,
	"off": true, "Off": true, "OFF": true,
}

// isStringScalar reports whether a scalar is a string for extraction.
// yaml.v3 resolves numbers, nulls, timestamps and the YAML 1.2 booleans
// to their own tags. A plain (unquoted, untagged) YAML 1.1 boolean
// resolves to !!str in yaml.v3 and is treated as a boolean here, so it
// follows extract_non_strings like every other non-string scalar.
// Quoting it or tagging it `!!str` makes it a string.
func isStringScalar(node *yamlv3.Node) bool {
	if node.Tag != "!!str" && node.Tag != "" {
		return false
	}
	if node.Style == 0 && yaml11Bools[node.Value] {
		return false
	}
	return true
}

// applyCodeFinder replaces each span the configured code finder patterns
// match in a block's text with a code.
func (r *Reader) applyCodeFinder(block *model.Block) {
	format.FindCodesInBlock(block, r.cfg.CodeFinderPatterns())
}

// foldMoreIndentedRuns mirrors snakeyaml's (Okapi reference parser)
// behavior of folding consecutive more-indented lines in a `>` (folded)
// scalar with single spaces, instead of preserving their newlines per
// YAML 1.2 §8.1.3. yaml.v3 implements the spec correctly and yields a
// value where more-indented lines keep their `\n` separators (e.g.
// `"    L3\n    L4"`); snakeyaml flattens them to `"    L3 L4"`.
//
// The okapi YAML filter feeds its parser through a custom javacc
// grammar (net.sf.okapi.filters.yaml.parser.IndentedBlock) that always
// folds adjacent content lines with a space — including more-indented
// runs — and only inserts a newline when a "skeleton" (blank) line
// comes between them. The okapi tokenizer also strips the leading
// indentation of each tokenized line (the parent indent stays in
// skeleton), so when okapi joins two more-indented lines the second
// line contributes only its non-whitespace content. To round-trip
// byte-equal with okapi's writer, we pre-fold the value here so the
// writer's encoder sees the same shape snakeyaml would have produced
// and emits it back identically.
//
// Rule: between any two non-empty value lines separated by EXACTLY one
// `\n`, where BOTH lines start with whitespace (more-indented),
// replace the `\n` plus the second line's leading whitespace with a
// single space. The first line's leading whitespace is preserved so
// the writer can re-emit the more-indented content at the right
// column. Runs of `\n\n` or longer (paragraph boundaries) are
// preserved as-is — those represent source blank lines, which
// snakeyaml emits as separate text spans linked by `lb` codes.
func foldMoreIndentedRuns(s string) string {
	if !strings.Contains(s, "\n") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	n := len(s)
	for i < n {
		// Walk to the next `\n`.
		j := i
		for j < n && s[j] != '\n' {
			j++
		}
		b.WriteString(s[i:j])
		if j >= n {
			return b.String()
		}
		// Count consecutive `\n` starting at j.
		k := j
		for k < n && s[k] == '\n' {
			k++
		}
		runLen := k - j
		if runLen == 1 {
			prev := s[i:j]
			// Find the next line's text bounds and its leading
			// whitespace length.
			lineStart := k
			ws := 0
			for lineStart+ws < n && (s[lineStart+ws] == ' ' || s[lineStart+ws] == '\t') {
				ws++
			}
			textStart := lineStart + ws
			textEnd := textStart
			for textEnd < n && s[textEnd] != '\n' {
				textEnd++
			}
			nextHasContent := textEnd > textStart
			if len(prev) > 0 && nextHasContent && isMoreIndentedLine(prev) && ws > 0 {
				// Fold: replace the single `\n` + leading whitespace
				// with one space, then continue scanning from the
				// non-whitespace start of the second line. The first
				// line's existing indent is preserved so the writer
				// re-emits the more-indented column unchanged.
				b.WriteByte(' ')
				i = textStart
				continue
			}
		}
		// Preserve the `\n` run as-is.
		b.WriteString(s[j:k])
		i = k
	}
	return b.String()
}

// isMoreIndentedLine reports whether a value line starts with
// whitespace (space or tab), marking it as a "more-indented" line in
// folded-scalar terms. yaml.v3 strips the block-scalar content indent
// before returning the value; whatever leading whitespace remains is
// "more than the content indent" and counts as more-indented.
func isMoreIndentedLine(line string) bool {
	if line == "" {
		return false
	}
	c := line[0]
	return c == ' ' || c == '\t'
}

// Close releases resources.
func (r *Reader) Close() error {
	if r.Doc != nil && r.Doc.Reader != nil {
		return r.Doc.Reader.Close()
	}
	return nil
}
