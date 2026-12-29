package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/output"
)

// reviewQueueOutput is the structured result of `kapi status --review`: every
// unit awaiting human review, the derived counterpart of the convergence loop's
// "parked" outcome. One queue holds every language, the source language among
// them, and Languages says how many units each language has waiting.
type reviewQueueOutput struct {
	Project   string           `json:"project,omitempty"`
	Pending   []reviewQueueRow `json:"pending"`
	Languages []ReviewLanguage `json:"languages,omitempty"`
	// Warnings name the declared files the queue could not read
	// (check.WarningFormatNoReader).
	Warnings []check.Warning `json:"warnings,omitempty"`
	// readNothing says every unit the queue resolved was set aside, so an empty
	// queue is one over nothing it could read.
	readNothing bool
	// filter holds the languages --lang narrowed the listing to. Languages
	// still counts the whole queue, so the text can name what waits outside it.
	filter []string
	// limit is how many blocks the text form lists; zero lists every block
	// (output.TextLimit).
	limit int
}

// reviewQueueRow is one unit of the listing with the reference a decision on
// it names. File is the translation's, and Key the source block's.
type reviewQueueRow struct {
	ReviewQueueItem
	Ref change.Ref `json:"ref"`
}

// reviewQueueRows gives each item its reference.
func reviewQueueRows(items []ReviewQueueItem) []reviewQueueRow {
	rows := make([]reviewQueueRow, len(items))
	for i, it := range items {
		rows[i] = reviewQueueRow{ReviewQueueItem: it, Ref: ReviewQueueRef(it)}
	}
	return rows
}

// filterLabel names the languages a filtered listing asked for.
func (o reviewQueueOutput) filterLabel() string {
	langs := make([]string, 0, len(o.filter))
	for _, l := range o.filter {
		if l = strings.TrimSpace(l); l != "" {
			langs = append(langs, l)
		}
	}
	return strings.Join(langs, ", ")
}

// waitingElsewhere lists the languages outside the filter that have units
// waiting, as "en · source (2), nb (1)". It is empty when nothing waits there
// or no filter applies.
// writeClosing writes the files the queue set aside, then, under a limit, how
// many blocks the listing left out. Past the limit, files set aside for the
// same reason share one line.
func (o reviewQueueOutput) writeClosing(w io.Writer) {
	folded := output.Summarized(o.limit, len(o.Warnings))
	if folded {
		fmt.Fprintln(w)
		for _, g := range groupWarnings(o.Warnings) {
			if len(g.sources) == 1 {
				fmt.Fprintf(w, "  Set aside: %s.\n", strings.ReplaceAll(g.message, eachFile, g.sources[0]))
				continue
			}
			fmt.Fprintf(w, "  Set aside (%d files): %s.\n", len(g.sources), g.message)
		}
	} else {
		writeSetAside(w, o.Warnings)
	}
	notShown := 0
	if output.Summarized(o.limit, len(o.Pending)) {
		notShown = len(o.Pending) - o.limit
	}
	if notShown > 0 || folded {
		fmt.Fprintln(w)
		output.WriteNotShown(w, notShown, "block", "blocks")
	}
}

func (o reviewQueueOutput) waitingElsewhere() string {
	if len(o.filter) == 0 {
		return ""
	}
	opts := ReviewQueueOptions{Languages: o.filter}
	var parts []string
	for _, l := range o.Languages {
		if l.Pending == 0 || opts.wants(l.Language) {
			continue
		}
		tag := l.Language
		if l.Source {
			tag += " · source"
		}
		parts = append(parts, fmt.Sprintf("%s (%d)", tag, l.Pending))
	}
	return strings.Join(parts, ", ")
}

// FormatText renders the review queue.
func (o reviewQueueOutput) FormatText(w io.Writer) error {
	defer o.writeClosing(w)
	elsewhere := o.waitingElsewhere()
	if len(o.Pending) == 0 {
		filtered := o.filterLabel()
		switch {
		case o.readNothing && len(o.Warnings) > 0:
			fmt.Fprintln(w, "Nothing could be listed for review: no installed reader opens this project's content.")
		case len(o.Warnings) > 0 && filtered != "":
			fmt.Fprintf(w, "Review queue empty for %s in the content kapi could read: no block there is waiting for a person.\n", filtered)
		case len(o.Warnings) > 0:
			fmt.Fprintln(w, "Review queue empty for the content kapi could read: no block there is waiting for a person.")
		case filtered != "":
			fmt.Fprintf(w, "Review queue empty for %s: no block in %s is waiting for a person.\n", filtered, filtered)
		default:
			fmt.Fprintln(w, "Review queue empty: no block in any language is waiting for a person.")
		}
		if elsewhere != "" {
			fmt.Fprintf(w, "Waiting in other languages: %s. Run `kapi status --review` without --lang to list them.\n", elsewhere)
		}
		return nil
	}
	fmt.Fprintf(w, "%d block(s) awaiting review:\n\n", len(o.Pending))
	t := output.NewTable(w).Accent(1).Headers("locale", "block", "source", "ai")
	s := t.Styles()
	sources, held, stale, left := 0, 0, 0, 0
	shown := len(o.Pending)
	if output.Summarized(o.limit, shown) {
		shown = o.limit
	}
	for i, it := range o.Pending {
		ai := ""
		if it.AIScore != nil {
			ai = fmt.Sprintf("ai %d", *it.AIScore)
			if it.AIModel != "" {
				ai += " (" + it.AIModel + ")"
			}
		}
		lang := it.LanguageTag()
		if it.IsSource {
			sources++
			// The tag stays a tag; the marker rides beside it, so a reader sees
			// which rows are the author's own wording.
			lang += " · source"
			if it.Held {
				held++
			}
		}
		if it.Stale {
			stale++
			if it.LeftForPerson {
				left++
			}
			lang += " · source changed"
		}
		if i >= shown {
			continue
		}
		t.Row(lang, it.File+":"+it.Key, it.Source, s.Dim(ai))
	}
	t.Render()
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Approve a block with `kapi apply`: a decide operation with outcome establish, at the block's document, key and edition, and if_match set to the revision `kapi inspect` reports. The decision lands in the project store and the block is approved.")
	if sources > 0 {
		fmt.Fprintln(w, "Blocks marked `source` are the project's own source language. Approve source wording the same way, with no edition.")
	}
	if stale > 0 {
		fmt.Fprintf(w, "%d block(s) marked `source changed` have a translation of an earlier text. To keep the earlier translation, set basis in the approval to the revision of the current text.\n", stale)
	}
	if n := stale - left; n > 0 {
		fmt.Fprintf(w, "  %d of them are translated again by `kapi up`. If a ship gate withholds the new translation, `kapi merge` writes it to the file.\n", n)
	}
	if left > 0 {
		fmt.Fprintf(w, "  %d of them wait for a person, because somebody wrote the translation: `kapi up` leaves them as they are. Change the translation with `kapi apply`, or make a new draft with `kapi context redraft`.\n", left)
	}
	if held > 0 {
		fmt.Fprintf(w, "%d source block(s) are below the project's translate_after level, so the loop does not translate them yet.\n", held)
	}
	if elsewhere != "" {
		fmt.Fprintf(w, "Also waiting in other languages: %s.\n", elsewhere)
	}
	return nil
}

// relativeToRoot renders a source path relative to the project root, so a path
// filter written against the content ("web/**") can be matched against it. It
// falls back to the path as given: a path outside the root is still an honest
// answer, and an empty one would silently pass every filter.
func relativeToRoot(root, path string) string {
	if root == "" || path == "" {
		return path
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return path
	}
	return filepath.ToSlash(rel)
}

// computeReviewQueue lists the translated units that are not yet approved: the
// review queue. It is derived (recomputed from content + the project state store),
// never tracked.
//
// With marks set, each row in a language marks asks for carries HasFindings:
// whether the checkset a reviewer is shown for the unit (DocumentChecks) finds
// anything in it.
func (a *App) computeReviewQueue(ctx context.Context, proj *project.KapiProject, root string, units []VerifyUnit, unread *UnreadSet, marks *findingMarks) ([]ReviewQueueItem, error) {
	reviewed, err := a.loadReviewedCorrections(ctx, proj, root)
	if err != nil {
		return nil, err
	}
	docs := a.documentIndexOrEmpty(ctx, root)
	var items []ReviewQueueItem
	err = a.eachTranslation(ctx, root, units, unread, func(u VerifyUnit, blocks []*model.Block, over Overlaid) error {
		loc := model.LocaleID(u.Locale)
		recorded := reviewed.document(docs.Scope(root, u.SourcePath), blocks, u.Locale)
		recorded.guessed = over.Guessed
		var checks *DocumentChecks
		if marks.wants(u.Locale) {
			checks = marks.points.DocumentChecks(ctx, u.Collection, u.SourcePath, a.SourceLocale(), u.Locale, blocks)
		}
		for i, b := range blocks {
			if !b.Translatable {
				continue
			}
			// Only a translated unit can await review; an absent target is
			// upstream of review, and a decided pair is out of the queue:
			// approved is done, rejected is back in the work queue (draft)
			// until its translation changes.
			if unitState(b, u.Locale) != string(model.TargetStatusTranslated) {
				continue
			}
			if recorded.decided(b) {
				continue
			}
			item := ReviewQueueItem{
				Locale:       u.Locale,
				Language:     u.Locale,
				Status:       string(model.TargetStatusTranslated),
				File:         u.DisplayPath,
				Relative:     relativeToRoot(root, u.SourcePath),
				Key:          blockKey(b),
				Collection:   u.Collection,
				SourceLocale: string(proj.Defaults.SourceLanguage),
				Source:       preview(model.RunsDisplayText(b.SourceRuns())),
				Target:       preview(model.RunsDisplayText(b.TargetRuns(loc))),
				Position:     i + 1,
				Stale:        recorded.outdated(b),
			}
			item.LeftForPerson = item.Stale && recorded.leftForPerson(b)
			// Surface a fresh AI pre-review annotation (score + model) so the
			// queue can show it. It is read from the state store, never from a
			// provider call.
			if rev, ok := recorded.aiReviewFor(b); ok {
				score := rev.score
				item.AIScore = &score
				item.AIModel = rev.model
			}
			if checks != nil {
				has := len(checks.Findings(ctx, b)) > 0
				item.HasFindings = &has
				if marks.opts.Revisions {
					read := recorded.reading(b)
					item.Rev, item.Basis = read.Revision, read.Basis
				}
			}
			items = append(items, item)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Locale != items[j].Locale {
			return items[i].Locale < items[j].Locale
		}
		if items[i].File != items[j].File {
			return items[i].File < items[j].File
		}
		if items[i].Position != items[j].Position {
			return items[i].Position < items[j].Position
		}
		return items[i].Key < items[j].Key
	})
	return items, nil
}

// eachTranslation reads the units on a pool of workers and hands each one's
// blocks, with the translation overlaid, to take in the order of the units. A
// unit with no translation yet is left out, and so is one whose translation
// has no blocks to review, such as a compiled .mo file. One whose source no
// installed reader opens is recorded in unread, and fails the pass with unread
// nil.
func (a *App) eachTranslation(ctx context.Context, root string, units []VerifyUnit, unread *UnreadSet, take func(u VerifyUnit, blocks []*model.Block, over Overlaid) error) error {
	read := func(ctx context.Context, i int) unitBlocks {
		blocks, missing, over, err := a.bilingualFile(ctx, units[i])
		return unitBlocks{blocks: blocks, over: over, missing: missing, err: err}
	}
	return orderedEach(ctx, len(units), checkWorkers(), read, func(i int, r unitBlocks) error {
		switch {
		case errors.Is(r.err, errTargetUnreadable), r.err != nil && unread.skipUnit(nil, r.err, root, units[i]):
			return nil
		case r.err != nil:
			return r.err
		case r.missing:
			return nil
		}
		return take(units[i], r.blocks, r.over)
	})
}

// unitBlocks is one unit's read: its blocks with the translation overlaid,
// whether the translation is missing, or why it could not be read.
type unitBlocks struct {
	blocks  []*model.Block
	over    Overlaid
	missing bool
	err     error
}

// ReviewQueueOptions narrows a queue listing.
type ReviewQueueOptions struct {
	// Languages limits the listing to these language tags, the source language
	// among them. Empty lists every language.
	Languages []string
	// MarkFindings sets HasFindings on every translation row: whether the
	// checkset a reviewer is shown for the unit finds anything in it. A source
	// row has no translation to check and is left unmarked.
	MarkFindings bool
	// Revisions sets Rev and Basis beside HasFindings: the texts that were
	// checked. It is for a surface where a person approves many rows at once.
	// An agent reads a text before it decides, so its listings leave them out.
	Revisions bool
}

// findingMarks is what marks review queue rows with their findings: the
// points the rows' files sit at, and the languages the listing keeps.
type findingMarks struct {
	points *ReviewPointResolver
	opts   ReviewQueueOptions
}

// newFindingMarks returns the marks a queue listing over the project cmd binds
// asks for, or nil when opts asks for none.
func (a *App) newFindingMarks(cmd Command, root string, opts ReviewQueueOptions) *findingMarks {
	if !opts.MarkFindings || cmd == nil {
		return nil
	}
	return &findingMarks{points: a.NewReviewPointResolver(cmd, root), opts: opts}
}

// wants reports whether a translation row in lang is marked.
func (m *findingMarks) wants(lang string) bool {
	return m != nil && m.opts.wants(lang)
}

// wants reports whether a language belongs in the listing.
func (o ReviewQueueOptions) wants(lang string) bool {
	if len(o.Languages) == 0 {
		return true
	}
	for _, want := range o.Languages {
		if strings.EqualFold(strings.TrimSpace(want), lang) {
			return true
		}
	}
	return false
}

// ReviewQueue lists every unit awaiting a person, in one queue across the
// project's languages: the translated units not yet approved, and the source
// units the project's translate_after level holds or its `established` rung is waiting on. Source
// units carry IsSource and sort first.
//
// The listing is unified; the storage is not. A source decision is recorded
// under the source locale variant and a target decision under the target's, so
// what a row means for the store is what its language says
// (host/sourcereview.go).
func (a *App) ReviewQueue(ctx context.Context, projectPath, sourceLang string, opts ReviewQueueOptions) (ReviewQueue, error) {
	a.InitRegistries()
	ctx = ctxOrBackground(ctx)

	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return ReviewQueue{}, fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(projectPath)
	a.SourceLang = ResolveSourceLocale(sourceLang, proj.Defaults.SourceLanguage)

	units, err := a.UnitsFromProject(proj, root, "")
	if err != nil {
		return ReviewQueue{}, fmt.Errorf("resolve content: %w", err)
	}
	srcUnits, err := a.SourceUnitsFromProject(proj, root)
	if err != nil {
		return ReviewQueue{}, fmt.Errorf("resolve source content: %w", err)
	}
	return a.reviewQueueOf(ctx, proj, root, projectPath, units, srcUnits, opts)
}

// reviewQueueOf is ReviewQueue over the units and the source units of the
// project at projectPath, resolved by the caller.
func (a *App) reviewQueueOf(ctx context.Context, proj *project.KapiProject, root, projectPath string, units, srcUnits []VerifyUnit, opts ReviewQueueOptions) (ReviewQueue, error) {
	var queue ReviewQueue
	cacheErr := a.withParseCache(root, func() error {
		q, qerr := a.computeUnifiedReviewQueue(ctx, proj, projectPath, units, srcUnits, opts, a.newUnreadSetFor("listed for review"), a.newFindingMarks(reviewCommand(ctx, projectPath), root, opts))
		queue = q
		return qerr
	})
	if cacheErr != nil {
		return ReviewQueue{}, cacheErr
	}
	return queue, nil
}

// reviewCommand is a command bound to the project at projectPath, for the
// point resolution a queue listing does outside a command a person ran.
func reviewCommand(ctx context.Context, projectPath string) Command {
	cmd := NewEnvCommand(ctx, "review")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	AddProjectFlag(cmd)
	_ = cmd.Flags().Set(projectFlagName, projectPath)
	return cmd
}

// computeUnifiedReviewQueue merges the target queue and the source queue into
// one listing. units are the (source, locale) pairs the target queue measures;
// srcUnits are the project's source files, which a monolingual project has even
// when it resolves no pair.
//
// A unit whose source no installed reader opens is left out of the queue and
// recorded in unread, and the queue names it in its warnings. With unread nil
// such a unit fails the queue.
func (a *App) computeUnifiedReviewQueue(ctx context.Context, proj *project.KapiProject, projectPath string, units, srcUnits []VerifyUnit, opts ReviewQueueOptions, unread *UnreadSet, marks *findingMarks) (ReviewQueue, error) {
	targets, err := a.computeReviewQueue(ctx, proj, filepath.Dir(projectPath), units, unread, marks)
	if err != nil {
		return ReviewQueue{}, err
	}
	sources, err := a.sourceQueue(ctx, proj, projectPath, srcUnits, unread)
	if err != nil {
		return ReviewQueue{}, err
	}
	sourceLang := string(proj.Defaults.SourceLanguage)

	all := make([]ReviewQueueItem, 0, len(targets)+len(sources))
	for _, it := range sources {
		all = append(all, sourceItemAsQueueItem(it, sourceLang))
	}
	all = append(all, targets...)
	convergence.SortReviewQueue(all)

	// The summary counts the whole queue, so a surface filtered to one language
	// still offers the others.
	languages := convergence.SummarizeReviewLanguages(all)
	// A project with a source lane can always be reviewed at its source, so the
	// source language is a selectable entry even when its source is clean and
	// nothing is pending (count 0). The lane exists when the project declares a
	// source language and resolves source content under review scope; target
	// languages stay queue-driven.
	if sourceLang != "" && len(srcUnits) > 0 {
		languages = convergence.EnsureSourceLanguage(languages, sourceLang)
	}

	pending := all
	if len(opts.Languages) > 0 {
		pending = make([]ReviewQueueItem, 0, len(all))
		for _, it := range all {
			if opts.wants(it.LanguageTag()) {
				pending = append(pending, it)
			}
		}
	}
	return ReviewQueue{Pending: pending, Languages: languages, Warnings: unread.warnings()}, nil
}

// sourceItemAsQueueItem renders one source-queue row as a queue item. The
// source file is both halves of the address: for source content the file a
// reviewer reads and the file a path filter is written against are the same
// file.
func sourceItemAsQueueItem(it SourceQueueItem, sourceLang string) ReviewQueueItem {
	lang := it.SourceLocale
	if lang == "" {
		lang = sourceLang
	}
	return ReviewQueueItem{
		Locale:       lang,
		Language:     lang,
		IsSource:     true,
		File:         it.File,
		Relative:     it.Relative,
		Key:          it.Key,
		Collection:   it.Collection,
		SourceLocale: lang,
		Source:       it.Source,
		Status:       it.Status,
		Held:         it.Held,
		Position:     it.Position,
	}
}
