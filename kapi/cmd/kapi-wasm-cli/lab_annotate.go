//go:build js && wasm

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall/js"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/profile/packs"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/safeio"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/terms"
)

// labInspectAnnotated reads a file as labInspect does and marks what the engine
// finds in its blocks: terms, uses of words to avoid and the results of rule
// checks. Each mark is an overlay on the source text, so a page can highlight it
// in the rendered document.
//
// The annotators need no network. Terms come from the lab project's terms store,
// word findings from its voice profile (labproject.go), and the shape rules, such
// as double spaces, from check.HygieneOverlay.
//
// It returns a Promise of labInspect's {ok, format, json, bytes}. The second
// argument is an optional JSON object, annotateOptions, which says what to run;
// without it the terms, the voice and the checks run. With `pack` or `words` the
// voice findings follow the rules the page names rather than the lab's demo
// voice. With `fix` the answer also has `writable`, and with `pictures` it has
// where the document shows its pictures (pagePictures), each of which labPicture
// reads.
func labInspectAnnotated(_ js.Value, args []js.Value) any {
	if len(args) < 1 {
		return errorResult("labInspectAnnotated expects a path")
	}
	path := args[0].String()
	opts := annotateOptions{Term: true, Voice: true, Check: true}
	if len(args) >= 2 && args[1].Type() == js.TypeString {
		var parsed annotateOptions
		if err := json.Unmarshal([]byte(args[1].String()), &parsed); err == nil {
			opts = parsed
		}
	}
	executor := js.FuncOf(func(_ js.Value, p []js.Value) any {
		resolve := p[0]
		go func() { resolve.Invoke(doInspectAnnotated(path, opts)) }()
		return js.Undefined()
	})
	return js.Global().Get("Promise").New(executor)
}

// annotateOptions toggles which annotators run. The zero value disables all, so
// callers pass an explicit object; labInspectAnnotated defaults all to true when
// no options argument is given.
type annotateOptions struct {
	Term  bool `json:"term"`
	Voice bool `json:"brand"`
	Check bool `json:"qa"`
	// Segment, when set, runs the segmentation engine over each block and writes
	// the primary sentence segmentation overlay, so the preview shows sentence
	// boundaries. SegmentEngine names the engine ("" = default srx; "uax29"
	// bridges to ICU4X in the browser). SegmentLocale (BCP-47, "" = "en") is the
	// content language; locale-sensitive engines (Intl.Segmenter, ICU) tailor
	// their rules to it.
	Segment       bool   `json:"segment"`
	SegmentEngine string `json:"segmentEngine"`
	SegmentLocale string `json:"segmentLocale"`
	// Pack names a built-in starter pack whose voice and terms the text is held
	// to, as `kapi check --pack` holds a file to it. Words are the page's own
	// word rules. With either, both take the place of the lab's demo voice.
	Pack  string         `json:"pack"`
	Words []annotateWord `json:"words"`
	// Fix gives each word finding the change operation that puts its
	// replacement in the text, as the JSON kapiApply takes, in "fix". A file
	// that changes when it is only read and written back gets none (writesBack),
	// and "writable" in the answer is false.
	Fix bool `json:"fix"`
	// Pictures says where the document shows each of its pictures.
	Pictures bool `json:"pictures"`
}

// annotateWord is one word rule a page gives: the forms to use, which are
// marked as terms, and the forms to avoid, which are findings. The forms are in
// the same order, so the second form to use replaces the second one to avoid. A
// form to avoid beyond them is reported under the first.
type annotateWord struct {
	Use   []string `json:"use"`
	Avoid []string `json:"avoid"`
}

// voice is the voice the options hold the text to: the lab's demo voice, or the
// named pack and the page's words.
func (o annotateOptions) voice() (*profile.VoiceProfile, error) {
	if o.Pack == "" && len(o.Words) == 0 {
		return voiceProfile, nil
	}
	voice := &profile.VoiceProfile{ID: "page", Name: "Page"}
	var rules []profile.TermRule
	if o.Pack != "" {
		pack, err := packs.Load(o.Pack)
		if err != nil {
			return nil, err
		}
		voice, rules = pack, pack.CarriedTerms().Rules
	}
	for _, w := range o.Words {
		if len(w.Avoid) == 0 {
			continue
		}
		first := profile.TermRule{Term: w.Avoid[0]}
		if len(w.Use) > 0 {
			first.Replacement, first.ReplacementForms = w.Use[0], w.Use[1:]
		}
		paired := max(1, min(len(w.Use), len(w.Avoid)))
		first.Forms = w.Avoid[paired:]
		rules = append(rules, first)
		for i := 1; i < paired; i++ {
			rules = append(rules, profile.TermRule{Term: w.Avoid[i], Replacement: w.Use[i]})
		}
	}
	return voice.Clone().Carry("page", rules), nil
}

func doInspectAnnotated(path string, opts annotateOptions) (result any) {
	defer func() {
		if r := recover(); r != nil {
			result = errorResult("internal error inspecting file")
		}
	}()

	data, err := os.ReadFile(path)
	if err != nil {
		return errorResult(err.Error())
	}

	// Content-aware detection so an extension shared by several formats
	// (e.g. .xlf/.xliff → XLIFF 1.2 and 2.x) resolves to the reader that
	// actually matches the bytes, not the alphabetically-first claimant.
	fmtName, err := app.FormatReg.Detect(path, registry.DetectOptions{})
	if err != nil {
		return errorResult("unsupported format for " + filepath.Base(path))
	}
	reader, err := app.FormatReg.NewReader(fmtName)
	if err != nil {
		return errorResult(err.Error())
	}

	ctx := context.Background()
	doc := &model.RawDocument{
		URI:          path,
		SourceLocale: "en",
		Encoding:     "UTF-8",
		Reader:       io.NopCloser(bytes.NewReader(data)),
	}
	if opts.Fix {
		// A fix names the text as the change service reads it. That service reads
		// with the skeleton of the format's writer, and some readers keep other
		// codes with one. A format without a writer has no skeleton to read with.
		if writer, werr := app.FormatReg.NewWriter(fmtName); werr == nil {
			defer writer.Close()
			if store := format.NewWiredReadSkeleton(reader, writer); store != nil {
				defer store.Close()
			}
		}
	}
	parts, err := readParts(ctx, reader, doc)
	if err != nil {
		return errorResult(err.Error())
	}

	voice, err := opts.voice()
	if err != nil {
		return errorResult(err.Error())
	}
	annotateParts(ctx, parts, opts, voice)
	writable := opts.Fix && writesBack(ctx, path, fmtName, data)
	if writable {
		addFixes(parts, path, doc.SourceLocale)
	}

	tree := editor.BuildContentTree(parts, string(fmtName))
	treeJSON, err := json.Marshal(tree)
	if err != nil {
		return errorResult(err.Error())
	}

	answer := map[string]any{
		"ok":     true,
		"format": string(fmtName),
		"json":   string(treeJSON),
		"bytes":  len(data),
	}
	if opts.Fix {
		answer["writable"] = writable
	}
	if opts.Pictures {
		pictures, err := json.Marshal(pagePictures(parts, tree.Render))
		if err != nil {
			return errorResult(err.Error())
		}
		answer["pictures"] = string(pictures)
	}
	return answer
}

// readParts reads doc whole and closes reader.
func readParts(ctx context.Context, reader format.DataFormatReader, doc *model.RawDocument) ([]*model.Part, error) {
	defer reader.Close()
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		return nil, err
	}
	var parts []*model.Part
	for res := range reader.Read(ctx) {
		if res.Error != nil {
			return nil, res.Error
		}
		if res.Part != nil {
			parts = append(parts, res.Part)
		}
	}
	return parts, nil
}

// annotateParts walks the part stream and writes source-anchored overlays onto
// every translatable Block, in place. It mirrors what a flow of read-only
// Annotate tools would produce, but emits the overlays directly so the content
// tree's `overlays` view is populated (the streaming check tools today write
// findings as annotations/properties rather than overlays).
func annotateParts(ctx context.Context, parts []*model.Part, opts annotateOptions, voice *profile.VoiceProfile) {
	for _, p := range parts {
		if p == nil || p.Type != model.PartBlock {
			continue
		}
		b, ok := p.Resource.(*model.Block)
		if !ok || !b.Translatable {
			continue
		}
		source := b.SourceText()
		if strings.TrimSpace(source) == "" {
			continue
		}
		runs := b.SourceRuns()

		if opts.Term {
			if ov := termOverlay(ctx, runs, source); ov != nil {
				b.Overlays = append(b.Overlays, *ov)
			}
		}
		if ov := wordsOverlay(opts.Words, runs, source); ov != nil {
			b.Overlays = append(b.Overlays, *ov)
		}
		if opts.Voice {
			if ov := voiceOverlay(voice, runs, source); ov != nil {
				b.Overlays = append(b.Overlays, *ov)
			}
		}
		if opts.Check {
			// The shape checks (double spaces, doubled words) come from the shared
			// check.HygieneOverlay, which judges the run-aware flattening and
			// maps its ranges back onto the runs. `kapi check` reports the same
			// findings as `hygiene.*`.
			if ov := check.HygieneOverlay(runs); ov != nil {
				b.Overlays = append(b.Overlays, *ov)
			}
		}
		if opts.Segment {
			// Write the primary sentence segmentation overlay; BuildContentTree
			// surfaces it as the block's `segments`, which the preview renders as
			// sentence boundaries. Only attach when it actually splits.
			if spans := segmentSpans(ctx, runs, opts.SegmentEngine, opts.SegmentLocale); len(spans) > 1 {
				b.SetSegmentation(model.EditionKey{}, spans)
			}
		}
	}
}

// addFixes gives each finding of parts that has a replacement the operation that
// applies it (check.Fix) to doc, a file written in source. Where a replacement
// would delete something among the words, or the words are in a code span, a URL
// or a code comment, the finding gets none. Nor does a finding whose words are
// another form of the rule's term: a rule names one replacement, which would
// put a singular where the text has a plural.
func addFixes(parts []*model.Part, doc string, source model.LocaleID) {
	for _, p := range parts {
		if p == nil || p.Type != model.PartBlock {
			continue
		}
		b, ok := p.Resource.(*model.Block)
		if !ok || comment.IsBlock(b) {
			continue
		}
		at := change.Ref{Doc: doc, Block: change.BlockKey(b)}
		rev := check.SourceRevision(b, source)
		for _, ov := range b.Overlays {
			if ov.Type != model.OverlayCheck {
				continue
			}
			for _, span := range ov.Spans {
				if !strings.EqualFold(span.Range.TextIn(b.SourceRuns()), span.Props["term"]) {
					continue
				}
				op := check.Fix(check.Finding{Position: span.Range, Metadata: span.Props}, b.SourceRuns(), at, rev, source)
				if op == nil {
					continue
				}
				if raw, err := json.Marshal(op); err == nil {
					span.Props["fix"] = string(raw)
				}
			}
		}
	}
}

// writesBack reports whether data, a file of the format named, comes back as it
// was when it is read and written with no change. A Word file with tracked
// changes does not: its writer accepts them all. A format with no writer does
// not either.
func writesBack(ctx context.Context, path string, name registry.FormatID, data []byte) bool {
	if !app.FormatReg.HasWriter(name) {
		return false
	}
	runner := flow.NewFileRunner(flow.FileRunnerConfig{FormatReg: app.FormatReg, SourceLocale: "en"})
	// A tool that handles no part passes every part on.
	pass := []tool.Tool{&tool.BaseTool{ToolName: "write-back"}}
	var out bytes.Buffer
	if err := runner.RunStream(ctx, "write-back", pass, bytes.NewReader(data), path, name, &out, ""); err != nil {
		return false
	}
	return bytes.Equal(data, out.Bytes()) || sameParts(data, out.Bytes())
}

// sameParts reports whether a and b are ZIP packages with the same files in the
// same order, however each is compressed.
func sameParts(a, b []byte) bool {
	x, xerr := zip.NewReader(bytes.NewReader(a), int64(len(a)))
	y, yerr := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if xerr != nil || yerr != nil || len(x.File) != len(y.File) {
		return false
	}
	budget := safeio.DefaultBudget()
	xs, ys := budget.ZipGuard(), budget.ZipGuard()
	for i := range x.File {
		p, perr := xs.ReadEntry(x.File[i])
		q, qerr := ys.ReadEntry(y.File[i])
		if perr != nil || qerr != nil || x.File[i].Name != y.File[i].Name || !bytes.Equal(p, q) {
			return false
		}
	}
	return true
}

// segmentSpans runs the named segmentation engine ("" = default srx) over the
// source runs in the given locale ("" = "en") and returns its run-anchored
// spans, or nil on any error / when no engine is registered.
func segmentSpans(ctx context.Context, runs []model.Run, engineName, locale string) []model.Span {
	// Build the lab engine for this option (pure-Go srx / raw uax29 / okapi
	// hybrid); all trim, so spans are clean sentences regardless of engine.
	eng, err := demoSegEngine(engineName)
	if err != nil {
		return nil
	}
	if locale == "" {
		locale = "en"
	}
	spans, err := eng.Segment(ctx, runs, model.LocaleID(locale))
	if err != nil {
		return nil
	}
	return spans
}

// termOverlay is the term overlay over the source runs from the lab
// project's terms (labproject.go), located as every other reader of the store
// locates them (terms.LocateOverlay), with French as the target. Returns nil
// when the lab project cannot be opened or nothing matches.
func termOverlay(ctx context.Context, runs []model.Run, _ string) *model.Overlay {
	tb, err := labTermsStore(ctx)
	if err != nil {
		return nil
	}
	ov, err := terms.LocateOverlay(ctx, tb, runs, model.LocaleID("en"), model.LocaleID("fr"))
	if err != nil {
		return nil
	}
	return ov
}

// wordsOverlay marks each use of a page's own words as a term, found by the
// search a word rule uses. Returns nil when no word is used.
func wordsOverlay(words []annotateWord, runs []model.Run, source string) *model.Overlay {
	rules := make([]profile.TermRule, 0, len(words))
	for _, w := range words {
		if len(w.Use) > 0 {
			rules = append(rules, profile.TermRule{Term: w.Use[0], Forms: w.Use[1:]})
		}
	}
	hits := profile.MatchTermRulesInRuns([]profile.TermRuleSet{{Rules: rules}}, source, runs)
	if len(hits) == 0 {
		return nil
	}
	spans := make([]model.Span, 0, len(hits))
	for _, h := range hits {
		props := map[string]string{"term": h.Term}
		if h.Spelled != "" {
			props["spelled"] = h.Spelled
		}
		spans = append(spans, model.Span{Range: model.RangeAnchorForBytes(runs, h.Start, h.End), Props: props})
	}
	return &model.Overlay{Type: model.OverlayTerm, Spans: spans}
}

// voiceOverlay builds an OverlayCheck over the source runs from a voice
// profile: both halves of its deterministic gate, word rules
// (profile.MatchTermRulesInRuns, the search `kapi check` runs) and prohibited
// style patterns (profile.MatchPatternsInRuns). Findings ride on the
// `OverlayCheck` type (the model's fixed overlay enum has no dedicated voice
// type) and are tagged with
// category="voice-vocabulary" or category="voice-pattern" plus the matched term
// or rule, severity and any preferred replacement. A hit a character reference
// spells an edge of carries the words as the page shows them in "spelled".
// Returns nil when nothing matches.
func voiceOverlay(voice *profile.VoiceProfile, runs []model.Run, source string) *model.Overlay {
	hits := profile.MatchTermRulesInRuns(profile.CarriedRuleSets(voice), source, runs)
	patterns := profile.MatchPatternsInRuns(voice, runs)
	if len(hits) == 0 && len(patterns) == 0 {
		return nil
	}
	spans := make([]model.Span, 0, len(hits)+len(patterns))
	for _, h := range hits {
		props := map[string]string{
			"category": "voice-vocabulary",
			"fails":    strconv.FormatBool(h.Fails),
			"term":     h.Term,
		}
		switch h.Kind {
		case profile.VocabCompetitor:
			props["kind"] = "competitor"
			props["message"] = fmt.Sprintf("Competitor term %q found", h.Term)
		default:
			props["kind"] = "forbidden"
			props["message"] = fmt.Sprintf("Forbidden term %q found", h.Term)
		}
		if h.Replacement != "" {
			props["replacement"] = h.Replacement
		}
		if h.Spelled != "" {
			props["spelled"] = h.Spelled
		}
		spans = append(spans, model.Span{
			Range: model.RangeAnchorForBytes(runs, h.Start, h.End),
			Props: props,
		})
	}
	for _, p := range patterns {
		message := p.Description
		if strings.TrimSpace(message) == "" {
			message = fmt.Sprintf("Prohibited pattern %q matched", p.Regex)
		}
		props := map[string]string{
			"category": "voice-pattern",
			"fails":    strconv.FormatBool(p.Fails),
			"kind":     "pattern",
			"pattern":  p.Regex,
			"message":  message,
		}
		if p.Spelled != "" {
			props["spelled"] = p.Spelled
		}
		spans = append(spans, model.Span{Range: model.RangeAnchorForBytes(runs, p.Start, p.End), Props: props})
	}
	return &model.Overlay{Type: model.OverlayCheck, Spans: spans}
}
