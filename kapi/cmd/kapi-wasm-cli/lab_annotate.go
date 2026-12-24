//go:build js && wasm

package main

import (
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

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/profile/packs"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/terms"
)

// labInspectAnnotated reads a file through the kapi format reader exactly like
// labInspect, then runs a small pipeline of read-only annotators over the parsed
// blocks so they gain stand-off overlays — terminology, voice vocabulary and
// rule-based checks — before serializing the content tree. Where plain
// labInspect only parses, this surfaces the engine's interpretations so the
// docs "Anatomy" explorer can highlight vocabulary terms and check findings on
// a rendered document.
//
// The annotators are deterministic and offline: term overlays come from the
// lab project's terms store (LookupAll over the source text), brand overlays
// from profile.MatchVocabulary against the lab's voice profile
// (labproject.go), and check overlays from the shared source-only shape rules
// (double spaces, doubled words — check.HygieneOverlay).
// Each is a source-anchored overlay (naming the zero key) carrying its matched span text
// and type-specific props, picked up by the existing OverlayView serializer.
//
// It returns the same {ok, format, json, bytes} shape as labInspect (a Promise,
// since os.ReadFile and the reader are async under js/wasm), but with the
// blocks' `overlays` populated. An optional second argument is a JSON options
// object: {term:bool, brand:bool, qa:bool} to toggle individual annotators (all
// default to true). With `pack` or `words` the voice findings follow the rules
// the page names rather than the lab's demo voice.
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
}

// annotateWord is one word rule a page gives: the forms to use, which are
// marked as terms, and the forms to avoid, which are findings. The first form
// of each names the rule.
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
		rule := profile.TermRule{Term: w.Avoid[0], Forms: w.Avoid[1:]}
		if len(w.Use) > 0 {
			rule.Replacement, rule.ReplacementForms = w.Use[0], w.Use[1:]
		}
		rules = append(rules, rule)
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
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		reader.Close()
		return errorResult(err.Error())
	}

	var parts []*model.Part
	for res := range reader.Read(ctx) {
		if res.Error != nil {
			reader.Close()
			return errorResult(res.Error.Error())
		}
		if res.Part != nil {
			parts = append(parts, res.Part)
		}
	}
	reader.Close()

	voice, err := opts.voice()
	if err != nil {
		return errorResult(err.Error())
	}
	annotateParts(ctx, parts, opts, voice)

	tree := editor.BuildContentTree(parts, string(fmtName))
	treeJSON, err := json.Marshal(tree)
	if err != nil {
		return errorResult(err.Error())
	}

	return map[string]any{
		"ok":     true,
		"format": string(fmtName),
		"json":   string(treeJSON),
		"bytes":  len(data),
	}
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
			// maps its ranges back onto the runs — the same rules, and the same
			// verdicts, as the `hygiene.*` findings `kapi check` reports.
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
		spans = append(spans, model.Span{
			Range: model.RangeAnchorForBytes(runs, p.Start, p.End),
			Props: map[string]string{
				"category": "voice-pattern",
				"fails":    strconv.FormatBool(p.Fails),
				"kind":     "pattern",
				"pattern":  p.Regex,
				"message":  message,
			},
		})
	}
	return &model.Overlay{Type: model.OverlayCheck, Spans: spans}
}
