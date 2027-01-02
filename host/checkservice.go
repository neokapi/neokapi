package host

import (
	"context"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/firstseen"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/tool"
	coretools "github.com/neokapi/neokapi/core/tools"
)

// This file is the exported, cobra-free surface of the bilingual check
// pipeline (read → pair → run → collect), the same primitives `kapi check`
// and `kapi check --ship` are built from, callable by an embedding surface (the
// Kapi Desktop) so it cannot drift into a parallel reimplementation.

// ReadBlocksForCheck reads a file's translatable blocks through its format
// reader, with formatName overriding detection (empty = detect by extension),
// formatConfig configuring that reader (nil = reader defaults) and sourceLang as
// the source locale. It is the check pipeline's read leg: when the project
// document cache is open (WithDocumentCache), unchanged files replay from the
// cache instead of re-parsing, exactly like the CLI's verify/status path.
//
// A gate must read a file the way the loop does, so both halves of the recipe's
// binding travel here: the format the item declares, and the config
// project.ProjectContext.FormatConfigFor merges for it. Reading under the
// extension's default format, or under reader defaults, judges content the
// project does not declare as content.
func (a *App) ReadBlocksForCheck(ctx context.Context, path, formatName string, formatConfig map[string]any, sourceLang string) ([]*model.Block, error) {
	ctx = ctxOrBackground(ctx)
	return a.readBlocksAs(ctx, a.projectRoot(), path, formatName, formatConfig, sourceLang)
}

// WithDocumentCache opens the project document cache for the project rooted
// at root, runs fn, and closes the cache again. While it is open, the check
// and coverage read paths (ReadBlocksForCheck, the verify/status internals)
// serve unchanged files from the cache. A missing project layout or an
// unopenable cache degrades to direct parsing, and fn always runs. When a cache
// is already open, fn runs against it and the outer owner keeps it.
func (a *App) WithDocumentCache(root string, fn func() error) error {
	return a.withParseCache(root, fn)
}

// OverlayTargets pairs the blocks of a translated file with the blocks of its
// source by what the two files call them (reconcile.Place), and copies each
// translation onto its source block. A source block with no partner keeps an
// empty target, so the checks flag it as untranslated.
func OverlayTargets(sourceBlocks, targetBlocks []*model.Block, locale model.LocaleID) {
	overlay(sourceBlocks, targetBlocks, reconcile.Place(namesOf(sourceBlocks, ""), namesOf(targetBlocks, locale), true), locale, false)
}

// overlay copies the translation each target block holds onto the source block
// it pairs with. beside reports that the file holds each translation beside its
// source text (targetHeld).
func overlay(sourceBlocks, targetBlocks []*model.Block, paired []int, locale model.LocaleID, beside bool) {
	for t, i := range paired {
		if i != reconcile.Lost {
			carryTarget(sourceBlocks[i], targetBlocks[t], locale, beside)
		}
	}
}

// namesOf is what the reader calls blocks, in a file in locale.
func namesOf(blocks []*model.Block, locale model.LocaleID) reconcile.Named {
	n := reconcile.Named{Keys: make([]string, len(blocks)), Addresses: make([]string, len(blocks)), Locale: locale}
	for i, b := range blocks {
		n.Keys[i], n.Addresses[i] = blockKey(b), convergence.BlockAddress(b)
	}
	return n
}

// TranslatedFile names the translated file of a document of a project.
type TranslatedFile struct {
	// Root is the project's root, empty for files outside a project.
	Root string
	// Source and Path are the document and its translated file.
	Source, Path string
	// Format is the format Path is read in, empty to detect it.
	Format string
	Locale model.LocaleID
}

// Overlaid says how a translated file stands beside its source.
type Overlaid struct {
	// Guessed holds the source blocks whose translation was chosen by its place
	// alone, in a part of the document where the two files hold different
	// numbers of texts. Such a translation is shown, and nothing learns it.
	Guessed map[*model.Block]bool
	// Outdated reports that the source lost a text the file still translates,
	// or has its texts in another order. A run writes the file again.
	Outdated bool
	// Withheld holds the source blocks whose translation is in the workspace
	// home and not in the file yet (joinWorkspace).
	Withheld map[*model.Block]bool
	// InFile holds the translation that the file has of a block in Withheld. A
	// block that the file has no translation of is left out.
	InFile map[*model.Block]model.Edition
}

// OverlayRecordedTargets is OverlayTargets for the translated file of a
// document of a project. Where a ship gate withholds a translation that the file
// lacks or has outdated, the block gets the one that the workspace home keeps
// (joinWorkspace). It fails when the workspace home or the records of the project
// cannot be read.
//
// In most formats a text is named by its place, so a paragraph added to the
// source moves the names of the ones below it. There a text pairs with the
// translation that was made from it, which the file holds or the project recorded
// (state.PairTranslations). A file without such a record, such as one translated
// by hand, pairs as in OverlayTargets.
//
// A file with a key for each text, such as a JSON catalog, pairs by key. The items
// of a list in it pair as the texts of other formats do.
func (a *App) OverlayRecordedTargets(ctx context.Context, tf TranslatedFile, sourceBlocks, targetBlocks []*model.Block) (Overlaid, error) {
	over := a.overlayRecorded(ctx, tf, model.LocaleID(a.SourceLocale()), sourceBlocks, targetBlocks)
	var err error
	if over.Withheld, over.InFile, err = a.joinWorkspace(ctx, tf, sourceBlocks); err != nil {
		return over, err
	}
	for b := range over.Withheld {
		delete(over.Guessed, b)
	}
	return over, nil
}

// overlayRecorded is OverlayRecordedTargets for a document in language source,
// with the translations of the file alone.
func (a *App) overlayRecorded(ctx context.Context, tf TranslatedFile, source model.LocaleID, sourceBlocks, targetBlocks []*model.Block) Overlaid {
	paired, _ := a.pairRecorded(ctx, tf, source, sourceBlocks, targetBlocks, nil)
	overlay(sourceBlocks, targetBlocks, paired.At, tf.Locale, a.holdsTranslations(a.formatOf(tf)))
	over := Overlaid{Outdated: paired.Outdated, Guessed: map[*model.Block]bool{}}
	for t, i := range paired.At {
		if i != reconcile.Lost && paired.Guess[t] {
			over.Guessed[sourceBlocks[i]] = true
		}
	}
	return over
}

// pairRecorded pairs the blocks of a translated file with those of its source,
// which is in language source, as OverlayRecordedTargets describes. Every
// surface that reads or writes a translated file of a project pairs it here.
// keyed reports that the format names each text by a key of the file. made lists
// what the caller knows beside the project's record (ChangeServiceOptions.Made),
// and is nil where it knows nothing.
func (a *App) pairRecorded(ctx context.Context, tf TranslatedFile, source model.LocaleID, sourceBlocks, targetBlocks []*model.Block, made func() []state.UnitState) (paired state.Paired, keyed bool) {
	names, fileNames := namesOf(sourceBlocks, source), namesOf(targetBlocks, tf.Locale)
	format := a.formatOf(tf)
	file := state.Translated{
		Units: fileNames.Keys, Keyed: a.FormatReg != nil && a.FormatReg.NamesBlocksByKey(format),
		Revision: func(i int) string {
			return model.RunsRevision(model.Variant(tf.Locale), targetHeld(targetBlocks[i], tf.Locale, a.holdsTranslations(format)))
		},
	}
	file.Paired = reconcile.Place(names, fileNames, !file.Keyed)
	if a.holdsTranslations(format) ||
		slices.ContainsFunc(targetBlocks, func(b *model.Block) bool { return len(b.TargetRuns(tf.Locale)) > 0 }) {
		// A bilingual file, such as kapi's own .kbf.json, holds each translation
		// beside its source.
		file.Source = func(i int) state.Reading { return state.ReadSource(targetBlocks[i], source) }
	}
	doc := state.Document{
		Units: names.Keys,
		Read:  func(i int) state.Reading { return state.ReadSource(sourceBlocks[i], source) },
	}
	records := a.madeTranslations(ctx, tf.Root, tf.Source, tf.Locale)
	if made != nil {
		recorded := records.Latest
		records.Latest = func() []state.UnitState {
			known := made()
			for _, b := range sourceBlocks {
				// A text that had no translation yet stands in the file as it is
				// in the document.
				known = append(known, state.UnitState{Basis: state.ReadSource(b, source).Basis, TargetHash: state.TargetHash(b.SourceText())})
			}
			return append(recorded(), state.MadeHere(known, doc, file, func(i int) string {
				return state.TargetHash(model.RunsText(targetHeld(targetBlocks[i], tf.Locale, a.holdsTranslations(format))))
			})...)
		}
	}
	return state.PairTranslations(records, doc, file), file.Keyed
}

// editionPairs pairs the file of an edition with its document for the change
// service (filehome.EditionFile.Pairs). sameFormat reports that the file is in
// the format of the document, which writes it again where it has to.
//
// A file whose keys count nothing is never written again for a change: a key it
// lacks is added to it, and the rest of it is a person's.
//
// made is what the caller knows of the translations beside the project's record,
// and nil where it knows nothing (ChangeServiceOptions.Made).
func (a *App) editionPairs(tf TranslatedFile, source model.LocaleID, sameFormat bool, made func() []state.UnitState) func(context.Context, []*model.Block, []*model.Block) filehome.Pairs {
	return func(ctx context.Context, doc, file []*model.Block) filehome.Pairs {
		paired, keyed := a.pairRecorded(ctx, tf, source, doc, file, made)
		counted := func(b *model.Block) bool { return !keyed || reconcile.InList(blockKey(b)) }
		return filehome.Pairs{At: paired.At, Guess: paired.Guess,
			Rebuild: sameFormat && !slices.Contains(paired.Guess, true) && (slices.ContainsFunc(doc, counted) || slices.ContainsFunc(file, counted))}
	}
}

// formatOf is the format a translated file is read in, empty where none is
// found.
func (a *App) formatOf(file TranslatedFile) registry.FormatID {
	if file.Format != "" || a.FormatReg == nil {
		return registry.FormatID(file.Format)
	}
	detected, err := a.detectReadFormat(file.Root, file.Path)
	if err != nil {
		return ""
	}
	return detected
}

// madeTranslations is what the project recorded about the translations of the
// document at sourcePath into locale: the source and the translation of every
// decision, and of each change in the block history. Reading it creates no
// store.
func (a *App) madeTranslations(ctx context.Context, root, sourcePath string, locale model.LocaleID) state.Records {
	nothing := func() []state.UnitState { return nil }
	if root == "" {
		return state.Records{Latest: nothing, Earlier: nothing}
	}
	db := a.existingProjectDB(ctx, root)
	if db == nil {
		return state.Records{Latest: nothing, Earlier: nothing}
	}
	work, rel := db.Work(), DecisionScope(root, sourcePath)
	scope := reconcile.DocumentKeyFor(rel)
	if work != nil {
		if key, found, err := work.DocumentKey(ctx, rel); err == nil && found && key != "" {
			scope = key
		}
	}
	// A store that cannot be read says nothing of the file.
	edition := editionText(model.EditionKey{Locale: locale}.Canonical())
	return state.Records{
		Latest: func() (out []state.UnitState) {
			if work != nil {
				out, _ = work.Pairings(ctx, scope, model.Variant(locale))
			}
			if hist := db.History(); hist != nil {
				written, _ := hist.Translations(ctx, scope, edition)
				for _, t := range written {
					out = append(out, state.UnitState{Unit: t.Block, Basis: t.Basis, ContentHash: t.ContentHash, Revision: t.Revision})
				}
			}
			if first := db.FirstSeen(); first != nil {
				pairs, _ := first.Pairs(ctx, firstseen.Key{Doc: scope, Edition: edition})
				for _, p := range pairs {
					out = append(out, state.UnitState{Unit: p.Block, ContentHash: p.Source, Revision: p.Translation})
				}
			}
			return out
		},
		Earlier: func() (out []state.UnitState) {
			if hist := db.History(); hist != nil {
				made, _ := hist.Made(ctx, scope, edition)
				for _, r := range made {
					out = append(out, state.UnitState{Unit: r.Block, Basis: r.Basis, ContentHash: r.ContentHash, Revision: r.After})
				}
			}
			return out
		},
	}
}

// targetHeld is the translation a block of a translated file holds.
//
// The target runs of the block come first. The text of a file such as
// fr-FR.json is the translation itself, so there the block's own runs or text
// answer.
//
// In a format that keeps a translation beside its source text (beside), as PO,
// XLIFF and a string catalog do, the block's own text is the original. An entry
// with no translation there is not translated, so nothing answers.
func targetHeld(tb *model.Block, locale model.LocaleID, beside bool) []model.Run {
	if tr := tb.TargetRuns(locale); len(tr) > 0 || beside {
		return tr
	}
	if runs := tb.SourceRuns(); len(runs) > 0 {
		return runs
	}
	return []model.Run{{Text: &model.TextRun{Text: tb.SourceText()}}}
}

// carryTarget gives the source block the translation the target block holds,
// as the target locale, so checkers can compare inline codes structurally.
//
// It carries how the target was produced, not only what it says. A reader that
// restores provenance loses it again here otherwise, because setting the runs
// builds a fresh Target: every caller downstream, the record absorber most of
// all, then reads an answer with no governing context recorded, which is the
// same thing it reads for an answer produced under no governance.
func carryTarget(sb, tb *model.Block, locale model.LocaleID, beside bool) {
	held := targetHeld(tb, locale, beside)
	if len(held) == 0 {
		return
	}
	sb.SetTargetRuns(locale, held)
	if t, ok := tb.TargetEdition(locale); ok {
		if st, ok := sb.TargetEdition(locale); ok {
			status := model.TargetStatus(st.Status)
			if t.Status != "" {
				status = model.TargetStatus(t.Status)
			}
			sb.StampTargetProvenance(locale, status, t.Origin)
		}
	}
}

// BlockProcessor is the minimal interface a check tool satisfies to run over
// a single block via RunCheckTool (the Process leg of tool.Tool).
type BlockProcessor interface {
	Process(context.Context, <-chan *model.Part, chan<- *model.Part) error
}

// RunCheckTool runs an annotate-only block tool (qa / term-check / brand
// vocabulary / placeholder / do-not-translate) over a single block in place.
// The tool records its findings on the block's annotations or properties;
// read them with FindingsFromBlock or the tool's own property keys.
//
// The tool's error is RETURNED, and every caller must act on it. A checker that
// could not run is NOT a checker that passed: the block carries no annotation
// either way, so a dropped error is indistinguishable from a clean result, and
// via computeLoopCheckExclusions that silently readmits a unit that fails a bound
// check into the shippable set. Checkers are not all local and deterministic
// (the voice checker dials the kapi-check plugin over gRPC), so this fires in
// practice, not only in theory.
func RunCheckTool(ctx context.Context, t BlockProcessor, b *model.Block) error {
	if err := runBlockTool(ctx, t, b); err != nil {
		return fmt.Errorf("check %q: %w", blockKey(b), err)
	}
	return nil
}

// runBlockTool runs t over the one block b. Some tools process parts with the
// framework's own dispatch loop: a bare *tool.BaseTool, or a tool that embeds
// one and keeps its Process. Such a tool is applied to the block directly,
// through the dispatch Process runs for each part, so a check of many blocks
// starts no goroutine and passes nothing through a channel. Any other tool
// runs through its Process over a one-part stream.
func runBlockTool(ctx context.Context, t BlockProcessor, b *model.Block) error {
	var base *tool.BaseTool
	switch bt := t.(type) {
	case *tool.BaseTool:
		base = bt
	case *coretools.VoiceVocabCheckTool:
		base = &bt.BaseTool
	}
	if base != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := base.ApplyContext(ctx, &model.Part{Type: model.PartBlock, Resource: b})
		return err
	}
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)
	in <- &model.Part{Type: model.PartBlock, Resource: b}
	close(in)
	errc := make(chan error, 1)
	go func() {
		defer close(out)
		errc <- t.Process(ctx, in, out)
	}()
	for range out { //nolint:revive // drain
	}
	return <-errc
}

// FindingsFromBlock reads the unified check annotation off a block. With
// clear, the annotation is removed after reading, so the same block can be
// run through a second checker without re-collecting the first checker's
// findings.
func FindingsFromBlock(b *model.Block, clear bool) []check.Finding {
	ann, ok := model.AnnoAs[*check.FindingsAnnotation](b, check.AnnotationKey)
	if !ok {
		return nil
	}
	if clear {
		b.DelAnno(check.AnnotationKey)
	}
	return ann.Findings
}
