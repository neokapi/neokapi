package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/terms"
)

// InspectFile reads a content file through the project's format reader and
// returns the editor ContentTree as JSON, the structure the docs site's
// PreviewKit (DocumentViewer / FormatPreview) renders. Format detection is
// content-aware and scoped to the project's declared plugins, and the project's
// per-format config overrides are applied to the reader so the tree reflects how
// the project parses the file.
//
// Where a translated file exists beside the source, its translations are laid
// over the source blocks, so the tree carries `targets` and DocumentViewer can
// switch between the two.
func (a *App) InspectFile(tabID, filePath string) (string, error) {
	return a.inspect(tabID, filePath, false)
}

// InspectFileAnnotated does everything InspectFile does, then runs the project's
// native, read-only annotators over the parsed blocks so the tree carries
// source-anchored stand-off overlays before serialization:
//
//   - term overlays (type "term") from the project's auto-opened terms
//     (LookupAll over each block's search text, coreprofile.SearchText),
//     carrying the matched surface form, its preferred target translation and
//     domain;
//   - word-rule overlays (type "qa", props.category="voice-vocabulary") from
//     the terms: the forbidden, competitor and retired terms of the project's
//     terms store and the terms the voice governing this file's point carries
//     (coreprofile.MatchTermRulesInRuns), beside that voice's prohibited patterns;
//   - rule-based check overlays (type "qa") from the shared source-only shape rules
//     (double spaces, doubled words: check.HygieneOverlay).
//
// These mirror the overlay shapes the docs "Anatomy" explorer produces in
// kapi/cmd/kapi-wasm-cli/lab_annotate.go, but use the project's real resources
// rather than a seeded in-memory terms / voice profile. DocumentViewer's
// annotations toggle highlights them on the rendered document.
func (a *App) InspectFileAnnotated(tabID, filePath string) (string, error) {
	return a.inspect(tabID, filePath, true)
}

// inspectRelPath renders a file path project-relative, which is the form the
// governance ladder matches item globs against. A path outside the project
// resolves the project's own point.
func inspectRelPath(op *openProject, filePath string) string {
	if op == nil || op.Path == "" || filePath == "" {
		return ""
	}
	rel, err := filepath.Rel(filepath.Dir(op.Path), filePath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	return filepath.ToSlash(rel)
}

// resolveFileLocale returns the language filePath's own text is written in, for
// the format reader. That is the project's source language, unless filePath is a
// content item's Target template resolved for one of the project's target
// locales. Then it is that locale.
//
// A target file opened from the file tree would otherwise be read as the
// project's source language, and an Arabic or Hebrew translation would be drawn
// left to right.
func (a *App) resolveFileLocale(pctx *project.ProjectContext, op *openProject, filePath string) string {
	sourceLang := string(pctx.SourceLocale)
	if sourceLang == "" {
		sourceLang = "en"
	}
	if len(pctx.TargetLocales) == 0 {
		return sourceLang
	}
	abs, err := filepath.Abs(filePath)
	if err != nil {
		abs = filePath
	}
	resolved, err := pctx.ResolveContent(a.formatReg)
	if err != nil {
		return sourceLang
	}
	for i := range resolved {
		rf := resolved[i]
		if rf.Item == nil || rf.Item.Target == "" {
			continue
		}
		for _, loc := range pctx.TargetLocales {
			if tgtPath := a.resolveTargetPath(rf, op, string(loc)); tgtPath != "" && tgtPath == abs {
				return string(loc)
			}
		}
	}
	return sourceLang
}

// inspectAbsPath resolves a project-relative path against the project root, so
// a caller addressing a file the way the recipe names it (a review queue row, a
// resolved point's path) reaches the same file a browser-supplied absolute path
// does. An absolute path is returned unchanged.
func inspectAbsPath(op *openProject, filePath string) string {
	if filePath == "" || filepath.IsAbs(filePath) || op == nil || op.Path == "" {
		return filePath
	}
	return filepath.Join(filepath.Dir(op.Path), filepath.FromSlash(filePath))
}

// inspect is the shared body of InspectFile / InspectFileAnnotated.
func (a *App) inspect(tabID, filePath string, annotate bool) (string, error) {
	op := a.getOpenProject(tabID)
	if op == nil {
		return "", fmt.Errorf("tab %q not found", tabID)
	}
	filePath = inspectAbsPath(op, filePath)

	pctx := project.NewProjectContext(op.Project, op.Path)
	sourceLang := a.resolveFileLocale(pctx, op, filePath)

	fmtName := pctx.DetectFormat(a.formatReg, filePath)
	if fmtName == "" {
		return "", fmt.Errorf("could not detect a format for %q", filepath.Base(filePath))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	parts, err := a.readPartsForInspect(ctx, pctx, filePath, fmtName, sourceLang)
	if err != nil {
		return "", err
	}

	// Overlay any committed target variants from sibling target files so the
	// tree carries `targets` and the viewer's source↔target toggle works.
	a.overlayProjectTargets(ctx, op, pctx, filePath, fmtName, sourceLang, parts)

	if annotate {
		a.annotateParts(ctx, op, parts, inspectRelPath(op, filePath), sourceLang)
	}

	tree := editor.BuildContentTree(parts, fmtName)
	out, err := json.Marshal(tree)
	if err != nil {
		return "", fmt.Errorf("marshal content tree: %w", err)
	}
	return string(out), nil
}

// readPartsForInspect reads a file through its format reader, applying the
// project's per-format config overrides, and returns the full part stream (not
// just blocks) so BuildContentTree can reconstruct the layer/group hierarchy.
func (a *App) readPartsForInspect(ctx context.Context, pctx *project.ProjectContext, path, fmtName, sourceLang string) ([]*model.Part, error) {
	reader, err := a.formatReg.NewReader(registry.FormatID(fmtName))
	if err != nil {
		return nil, fmt.Errorf("no reader for %q: %w", fmtName, err)
	}
	defer reader.Close()

	// Apply the project's format config overrides (e.g. JSON/YAML key rules) so
	// the tree reflects the project's parsing, not bare defaults.
	if cfg, ok := reader.(project.Configurable); ok {
		if cerr := pctx.ConfigureReader(cfg, fmtName); cerr != nil {
			return nil, fmt.Errorf("configure reader for %q: %w", fmtName, cerr)
		}
	}
	// The block cache, the check and the change service read with the skeleton
	// a write would wire, so the tree holds the blocks they name.
	project.WireReadSkeleton(a.formatReg, fmtName, reader)

	content, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	doc := &model.RawDocument{
		URI:          path,
		SourceLocale: model.LocaleID(sourceLang),
		Encoding:     pctx.Encoding,
		Reader:       io.NopCloser(bytes.NewReader(content)),
	}
	if err := format.OpenDocument(ctx, reader, doc); err != nil {
		return nil, fmt.Errorf("open %q: %w", filepath.Base(path), err)
	}

	var parts []*model.Part
	for pr := range reader.Read(ctx) {
		if pr.Error != nil {
			return nil, fmt.Errorf("read %q: %w", filepath.Base(path), pr.Error)
		}
		if pr.Part != nil {
			parts = append(parts, pr.Part)
		}
	}
	return parts, nil
}

// overlayProjectTargets puts the translations into each of the project's target
// locales on the source blocks (host.OverlayRecordedTargets): those of the
// sibling target file, when it exists, and those a ship gate withholds. After this
// the source blocks carry targets, which BuildContentTree serializes.
//
// It resolves the file's content item from the project's resolved content so it
// can use the item's Target template; a file that is not part of the project
// content (or has no Target template) is left source-only.
func (a *App) overlayProjectTargets(ctx context.Context, op *openProject, pctx *project.ProjectContext, filePath, fmtName, sourceLang string, parts []*model.Part) {
	if len(pctx.TargetLocales) == 0 {
		return
	}
	rf := a.resolvedFileFor(pctx, filePath)
	if rf == nil || rf.Item == nil || rf.Item.Target == "" {
		return
	}

	sourceBlocks := blocksFromParts(parts)
	if len(sourceBlocks) == 0 {
		return
	}

	for _, loc := range pctx.TargetLocales {
		lang := string(loc)
		tgtPath := a.resolveTargetPath(*rf, op, lang)
		if tgtPath == "" {
			continue
		}
		var targetBlocks []*model.Block
		switch _, err := os.Stat(tgtPath); {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			continue
		default:
			// A target is the translated rendering of the same item, so it is read
			// under the item's declared format and the recipe's config for it.
			if targetBlocks, err = a.readBlocksForChecks(ctx, tgtPath, rf.Format,
				pctx.FormatConfigFor(rf.Format, rf.Item), sourceLang); err != nil {
				continue
			}
		}
		if _, err := a.newProjectEngine(op).OverlayRecordedTargets(ctx, host.TranslatedFile{
			Root: filepath.Dir(op.Path), Source: rf.Path, Path: tgtPath, Format: rf.Format, Locale: loc,
		}, sourceBlocks, targetBlocks); err != nil {
			slog.Warn("read the withheld translations", "language", lang, "error", err)
		}
	}
}

// resolvedFileFor returns the project's ResolvedFile for an absolute file path,
// or nil when the path is not part of the project's resolved content.
func (a *App) resolvedFileFor(pctx *project.ProjectContext, filePath string) *project.ResolvedFile {
	abs, err := filepath.Abs(filePath)
	if err != nil {
		abs = filePath
	}
	resolved, err := pctx.ResolveContent(a.formatReg)
	if err != nil {
		return nil
	}
	for i := range resolved {
		if resolved[i].Path == abs {
			return &resolved[i]
		}
	}
	return nil
}

// blocksFromParts collects every translatable Block resource from a part stream.
func blocksFromParts(parts []*model.Part) []*model.Block {
	var blocks []*model.Block
	for _, p := range parts {
		if p == nil || p.Type != model.PartBlock {
			continue
		}
		if b, ok := p.Resource.(*model.Block); ok {
			blocks = append(blocks, b)
		}
	}
	return blocks
}

// --- native annotators ------------------------------------------------------

// annotateParts walks the part stream and writes source-anchored stand-off
// overlays onto every translatable Block, in place, using the project's real
// resources: its terms store (term overlays), its word rules and voice profile
// (voice-vocabulary check overlays) and the shared source-only shape rules
// (check.HygieneOverlay). It mirrors
// the wasm "Anatomy" annotator (kapi/cmd/kapi-wasm-cli/lab_annotate.go) so the
// content tree's `overlays` view is populated identically, but sources its term
// and brand data from the open project rather than a seeded demo set.
func (a *App) annotateParts(ctx context.Context, op *openProject, parts []*model.Part, relPath, sourceLang string) {
	pctx := project.NewProjectContext(op.Project, op.Path)
	sourceLoc := model.LocaleID(sourceLang)
	if sourceLoc == "" {
		sourceLoc = model.LocaleID("en")
	}
	var targetLoc model.LocaleID
	if len(pctx.TargetLocales) > 0 {
		targetLoc = pctx.TargetLocales[0]
	}

	var tb terms.Terminology
	if op.tbHandle != "" {
		if h, ok := a.tbHandles.Get(op.tbHandle); ok && h != nil {
			tb = h
		}
	}
	// The overlays describe this file, so the voice is the one governing the
	// point it sits at.
	profile := a.newPointResolver(op, false).at(ctx, "", relPath)
	words := wordRuleSets(ctx, tb, profile, sourceLoc)
	if host.ReportsByPartOfSpeech(op.Project.Defaults.Wording, string(sourceLoc)) {
		words = reportByPartOfSpeech(words)
	}

	for _, b := range blocksFromParts(parts) {
		if !b.Translatable {
			continue
		}
		source := b.SourceText()
		if strings.TrimSpace(source) == "" {
			continue
		}
		runs := b.SourceRuns()

		if tb != nil {
			if ov := termOverlay(ctx, tb, runs, source, sourceLoc, targetLoc); ov != nil {
				b.Overlays = append(b.Overlays, *ov)
			}
		}
		if ov := voiceOverlay(words, profile, runs, source); ov != nil {
			b.Overlays = append(b.Overlays, *ov)
		}
		// Shape checks (double spaces, doubled words) come from the shared
		// check.HygieneOverlay, which judges the run-aware flattening and maps
		// its ranges back onto the runs. A preview highlight and a `kapi check`
		// finding therefore agree by construction rather than by coincidence.
		if ov := check.HygieneOverlay(runs); ov != nil {
			b.Overlays = append(b.Overlays, *ov)
		}
	}
}

// termOverlay is the term overlay over the source runs from the project's
// terms store (terms.LocateOverlay), the same occurrences every other reader
// of the store finds. Returns nil when nothing matches.
func termOverlay(ctx context.Context, tb terms.Terminology, runs []model.Run, _ string, sourceLoc, targetLoc model.LocaleID) *model.Overlay {
	ov, err := terms.LocateOverlay(ctx, tb, runs, sourceLoc, targetLoc)
	if err != nil {
		return nil
	}
	return ov
}

// wordRuleSets are the word rules governing a file's source text: the
// forbidden, competitor and retired terms the project's terms store holds in
// the source language, and the terms the bound voice's file carries (a starter
// pack's terms). Either may be absent.
func wordRuleSets(ctx context.Context, tb terms.Terminology, profile *coreprofile.VoiceProfile, sourceLoc model.LocaleID) []coreprofile.TermRuleSet {
	var sets []coreprofile.TermRuleSet
	if tb != nil {
		if concepts, err := tb.Concepts(ctx); err == nil {
			if rules := terms.SourceWordRules(concepts, sourceLoc); len(rules) > 0 {
				sets = append(sets, coreprofile.TermRuleSet{Rules: rules, Kind: coreprofile.VocabForbidden})
			}
		}
	}
	return append(sets, coreprofile.CarriedRuleSets(profile)...)
}

// reportByPartOfSpeech returns the rules with those that have a part of speech marked
// to report, as `kapi check` applies them where the grammar check is on. No text is
// parsed for the overlay, so each use of such a word is marked.
func reportByPartOfSpeech(sets []coreprofile.TermRuleSet) []coreprofile.TermRuleSet {
	sets = slices.Clone(sets)
	for i := range sets {
		sets[i].Rules = slices.Clone(sets[i].Rules)
		for j, r := range sets[i].Rules {
			sets[i].Rules[j].Advisory = r.Advisory || check.ComparedPartOfSpeech(r.PartOfSpeech) != ""
		}
	}
	return sets
}

// voiceOverlay builds an OverlayCheck over the source runs from the word rules
// governing the file (coreprofile.MatchTermRulesInRuns, the search `kapi
// check` runs) and its voice profile's
// prohibited style patterns (coreprofile.MatchPatternsInRuns). Findings ride on the
// "qa" overlay type (the model's overlay enum has no dedicated type for them)
// tagged with category="voice-vocabulary" or category="voice-pattern" plus the
// matched term or rule, whether it fails, kind and any preferred replacement.
// A hit a character reference spells an edge of carries the words as the page
// shows them in "spelled", over the span of its own text.
// Returns nil when nothing matches.
func voiceOverlay(words []coreprofile.TermRuleSet, profile *coreprofile.VoiceProfile, runs []model.Run, source string) *model.Overlay {
	hits := coreprofile.MatchTermRulesInRuns(words, source, runs)
	patterns := coreprofile.MatchPatternsInRuns(profile, runs)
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
		case coreprofile.VocabCompetitor:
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
		spans = append(spans, model.Span{
			Range: model.RangeAnchorForBytes(runs, p.Start, p.End),
			Props: patternSpanProps(p),
		})
	}
	return &model.Overlay{Type: model.OverlayCheck, Spans: spans}
}

// patternSpanProps renders one prohibited-pattern hit as overlay span props,
// keyed the same way the vocabulary spans are so a single panel renders both.
func patternSpanProps(p coreprofile.PatternHit) map[string]string {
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
	return props
}
