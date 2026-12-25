package host

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
)

// Source review: the author's half of the loop.
//
// A source unit is written, then established when a person reviews it. The
// settle step (check.SettleSourceStatus) only ever stamps `written`, so this
// file holds the other half, in the shape the target side has: a derived
// queue, and a decision recorded in the project state store bound to the
// wording it blessed.

// SourceUnitRef addresses one source unit: the source file as the queue lists it
// and the block key within it. It has no locale: a source unit is the same
// content for every target, so the gate holds the fan-out rather than one
// language of it.
type SourceUnitRef struct {
	File string
	Key  string
}

// sourceVariant is the variant a source decision is recorded under: the
// project's source locale.
//
// A target decision is keyed by the locale it judges, and a source decision is
// about the source locale, so the two cannot collide in the store unless a
// recipe lists its own source language among its targets. That is a recipe
// error.
func sourceVariant(sourceLang string) model.EditionKey {
	return model.Variant(model.LocaleID(sourceLang))
}

// sourceStatusOf is the status of the edition the block was read in.
func sourceStatusOf(b *model.Block) model.SourceStatus {
	e, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
	return model.SourceStatus(e.Status)
}

// establishSource stamps the edition the block was read in as established, a
// person's approval of its wording, and changes nothing else about it.
func establishSource(b *model.Block) {
	b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
}

// sourceApprovals maps a unit (document + block identity) to the source wording
// a human approved, loaded from the project state store.
//
// Only the basis is carried. The approval applies while the source is still
// the one it names, and a source edit is exactly what should drop it: an
// approval of a sentence is not an approval of the sentence that replaced it.
type sourceApprovals struct {
	// source is the project's source language, the key a project read files
	// the source under (state.ReadSource).
	source model.LocaleID
	byUnit map[[2]string]state.UnitState
	// records holds the same approvals by document.
	records map[string][]state.UnitState
	// equal reads state.Document.Equal for the document with a scope.
	equal func(scope string) func() []state.UnitState
}

// approvedSource is the source approvals of one document beside the document
// as a reader holds it now. An approval stays with the text it was given to
// when a text added above takes that one's name (state.Follow).
type approvedSource struct {
	approvals sourceApprovals
	scope     string
	names     state.Names
}

// document matches the approvals of the document scope names with its blocks.
func (s sourceApprovals) document(scope string, blocks []*model.Block) approvedSource {
	var before lastFiled
	if s.equal != nil {
		before.equal = s.equal(scope)
	}
	return approvedSource{approvals: s, scope: scope, names: followBlocks(s.records[scope], blocks,
		func(b *model.Block) state.Reading { return state.ReadSource(b, s.source) }, before)}
}

// approves reports whether the approval given to the text of b still names it:
// by revision where the approval records one, so a changed link withdraws it,
// and by hash where it was recorded before revisions.
func (d approvedSource) approves(b *model.Block) bool {
	unit, ok := d.names.Recorded(blockKey(b))
	if !ok {
		return false
	}
	u, ok := d.approvals.byUnit[sourceUnitKey(d.scope, unit)]
	return ok && u.BasisKnown() && !u.SourceStale(state.ReadSource(b, d.approvals.source))
}

func sourceUnitKey(scope, unit string) [2]string { return [2]string{scope, unit} }

// loadSourceApprovals reads the committed source approvals for a project.
func (a *App) loadSourceApprovals(ctx context.Context, root, sourceLang string) (sourceApprovals, error) {
	out := sourceApprovals{source: model.LocaleID(sourceLang), byUnit: map[[2]string]state.UnitState{}, records: map[string][]state.UnitState{}}
	if root == "" {
		return out, nil
	}
	st, err := a.OpenProjectState(ctx, root)
	if err != nil {
		return out, err
	}
	all, err := st.All(ctx)
	if err != nil {
		return out, err
	}
	want := sourceVariant(sourceLang)
	for _, u := range all {
		if u.SourceStatus != model.SourceStatusEstablished || u.Variant != want {
			continue
		}
		approval := state.UnitState{Unit: u.Unit, ContentHash: u.ContentHash, Basis: u.Basis, Decision: state.Decision{ReviewState: u.Decision.ReviewState}}
		out.byUnit[sourceUnitKey(u.Scope, u.Unit)] = approval
		out.records[u.Scope] = append(out.records[u.Scope], approval)
	}
	out.equal = func(scope string) func() []state.UnitState { return equalBefore(ctx, st, scope, want) }
	return out, nil
}

// SourceQueueItem is one source unit a person is being asked to look at: the
// project's translate_after level holds it, because its checks fail or because
// the level waits for a person to establish it.
type SourceQueueItem struct {
	// File is the source file as the project names it, and Relative its
	// project-relative path. For source content the two are the same file, unlike
	// the target queue where they are a target and its source.
	File     string `json:"file"`
	Relative string `json:"relative,omitempty"`
	Key      string `json:"key"`

	Collection   string `json:"collection,omitempty"`
	SourceLocale string `json:"source_locale,omitempty"`
	Source       string `json:"source"`

	// Status is the settled source rung (written|established).
	Status string `json:"status"`
	// Held reports that the project's translate_after level holds this unit, so the loop
	// is holding its translations.
	Held bool `json:"held"`
	// Failing reports that the unit's source fails its checks.
	Failing bool `json:"failing,omitempty"`
	// Established reports a person's decision that still blesses this exact
	// wording.
	Established bool `json:"established"`
	// Position is the unit's index in its file, counted from 1, so a queue
	// lists a file the way a reader reads it.
	Position int `json:"position,omitempty"`
}

// computeSourceQueue lists the source units awaiting authoring attention: every
// translatable source block the project's translate_after level holds.
//
// It settles exactly the way the coverage path and the in-flow translate-after stage settle,
// through the shared check.SettleSourceStatus, with a committed establishment
// seeded onto the block first so the settle keeps it.
func (a *App) computeSourceQueue(ctx context.Context, proj *project.KapiProject, recipe string, units []VerifyUnit) ([]SourceQueueItem, error) {
	return a.sourceQueue(ctx, proj, recipe, units, nil)
}

// sourceQueue is computeSourceQueue recording in unread each unit whose source
// no installed reader opens, for a caller that names what it left out.
func (a *App) sourceQueue(ctx context.Context, proj *project.KapiProject, recipe string, units []VerifyUnit, unread *UnreadSet) ([]SourceQueueItem, error) {
	root := filepath.Dir(recipe)
	sourceLang := string(proj.Defaults.SourceLanguage)
	approvals, err := a.loadSourceApprovals(ctx, root, sourceLang)
	if err != nil {
		return nil, err
	}
	level, _ := convergeTranslateAfter(proj)
	docs := a.documentIndexOrEmpty(ctx, root)
	var wording *wordingRules
	if level != model.TranslateAfterNone {
		if wording, err = a.newWordingRules(ctx, recipe, sourceLang); err != nil {
			return nil, err
		}
		defer wording.close()
	}

	// Source content is shared across locales, so each source is judged once.
	seen := map[string]bool{}
	var judged []VerifyUnit
	for _, u := range units {
		if !seen[u.SourcePath] {
			seen[u.SourcePath] = true
			judged = append(judged, u)
		}
	}
	var items []SourceQueueItem
	// The sources are read on a pool of workers and taken up here in their
	// order, so the queue is the one a serial pass lists.
	read := func(ctx context.Context, i int) unitBlocks {
		blocks, err := a.readSource(ctx, judged[i])
		return unitBlocks{blocks: blocks, err: err}
	}
	err = orderedEach(ctx, len(judged), checkWorkers(), read, func(n int, r unitBlocks) error {
		u, blocks, berr := judged[n], r.blocks, r.err
		if berr != nil {
			if errors.Is(berr, registry.ErrUnknownFormat) {
				// No reader on this machine: recorded for a caller that names
				// what it left out.
				unread.Skip(berr, relativeToRoot(root, u.SourcePath), u.SourceFormat)
				return nil
			}
			return berr
		}
		// A level that holds nothing lists no source, so its blocks are not
		// judged; a source that cannot be read still fails the queue.
		if level == model.TranslateAfterNone {
			return nil
		}
		approved := approvals.document(docs.Scope(root, u.SourcePath), blocks)
		display := relativeToRoot(root, u.SourcePath)

		for i, b := range blocks {
			if !b.Translatable || !model.RunsHaveContent(b.SourceRuns()) {
				continue
			}
			text := model.RunsDisplayText(b.SourceRuns())
			if approved.approves(b) {
				establishSource(b)
			}
			found, werr := wording.findings(ctx, u.SourcePath, b)
			if werr != nil {
				return werr
			}
			check.SettleSourceStatus(ctx, b, found...)

			if level.AdmitsBlock(b) {
				continue
			}
			items = append(items, SourceQueueItem{
				File:         display,
				Relative:     display,
				Key:          blockKey(b),
				Collection:   u.Collection,
				SourceLocale: sourceLang,
				Source:       preview(text),
				Status:       string(sourceStatusOf(b)),
				Held:         true,
				Failing:      b.SourceFailing(),
				Established:  sourceStatusOf(b) == model.SourceStatusEstablished,
				Position:     i + 1,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool {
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

// SourceStateSeeder returns the flow hook that stamps committed source
// approvals onto blocks as they leave the reader, or nil when the project has
// none (so an unapproved project pays nothing).
//
// It is what makes a run agree with the report. The in-flow translate-after stage settles
// from the checks on every pass, which only ever stamps `written`; without the
// committed decision on the block first, `kapi status` would call a unit
// established while the run beside it held that same unit at `translate_after:
// established`.
//
// The approvals are read once, when the run starts. A run is a snapshot of the
// project anyway, and re-reading the store per block would put a query on the
// hot path of every unit in the project. A document with approvals is read
// once more, because an approval is matched with the whole document.
func (a *App) SourceStateSeeder(ctx context.Context, proj *project.KapiProject, root, sourceLang string) (func(string, *model.Block), error) {
	approvals, err := a.loadSourceApprovals(ctx, root, sourceLang)
	if err != nil {
		return nil, err
	}
	if len(approvals.byUnit) == 0 {
		return nil, nil
	}
	units, err := a.SourceUnitsFromProject(proj, root)
	if err != nil {
		return nil, fmt.Errorf("resolve source content: %w", err)
	}
	docs := a.documentIndexOrEmpty(ctx, root)
	var mu sync.Mutex
	byPath := map[string]approvedSource{}
	document := func(sourcePath string) approvedSource {
		mu.Lock()
		defer mu.Unlock()
		if d, ok := byPath[sourcePath]; ok {
			return d
		}
		scope := docs.Scope(root, sourcePath)
		d := approvedSource{approvals: approvals, scope: scope}
		if len(approvals.records[scope]) > 0 {
			if i := slices.IndexFunc(units, func(u VerifyUnit) bool { return u.SourcePath == sourcePath }); i >= 0 {
				// The run reports a source it cannot read. Here each approval
				// then answers for the name it was given under.
				if blocks, rerr := a.readSource(ctx, units[i]); rerr == nil {
					d = approvals.document(scope, blocks)
				}
			}
		}
		byPath[sourcePath] = d
		return d
	}
	return func(sourcePath string, b *model.Block) {
		if b == nil || !b.Translatable {
			return
		}
		if document(sourcePath).approves(b) {
			establishSource(b)
		}
	}, nil
}

// SourceQueue is the public entry point onto computeSourceQueue: it loads the
// project, resolves its source content and returns the units awaiting authoring
// attention.
func (a *App) SourceQueue(ctx context.Context, projectPath, sourceLang string) ([]SourceQueueItem, error) {
	a.InitRegistries()
	ctx = ctxOrBackground(ctx)

	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(projectPath)
	a.SourceLang = ResolveSourceLocale(sourceLang, proj.Defaults.SourceLanguage)

	// The source queue measures the author's content, so it reads the project's
	// source directly: a monolingual project has a source to judge even though
	// it resolves no per-locale unit.
	units, err := a.SourceUnitsFromProject(proj, root)
	if err != nil {
		return nil, fmt.Errorf("resolve source content: %w", err)
	}
	return a.computeSourceQueue(ctx, proj, projectPath, units)
}

// reviewSourceUnit answers ReviewUnitWithOptions for a unit in the source
// language: the wording, the rung it settles at, the decision recorded under
// the source locale variant, and, when asked for, the same review model a
// translation of it is judged against.
//
// The neighbours carry source alone. The content under review is the content,
// so there is no target half to overlay.
func (a *App) reviewSourceUnit(ctx context.Context, proj *project.KapiProject, root, projectPath string, ref ReviewUnitRef, opts ReviewUnitOptions) (*ReviewUnitInfo, error) {
	sourceLang := a.SourceLang
	units, err := a.SourceUnitsFromProject(proj, root)
	if err != nil {
		return nil, fmt.Errorf("resolve source content: %w", err)
	}
	approvals, err := a.loadSourceApprovals(ctx, root, sourceLang)
	if err != nil {
		return nil, err
	}
	docs := a.documentIndexOrEmpty(ctx, root)

	for _, u := range units {
		if relativeToRoot(root, u.SourcePath) != ref.File {
			continue
		}
		blocks, berr := a.readSource(ctx, u)
		if berr != nil {
			// The request names this file, so a missing reader fails it and
			// names the plugin to install.
			return nil, NoReaderError(berr, ref.File, u.SourceFormat, a.discoveredPlugins()...)
		}
		approved := approvals.document(docs.Scope(root, u.SourcePath), blocks)
		for _, b := range blocks {
			if !b.Translatable || blockKey(b) != ref.Key {
				continue
			}
			text := model.RunsDisplayText(b.SourceRuns())
			if approved.approves(b) {
				establishSource(b)
			}
			check.SettleSourceStatus(ctx, b)

			info := &ReviewUnitInfo{
				Locale:     sourceLang,
				Language:   sourceLang,
				IsSource:   true,
				File:       ref.File,
				Key:        ref.Key,
				Collection: u.Collection,
				Source:     text,
				Status:     string(sourceStatusOf(b)),
			}
			st, serr := a.OpenProjectState(ctx, root)
			if serr != nil {
				return nil, serr
			}
			records, rerr := sourceRecords(ctx, st, docs.Scope(root, u.SourcePath), blocks, sourceLang)
			if rerr != nil {
				return nil, rerr
			}
			var record *state.UnitState
			if us, found := records.Of(ref.Key); found {
				record = &us
				info.Stale = us.SourceStale(state.ReadSource(b, model.LocaleID(sourceLang)))
				if !info.Stale {
					info.ReviewState = us.Decision.ReviewState
					info.Note, _ = us.Decision.Said()
					info.By = us.Decision.By
				}
			}
			if opts.WithContext {
				cmd := NewEnvCommand(ctx, "review")
				AddProjectFlag(cmd)
				AddResourceFlags(cmd)
				if ferr := cmd.Flags().Set(projectFlagName, projectPath); ferr != nil {
					return nil, fmt.Errorf("bind project: %w", ferr)
				}
				info.Context = a.AssembleReviewContext(ctx, ReviewContextRequest{
					Cmd:        cmd,
					Root:       root,
					SourcePath: u.SourcePath,
					Collection: u.Collection,
					Locale:     sourceLang,
					SourceLang: sourceLang,
					Blocks:     blocks,
					Key:        ref.Key,
					Window:     opts.Window,
					Memory:     a.ReviewMemory(ctx, root),
					Unit:       record,
				})
				if info.Context != nil {
					info.Context.Provenance.Stale = info.Stale
				}
			}
			return info, nil
		}
	}
	return nil, fmt.Errorf("source block %q (%s) not found in %s", ref.Key, sourceLang, ref.File)
}

// approveSourceUnit records a person's approval of one source unit, bound to
// the wording in front of the approver: the record carries that wording's
// hash, so an edit to the source drops the approval rather than letting it
// outlive the sentence it blessed. It is how the change service applies a
// decide establish on a document's own edition (changeAssets.applyDecision).
// wording, when set, is the source wording the approval is about, as its
// caller holds it: its text and its revision, such as the content a change set
// landed under the commit lock. The approval binds to it rather than to what
// the file says when it is read here. Nil reads it from the file.
//
// It returns whether anything changed: an approval already recorded for this
// exact wording is not rewritten.
func (a *App) approveSourceUnit(ctx context.Context, projectPath, sourceLang string, ref SourceUnitRef, wording *sourceWording) (bool, error) {
	a.InitRegistries()
	ctx = ctxOrBackground(ctx)

	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return false, fmt.Errorf("load project: %w", err)
	}
	root := filepath.Dir(projectPath)
	a.SourceLang = ResolveSourceLocale(sourceLang, proj.Defaults.SourceLanguage)

	units, err := a.UnitsFromProject(proj, root, "")
	if err != nil {
		return false, fmt.Errorf("resolve content: %w", err)
	}

	seen := map[string]bool{}
	for _, u := range units {
		if seen[u.SourcePath] || relativeToRoot(root, u.SourcePath) != ref.File {
			continue
		}
		seen[u.SourcePath] = true

		blocks, berr := a.readSource(ctx, u)
		if berr != nil {
			return false, NoReaderError(berr, ref.File, u.SourceFormat, a.discoveredPlugins()...)
		}
		for _, b := range blocks {
			if !b.Translatable || blockKey(b) != ref.Key {
				continue
			}
			w := sourceWording{text: b.SourceText(), rev: model.EditionRevision(b, model.EditionKey{})}
			empty := !model.RunsHaveContent(b.SourceRuns())
			if wording != nil {
				w, empty = *wording, strings.TrimSpace(wording.text) == ""
			}
			if empty {
				return false, fmt.Errorf("source block %s is empty, so there is nothing to approve", ref.Key)
			}
			scope := a.documentIndexOrEmpty(ctx, root).Scope(root, u.SourcePath)
			st, serr := a.OpenProjectState(ctx, root)
			if serr != nil {
				return false, serr
			}
			records, rerr := sourceRecords(ctx, st, scope, blocks, a.SourceLang)
			if rerr != nil {
				return false, rerr
			}
			if rerr := records.refile(ctx, st, ref.File, scope, sourceVariant(a.SourceLang)); rerr != nil {
				return false, rerr
			}
			return a.recordSourceApproval(ctx, st, scope, blockKey(b), w, a.SourceLang)
		}
	}
	return false, fmt.Errorf("source block %q not found in %s", ref.Key, ref.File)
}

// sourceWording is the source an approval is about: its text and its
// revision (model.EditionRevision of the edition the block was read in).
type sourceWording struct {
	text, rev string
}

// recordSourceApproval writes the approval to the project state store, keyed by
// (document, unit, source locale) and bound to the source wording's revision
// and its hash.
func (a *App) recordSourceApproval(ctx context.Context, st *state.WorkStore, scope, unit string, wording sourceWording, sourceLang string) (bool, error) {
	k := state.Key{Scope: scope, Unit: unit, Variant: sourceVariant(sourceLang)}
	basis := state.SourceHash(wording.text)

	prev, hadPrev, err := st.Held(ctx, k)
	if err != nil {
		return false, err
	}
	if hadPrev && prev.SourceStatus == model.SourceStatusEstablished && prev.ContentHash == basis && prev.Basis == wording.rev {
		return false, nil // already approved, for this exact wording
	}
	now := nowRFC3339()
	next := state.UnitState{
		Unit:         unit,
		Variant:      sourceVariant(sourceLang),
		SourceStatus: model.SourceStatusEstablished,
		ContentHash:  basis,
		Basis:        wording.rev,
		Decision:     state.Decision{ReviewState: "approved", At: now},
		Updated:      now,
		Scope:        scope,
	}
	if hadPrev {
		// A source record and a target record never share a key, so anything
		// already here is a previous source decision: keep its advisory fields
		// and replace only the decision.
		next.Origin = prev.Origin
		next.Status = prev.Status
		next.TargetHash = prev.TargetHash
		next.AIReview = prev.AIReview
		next.ContextHash = prev.ContextHash
	}
	if err := st.Put(ctx, next); err != nil {
		return false, err
	}
	return true, nil
}
