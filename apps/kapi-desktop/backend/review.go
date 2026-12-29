package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/memory"
)

// ReviewUnitDetail is the full picture of one review-queue unit for the Review
// page: the rendered source and target text, the unit's check findings, and the
// recorded review state and provenance. Nothing here is cached.
type ReviewUnitDetail struct {
	Locale     string `json:"locale"`
	File       string `json:"file"`
	Key        string `json:"key"`
	Collection string `json:"collection,omitempty"`
	// Source and Target are the unit's display text, placeholders included
	// (model.RunsDisplayText), for a surface that needs one string.
	Source string `json:"source"`
	Target string `json:"target"`
	// Rev is the revision of the translation read here, and Basis that of the
	// original beside it. A decision about what was read names both.
	Rev   string `json:"rev"`
	Basis string `json:"basis"`
	// SourceRuns and TargetRuns are the unit's content as runs, which the
	// Review page draws through the declared run projection so a placeholder
	// reads as a chip with its own text.
	SourceRuns []model.Run `json:"source_runs,omitempty"`
	TargetRuns []model.Run `json:"target_runs,omitempty"`
	// SourceLocale is the project's source language. The reviewer renders the
	// source and target panes in their own writing direction, so both locales
	// have to reach the UI, a right-to-left source (or target) otherwise
	// inherits the app's direction and reads scrambled.
	SourceLocale string `json:"source_locale,omitempty"`
	// Status is the unit's effective ladder state (draft|translated|
	// established), with a fresh state-store decision applied over the presence
	// baseline.
	Status string `json:"status"`
	// ReviewState/Note carry the last recorded decision when it still judges
	// the current translation (approved | rejected).
	ReviewState string `json:"review_state,omitempty"`
	Note        string `json:"note,omitempty"`
	// Origin is the target's provenance when known (from the state store).
	Origin *model.Origin `json:"origin,omitempty"`
	// Findings are the unit's current check findings: the checkset the host
	// holds a translated unit to (host.DocumentChecks), which
	// also marks the unit's review queue row.
	Findings []DesktopFinding `json:"findings"`
	// AIReviewScore/AIReviewModel surface a fresh AI pre-review annotation from
	// the state store (read-derived; loading a unit never calls a provider).
	AIReviewScore *int   `json:"ai_review_score,omitempty"`
	AIReviewModel string `json:"ai_review_model,omitempty"`
	// Context is the host's review model: the point governing the file, the
	// blocks either side of this one, its prior approved version and
	// what is approved for the same words, the check findings with their run
	// anchors, and the provenance of the current target. Absent when the tab
	// has no recipe on disk to resolve a point against.
	Context *host.ReviewContext `json:"context,omitempty"`
}

// findReviewSource locates the resolved content file a unit is in, and answers
// with the source file and the absolute path of its translation into locale.
// file names the unit's document. It is the path of that translation, as in the
// review queue, or the source's own project-relative path, as in a passage.
func (a *App) findReviewSource(op *openProject, locale, file string) (project.ResolvedFile, string, error) {
	pctx := project.NewProjectContext(op.Project, op.Path)
	resolved, err := pctx.ResolveContent(a.formatReg)
	if err != nil {
		return project.ResolvedFile{}, "", fmt.Errorf("resolve content: %w", err)
	}
	root := filepath.Dir(op.Path)
	var named project.ResolvedFile
	var namedTarget string
	for _, rf := range resolved {
		if rf.Item == nil || rf.Item.Target == "" {
			continue
		}
		tgt := pctx.TargetFile(*rf.Item, rf.Relative, model.LocaleID(locale))
		rel, rerr := filepath.Rel(root, tgt)
		if rerr != nil {
			rel = tgt
		}
		if rel == file || tgt == file {
			return rf, tgt, nil
		}
		if filepath.ToSlash(rf.Relative) == filepath.ToSlash(file) {
			named, namedTarget = rf, tgt
		}
	}
	if namedTarget != "" {
		return named, namedTarget, nil
	}
	return project.ResolvedFile{}, "", fmt.Errorf("no content file resolves to target %q (%s)", file, locale)
}

// reviewUnitBlocks reads a source file, overlays its locale's target file and
// returns both document-ordered blocks and a lookup by stable unit key. This is
// the same source/target pairing used by RunChecks. The ordered slice preserves
// neighboring content for the review pane; the map supports direct unit lookup.
// A language without a target file has the translations that its ship gate
// withholds, and before the first translation no unit has a target.
func (a *App) reviewUnitBlocks(ctx context.Context, op *openProject, rf project.ResolvedFile, tgtPath, locale string) ([]*model.Block, map[string]*model.Block, error) {
	pctx := project.NewProjectContext(op.Project, op.Path)
	sourceLang := string(pctx.SourceLocale)
	// Source and target are two renderings of one item, so both are read under
	// the format and reader config the recipe declares for it.
	fmtCfg := pctx.FormatConfigFor(rf.Format, rf.Item)
	passBlocks, err := a.readBlocksForChecks(ctx, rf.Path, rf.Format, fmtCfg, sourceLang)
	if err != nil {
		return nil, nil, host.NoReaderError(err, rf.Relative, rf.Format, a.discoveredPlugins()...)
	}
	var targetBlocks []*model.Block
	switch _, serr := os.Stat(tgtPath); {
	case errors.Is(serr, os.ErrNotExist):
	case serr != nil:
		return nil, nil, fmt.Errorf("target file %q: %w", tgtPath, serr)
	default:
		if targetBlocks, err = a.readBlocksForChecks(ctx, tgtPath, rf.Format, fmtCfg, sourceLang); err != nil {
			return nil, nil, host.NoReaderError(err, rf.Relative, rf.Format, a.discoveredPlugins()...)
		}
	}
	if _, err := a.newProjectEngine(op).OverlayRecordedTargets(ctx, host.TranslatedFile{
		Root: filepath.Dir(op.Path), Source: rf.Path, Path: tgtPath, Format: rf.Format, Locale: model.LocaleID(locale),
	}, passBlocks, targetBlocks); err != nil {
		return nil, nil, err
	}
	byKey := make(map[string]*model.Block, len(passBlocks))
	for _, b := range passBlocks {
		if b.Translatable {
			byKey[convergence.BlockKey(b)] = b
		}
	}
	return passBlocks, byKey, nil
}

// reviewPoints returns the host's point resolver for a review read over op's
// project, or nil when the tab has no recipe on disk to resolve a point
// against.
func (a *App) reviewPoints(ctx context.Context, op *openProject) *host.ReviewPointResolver {
	cmd, err := a.contextCommand(ctx, op)
	if err != nil {
		return nil
	}
	return a.newProjectEngine(op).NewReviewPointResolver(cmd, filepath.Dir(op.Path))
}

// blockCheckFindings flattens the checkset the host holds one translated unit
// to (host.DocumentChecks) for the panel. b is one of blocks, the unit's
// document. collection and sourcePath name its source file, and doc is that
// file project-relative, which a source-side fix addresses.
func (a *App) blockCheckFindings(ctx context.Context, points *host.ReviewPointResolver, blocks []*model.Block, b *model.Block, collection, sourcePath, doc, sourceLang string, locale model.LocaleID) []DesktopFinding {
	findings := []DesktopFinding{}
	// The review surface addresses a unit, and carries its own scope in the
	// queue rather than on each finding, so the point stays unset here.
	var point ContextPointDTO
	for _, uf := range points.DocumentChecks(ctx, collection, sourcePath, sourceLang, string(locale), blocks).Findings(ctx, b) {
		if uf.Target {
			findings = append(findings, toDesktopFinding(uf.Finding, b, "target", string(locale), point))
			continue
		}
		df := toDesktopFinding(uf.Finding, b, "source", sourceLang, point)
		findings = append(findings, withFix(df, uf.Finding, b, doc, model.LocaleID(sourceLang)))
	}
	sortDesktopFindings(findings)
	return findings
}

// GetReviewUnit returns the full review picture for one unit, addressed by
// (locale, file, key) as the review queue lists it, or with the source's path as
// file (findReviewSource).
func (a *App) GetReviewUnit(tabID, locale, file, key string) (*ReviewUnitDetail, error) {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	if op.Project == nil || op.Path == "" {
		return nil, errors.New("project has no kapi.yaml loaded")
	}

	loc, err := requireLocale(locale)
	if err != nil {
		return nil, err
	}
	locale = string(loc)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rf, tgtPath, err := a.findReviewSource(op, locale, file)
	if err != nil {
		return nil, err
	}
	blocks, byKey, err := a.reviewUnitBlocks(ctx, op, rf, tgtPath, locale)
	if err != nil {
		return nil, err
	}
	b, ok := byKey[key]
	if !ok {
		return nil, fmt.Errorf("block %q not found in %s", key, file)
	}

	sourceLang := string(project.NewProjectContext(op.Project, op.Path).SourceLocale)
	targetText := b.TargetText(loc)
	read := state.ReadTarget(b, loc, model.LocaleID(sourceLang))

	detail := &ReviewUnitDetail{
		Locale:       locale,
		File:         file,
		Key:          key,
		Collection:   rf.Collection,
		Source:       model.RunsDisplayText(b.SourceRuns()),
		Target:       model.RunsDisplayText(b.TargetRuns(loc)),
		Rev:          read.Revision,
		Basis:        read.Basis,
		SourceRuns:   b.SourceRuns(),
		TargetRuns:   b.TargetRuns(loc),
		SourceLocale: sourceLang,
		Status:       string(model.TargetStatusTranslated),
	}
	if strings.TrimSpace(targetText) == "" {
		detail.Status = ""
	}

	// Findings: the checkset the host holds a translated unit to, at the point
	// this unit's source file sits at. The review context below reads the same
	// resolver, so the point is resolved once.
	points := a.reviewPoints(ctx, op)
	detail.Findings = a.blockCheckFindings(ctx, points, blocks, b, rf.Collection, rf.Path, filepath.ToSlash(rf.Relative), sourceLang, loc)

	// Recorded decision + provenance from the project state store, when the
	// decision still judges the current translation.
	// The working store is a schema of the project's one store, so this is the
	// engine's handle, not a second opener, and closing it is not ours to do.
	root := filepath.Dir(op.Path)
	var record *state.UnitState
	engine := a.newProjectEngine(op)
	if records, serr := engine.DocumentRecords(ctx, root, engine.DocumentScope(ctx, root, rf.Path), blocks, loc); serr == nil {
		if us, found := records.Of(key); found {
			record = &us
			if !us.Stale(read) {
				if us.Status != "" {
					detail.Status = string(us.Status)
				}
				detail.ReviewState = us.Decision.ReviewState
				detail.Note, _ = us.Decision.Said()
			}
			if us.Origin.Kind != "" {
				o := us.Origin
				detail.Origin = &o
			}
			// Fresh AI pre-review annotation → CONTEXT row ("AI review: 92 (model)").
			if us.AIReview.Fresh(read) {
				score := us.AIReview.Score
				detail.AIReviewScore = &score
				detail.AIReviewModel = us.AIReview.Model
			}
		}
	}
	// Block-side provenance wins when the format carries it.
	if t, ok := b.TargetEdition(loc); ok && t.Origin.Kind != "" {
		o := t.Origin
		detail.Origin = &o
	}

	// The review model the host assembles: the point governing the file, the
	// blocks either side of this one, what it said before, what the checks
	// found, and who decided last. Assembled here rather than in the desktop so
	// the Review page, an MCP agent and the CLI read one answer.
	if cmd, cerr := a.contextCommand(ctx, op); cerr == nil {
		detail.Context = a.newProjectEngine(op).AssembleReviewContext(ctx, host.ReviewContextRequest{
			Cmd:        cmd,
			Root:       root,
			SourcePath: rf.Path,
			Collection: rf.Collection,
			Locale:     locale,
			SourceLang: sourceLang,
			Blocks:     blocks,
			Key:        key,
			Memory:     a.reviewMemoryFor(ctx, op, root),
			Unit:       record,
			Points:     points,
		})
	}

	return detail, nil
}

// reviewMemoryFor returns the content memory a review read leverages: the tab's
// open handle when it has one, else the project's own store. A project with
// neither yields nil, which is the no-leverage case rather than a failure.
func (a *App) reviewMemoryFor(ctx context.Context, op *openProject, root string) memory.ContentMemory {
	if op.memoryHandle != "" {
		if tm, ok := a.memoryHandles.Get(op.memoryHandle); ok && tm != nil {
			return tm
		}
	}
	return a.hostEngine().ReviewMemory(ctx, root)
}

// ReviewQueue lists units awaiting review across all project languages. Source
// units carry IsSource and sort first.
//
// The Active Filter narrows the queue before checker enrichment. Each target row
// gets hasFindings so the UI can prioritize findings and offer clean-only batch
// review. Filtering first avoids running every checker on hidden rows. Enrichment
// is best-effort: unreadable files remain unmarked, and source rows have no target
// to check. Languages counts only rows remaining after filtering.
func (a *App) ReviewQueue(tabID string, filter ProjectFilter) (host.ReviewQueue, error) {
	return a.reviewQueue(tabID, filter, host.ReviewQueueOptions{MarkFindings: true, Revisions: true})
}

// ReviewCounts counts the units ReviewQueue lists under filter, per language.
// It runs no checker, so it answers sooner than the list.
func (a *App) ReviewCounts(tabID string, filter ProjectFilter) ([]host.ReviewLanguage, error) {
	queue, err := a.reviewQueue(tabID, filter, host.ReviewQueueOptions{})
	return queue.Languages, err
}

// reviewQueue is the listing behind ReviewQueue and ReviewCounts. The filter's
// languages replace the ones in opts.
func (a *App) reviewQueue(tabID string, filter ProjectFilter, opts host.ReviewQueueOptions) (host.ReviewQueue, error) {
	langs, lerr := canonicalLocales(filter.Languages)
	if lerr != nil {
		return host.ReviewQueue{}, lerr
	}
	filter.Languages = langs
	opts.Languages = langs

	op := a.getOpenProject(tabID)
	if op == nil {
		return host.ReviewQueue{}, fmt.Errorf("project tab %q not found", tabID)
	}
	if op.Project == nil || !op.onDisk() {
		return host.ReviewQueue{Pending: []host.ReviewQueueItem{}}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sourceLang := string(project.NewProjectContext(op.Project, op.Path).SourceLocale)
	queue, err := a.newProjectEngine(op).ReviewQueue(ctx, op.Path, sourceLang, opts)
	if err != nil {
		return host.ReviewQueue{}, err
	}

	items := filterReviewItems(queue.Pending, filter)
	if items == nil {
		items = []host.ReviewQueueItem{}
	}
	languages := convergence.SummarizeReviewLanguages(items)
	// The engine's summary is over the whole project, so it says whether a source
	// lane exists. Carry that guarantee across the Active-Filter recompute: the
	// source language stays selectable even when the filter left no source rows in
	// this view.
	if src, ok := convergence.SourceLanguageOf(queue.Languages); ok {
		languages = convergence.EnsureSourceLanguage(languages, src)
	}
	out := host.ReviewQueue{
		Pending:   items,
		Languages: languages,
		// The files the engine could not read stay named whatever the filter
		// shows, so an empty view is never taken for a finished queue.
		Warnings: queue.Warnings,
	}
	return out, nil
}

// filterReviewItems narrows a review queue to the Active Filter: its languages,
// its collections and its path glob. The glob is matched against the item's
// SOURCE-relative path, because that is what a content filter is written about;
// matching the target path would fail every filter that does not happen to name
// a locale directory.
//
// An empty filter passes everything, so an unfiltered project is unaffected.
func filterReviewItems(items []host.ReviewQueueItem, filter ProjectFilter) []host.ReviewQueueItem {
	narrowsFiles := filter.FilesNarrowed()
	if len(filter.Languages) == 0 && !narrowsFiles {
		return items
	}
	out := make([]host.ReviewQueueItem, 0, len(items))
	for _, it := range items {
		if len(filter.Languages) > 0 && !slices.Contains(filter.Languages, it.Locale) {
			continue
		}
		if narrowsFiles && !filter.MatchesFile(it.Collection, it.Relative) {
			continue
		}
		out = append(out, it)
	}
	return out
}
