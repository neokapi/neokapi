package host

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/state"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/core/workhome"
	"github.com/neokapi/neokapi/host/output"
)

// The record of an applied edit.
//
// The change service hands every change set it applied to a recorder
// (change.Recorder) once the homes committed. This one records it in the
// workspace's log as one content.edit operation per document
// (projector.RecordEdit), which the projector writes into the block history:
// who changed which edition, from which revision to which, through which
// surface, under which governance.

// What a record keeps depends on who made the change. A person's or an
// agent's edit keeps the runs around each change and the change set as sent,
// which review and "who wrote this" read back. A tool's edit, which a flow
// makes by the thousand, keeps the revisions and hashes only: the file holds
// the text. A write to the workspace home is recorded by the commit that
// keeps it (core/workhome), and the recorder records the rest of the change
// set.

// Redaction. A record travels to every context backend the project syncs
// with (the redaction and clearance AD), so it keeps no withheld value. Its runs and note are redacted
// under the policy that governs the document's file (RedactionFor). The
// change set as sent is left out under any policy, because no rule reaches its
// free text. Under a policy that detects entities the record keeps no runs and
// no note, since its runs carry no entity annotations.

// homeWorkspace is the home whose text the log holds (change.DocResult.Home).
const homeWorkspace = workhome.Name

// EditRecorder returns the recorder for the project rooted at root. It
// records through the project's projector, so an edit reaches the same log
// and the same context store as the project's decisions, and it applies the
// redaction policy the project's recipe declares.
func (a *App) EditRecorder(ctx context.Context, root string) (change.Recorder, error) {
	p, err := a.Projector(ctx, root)
	if err != nil {
		return nil, err
	}
	r := &editRecorder{app: a, root: root, p: p}
	layout := project.LayoutAt(root)
	proj, err := project.Load(layout.RecipePath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		// A policy that cannot be read is not one to assume away: the record
		// would carry whatever the edit held.
		return nil, fmt.Errorf("record edits: read the redaction policy: %w", err)
	default:
		if r.redaction, err = newRecordRedaction(a, proj, layout); err != nil {
			return nil, fmt.Errorf("record edits: %w", err)
		}
	}
	return r, nil
}

type editRecorder struct {
	app       *App
	root      string
	p         *projector.Projector
	redaction *recordRedaction
}

var _ change.Recorder = (*editRecorder)(nil)

// Record records rec, one operation per document it changed, in the order the
// record lists them and in one write to the log, and returns the id of the
// first. The others name the same change set.
func (r *editRecorder) Record(ctx context.Context, rec change.Record) (string, error) {
	keepRuns := rec.Actor.Kind == change.ActorPerson || rec.Actor.Kind == change.ActorAgent
	var setJSON []byte
	if keepRuns && rec.Set != nil && r.redaction == nil {
		var err error
		if setJSON, err = json.Marshal(rec.Set); err != nil {
			return "", fmt.Errorf("record edit: encode the change set: %w", err)
		}
	}
	note := ""
	if rec.Set != nil {
		note = rec.Set.Note
	}

	stated, statesBases := ctx.Value(statedBasesKey{}).(map[basisAt]bool)
	asked, _ := ctx.Value(askedForKey{}).(map[basisAt]bool)
	makers, _ := ctx.Value(statedOriginsKey{}).(map[basisAt]model.Origin)

	var order []string
	results := map[string]change.DocResult{}
	byDoc := map[string][]change.Transition{}
	kept := map[string]bool{}
	for _, d := range rec.Docs {
		if d.Home == homeWorkspace {
			// The workspace home recorded its change when it committed it.
			kept[d.Doc] = true
			continue
		}
		if _, seen := results[d.Doc]; !seen {
			order = append(order, d.Doc)
		}
		results[d.Doc] = d
	}
	for _, t := range rec.Transitions {
		if _, listed := results[t.Ref.Doc]; !listed {
			if kept[t.Ref.Doc] {
				continue
			}
			if _, seen := byDoc[t.Ref.Doc]; !seen {
				order = append(order, t.Ref.Doc)
			}
		}
		byDoc[t.Ref.Doc] = append(byDoc[t.Ref.Doc], t)
	}

	var edits []projector.Edit
	var written []writtenUnit
	replaced := map[writtenUnit]output.ReplacedTranslation{}
	writes := r.app.newLoopWrites(ctx, r.root)
	for _, doc := range order {
		transitions := byDoc[doc]
		if len(transitions) == 0 {
			continue
		}
		res := results[doc]
		e := projector.Edit{
			Doc:         r.editDoc(ctx, doc),
			Home:        res.Home,
			Actor:       rec.Actor,
			Origin:      projector.Origin{By: rec.Origin},
			Fingerprint: rec.Fingerprint,
			Note:        note,
			DocBefore:   res.Before,
			Overridden:  overriddenIn(doc, rec.Overridden),
			SetJSON:     setJSON,
		}
		if res.After != nil {
			e.DocAfter = *res.After
		}
		keep := keptRuns{before: keepRuns, after: keepRuns}
		before := &textsBefore{r: r, ctx: ctx, doc: doc, set: transitions}
		for _, t := range transitions {
			if t.Basis == "" && rec.Origin != history.OriginObserved && editsInside(t) {
				t.Basis = before.basis(e.Doc.Key, t, writes)
			} else if statesBases && !stated[basisAt{t.Ref.Block, t.Ref.EditionText()}] {
				// The writer named the basis of every edition whose source it
				// knows (WithStatedBases). The service's basis for any other,
				// the source the checkout holds now, would claim it current.
				t.Basis = ""
			}
			if !keepRuns && rec.Origin != history.OriginObserved {
				t.Governing = "" // a tool stamps the context it wrote under
			}
			recorded := editTransition(t, keep)
			if made, ok := makers[basisAt{t.Ref.Block, t.Ref.EditionText()}]; ok && writesTranslation(t) {
				recorded.Producer = copiedProducer(recorded.Producer, made)
			}
			e.Transitions = append(e.Transitions, recorded)
			if writesTranslation(t) && !leavesOriginal(rec.Origin, t) && r.translates(doc, t.Block) {
				written = append(written, unitOf(t.Ref))
				if rec.Actor.Kind == change.ActorTool && rec.Origin != history.OriginPull &&
					!asked[basisAt{t.Ref.Block, t.Ref.EditionText()}] && replacesEdit(writes, e.Doc.Key, t) {
					replaced[unitOf(t.Ref)] = replacedTranslation(t)
				}
			}
		}
		edits = append(edits, e)
	}
	// The files are committed by the time the service records them, so the
	// run's tally counts them whether or not the record below succeeds. An
	// observed record describes a change made outside kapi.
	if rec.Origin != history.OriginObserved {
		r.app.writeTally.add(written...)
		r.app.writeTally.replace(replaced)
	}
	if len(edits) == 0 {
		return "", nil
	}
	if err := r.redaction.apply(ctx, edits); err != nil {
		return "", fmt.Errorf("record edit: redact: %w", err)
	}
	ids, err := r.p.RecordEdits(ctx, edits)
	if err != nil {
		return "", fmt.Errorf("record edit: %w", err)
	}
	// An edit made outside kapi says what a read paired by place, which is a guess
	// where texts are equal.
	if rec.Origin != history.OriginObserved {
		for _, e := range edits {
			if err := r.noteEqualTexts(ctx, e.Doc.Key, e.Doc.Path, byDoc[cmp.Or(e.Doc.Path, e.Doc.Key)]); err != nil {
				return "", fmt.Errorf("record edit: %w", err)
			}
		}
	}
	return ids[0], nil
}

// noteEqualTexts notes the equal texts of a document again
// (state.WorkStore.NoteEqualTexts) once set wrote a translation of one of them. A
// verdict on such a text is then not looked for on the translation it had before.
// The records are filed first, by what each text held before the writes, because the
// texts can have taken other names since they were noted.
func (r *editRecorder) noteEqualTexts(ctx context.Context, scope, path string, set []change.Transition) error {
	before := map[model.LocaleID]map[string]state.Reading{}
	for _, t := range set {
		if t.Role != change.RoleDerived || t.Block == nil || t.AfterRev == t.BeforeRev {
			continue
		}
		edition := t.Block.EditionKeyOf(t.Ref.Edition)
		if edition.Canonical() != model.Variant(edition.Locale).Canonical() {
			continue
		}
		if before[edition.Locale] == nil {
			before[edition.Locale] = map[string]state.Reading{}
		}
		before[edition.Locale][t.Ref.Block] = readingBefore(t, r.app.SourceLocale())
	}
	if len(before) == 0 {
		return nil
	}
	st, err := r.app.OpenProjectState(ctx, r.root)
	if err != nil {
		return err
	}
	for locale, was := range before {
		variant := model.Variant(locale)
		noted, err := st.EqualTexts(ctx, scope, variant)
		if err != nil {
			return err
		}
		if !writesEqualText(noted, was) {
			continue
		}
		blocks, ok, _ := r.app.translatedBlocks(ctx, r.root, project.LayoutAt(r.root).RecipePath, path, variant)
		if !ok {
			continue
		}
		loop, source := r.app.newLoopWrites(ctx, r.root), model.LocaleID(r.app.SourceLocale())
		records, err := documentRecords(ctx, st, scope, variant, blocks, r.app.readingWith(locale, was), loop.before(scope, string(locale)))
		if err != nil {
			return err
		}
		if err := records.refile(ctx, st, path, scope, variant); err != nil {
			return err
		}
		if err := st.NoteEqualTexts(ctx, scope, variant, blocksDocument(blocks, func(b *model.Block) state.Reading { return state.ReadTarget(b, locale, source) })); err != nil {
			return err
		}
	}
	return nil
}

// writesEqualText reports whether one of the texts written, each as it was before, has
// the words of the equal texts among noted. The others stand beside those.
func writesEqualText(noted []state.UnitState, written map[string]state.Reading) bool {
	return slices.ContainsFunc(noted, func(n state.UnitState) bool {
		if n.Revision == "" {
			return false
		}
		for _, read := range written {
			if read.HoldsBasis(n.Basis) {
				return true
			}
		}
		return false
	})
}

// translates reports whether b, in the document doc, is a text to translate. A
// block with an empty original, or one the context files keep as written, is
// copied into the target file, which is not a translation either.
func (r *editRecorder) translates(doc string, b *model.Block) bool {
	if b == nil {
		return true
	}
	if !b.AsksForTranslation() {
		return false
	}
	k := r.app.keptProject(r.root)
	return k == nil || k.translates(doc, b)
}

// writesTranslation reports whether t wrote a translation with content its
// file did not hold: a derived edition the change created or changed. A
// removed edition and a record of a translation the file already held are
// not writes of one.
func writesTranslation(t change.Transition) bool {
	if t.Block != nil && !t.Block.Translatable {
		// A block with nothing to translate (a code block) is written into
		// the target file as it is; that is not a translation.
		return false
	}
	return t.Role == change.RoleDerived && t.AfterRev != model.AbsentRevision && t.AfterRev != t.BeforeRev
}

// leavesOriginal reports whether a flow wrote the original text into the file of
// a translation, which it does for a block it has no translation for. No step of
// the flow left a stamp on such a text (unmadeByFlow).
func leavesOriginal(origin string, t change.Transition) bool {
	if t.Block == nil || !flowWrote(origin) {
		return false
	}
	ed, ok := t.Block.Edition(t.Ref.Edition)
	return ok && ed.Origin == (model.Origin{}) && coretools.TargetKeepsSource(t.Block.SourceRuns(), ed.Runs)
}

// replacesEdit reports whether t, a write of a run or of a merge from the
// project store, replaced a translation that no run made: one with an edit on
// record, or one with nothing on record. A translation that has the words of an
// edit replaces none, and neither does one written over the original text.
func replacesEdit(writes *loopWrites, doc string, t change.Transition) bool {
	if t.Block == nil || t.BeforeRev == "" || t.BeforeRev == model.AbsentRevision {
		return false
	}
	key := t.Block.EditionKeyOf(t.Ref.Edition)
	if t.BeforeRev == model.RunsRevision(key, t.Block.SourceRuns()) {
		return false
	}
	edition := editionText(key)
	edited, recorded := writes.edited(doc, edition, t.Ref.Block, t.BeforeRev)
	if recorded && !edited {
		return false
	}
	again, _ := writes.edited(doc, edition, t.Ref.Block, t.AfterRev)
	return !again
}

// editsInside reports whether t changed part of a translation: its words, a
// format or a code, by operations that name no source. The translation is
// still made from the source it was made from. set_content is written from the
// source in front of its writer, and names it.
func editsInside(t change.Transition) bool {
	return t.Role == change.RoleDerived && len(t.Ops) > 0 && !slices.Contains(t.Ops, change.KindSetContent) &&
		t.BeforeRev != model.AbsentRevision && t.AfterRev != model.AbsentRevision
}

// textsBefore is a document as it was before the transitions of a change set,
// which its file already holds.
type textsBefore struct {
	r       *editRecorder
	ctx     context.Context
	doc     string
	set     []change.Transition
	edition map[string]*heldTexts
}

// readingBefore is what the edition t changed held before it.
func readingBefore(t change.Transition, source string) state.Reading {
	read := state.ReadSource(t.Block, model.LocaleID(source))
	read.Revision = t.BeforeRev
	return read
}

// in lists the texts with their translations into edition, read once.
func (b *textsBefore) in(edition model.EditionKey) *heldTexts {
	key := editionText(edition)
	if held, read := b.edition[key]; read {
		return held
	}
	changed := map[string]state.Reading{}
	for _, t := range b.set {
		if t.Block != nil && editionText(t.Block.EditionKeyOf(t.Ref.Edition)) == key {
			changed[t.Ref.Block] = readingBefore(t, b.r.app.SourceLocale())
		}
	}
	held := b.r.app.documentTexts(b.ctx, b.r.root, b.doc, edition, changed)
	if b.edition == nil {
		b.edition = map[string]*heldTexts{}
	}
	b.edition[key] = held
	return held
}

// basis is the source the edition t changed was made from, as the write that
// left it so names it. Empty when none does.
func (b *textsBefore) basis(doc string, t change.Transition, writes *loopWrites) string {
	if t.Block == nil {
		return ""
	}
	edition := t.Block.EditionKeyOf(t.Ref.Edition)
	row, ok := writes.wroteIn(doc, t.Ref.Block, editionText(edition), readingBefore(t, b.r.app.SourceLocale()), func() *heldTexts { return b.in(edition) })
	if !ok || row.After != t.BeforeRev {
		return ""
	}
	return row.Basis
}

// writtenUnit is the identity a write tally counts a translation by: the
// document, the block and the edition (its target language and variant). It
// is a struct, so two units never share a key whatever their names hold.
type writtenUnit struct {
	doc, block, edition string
	locale              model.LocaleID
}

func unitOf(ref change.Ref) writtenUnit {
	return writtenUnit{doc: ref.Doc, block: ref.Block, edition: ref.EditionText(), locale: ref.Edition.Locale}
}

// unitWriteTally counts, for one run, the translation units it wrote to a
// home other than the workspace home: a file. A unit written twice in a run
// (two passes rewriting it) counts once. A nil tally counts nothing, so a run
// that does not ask for the count pays nothing for it.
type unitWriteTally struct {
	mu    sync.Mutex
	units map[writtenUnit]struct{}
	// replaced has the units whose earlier translation no run made
	// (replacesEdit).
	replaced map[writtenUnit]output.ReplacedTranslation
}

func (t *unitWriteTally) add(units ...writtenUnit) {
	if t == nil || len(units) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.units == nil {
		t.units = map[writtenUnit]struct{}{}
	}
	for _, u := range units {
		t.units[u] = struct{}{}
	}
}

// replacedTranslation describes the translation that t replaced.
func replacedTranslation(t change.Transition) output.ReplacedTranslation {
	return output.ReplacedTranslation{File: t.Ref.Doc, Block: t.Ref.Block, Locale: t.Ref.EditionText(),
		Before: model.RunsText(t.Before), After: model.RunsText(t.After)}
}

// replace adds units whose earlier translation no run made, once each. A unit
// that the run writes twice has the translation it had before the run.
func (t *unitWriteTally) replace(units map[writtenUnit]output.ReplacedTranslation) {
	if t == nil || len(units) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.replaced == nil {
		t.replaced = map[writtenUnit]output.ReplacedTranslation{}
	}
	for u, r := range units {
		if earlier, twice := t.replaced[u]; twice {
			r.Before = earlier.Before
		}
		t.replaced[u] = r
	}
}

// replacedTranslations lists the translations that no run made and that the run
// replaced, by file, block and language.
func (t *unitWriteTally) replacedTranslations() []output.ReplacedTranslation {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.SortedFunc(maps.Values(t.replaced), func(x, y output.ReplacedTranslation) int {
		return cmp.Or(cmp.Compare(x.File, y.File), cmp.Compare(x.Block, y.Block), cmp.Compare(x.Locale, y.Locale))
	})
}

func (t *unitWriteTally) total() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.units)
}

// editionAt is one edition of a target language: the language, and the
// edition's text ("nb", or "nb;tone=formal" for a variant of it).
type editionAt struct {
	locale, edition string
}

// byEdition is the count per edition. Each edition of a language is a
// separate set of translations of the language's units, so a block written
// in two editions of one language counts once in each.
func (t *unitWriteTally) byEdition() map[editionAt]int {
	out := map[editionAt]int{}
	if t == nil {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for u := range t.units {
		out[editionAt{locale: string(u.locale), edition: u.edition}]++
	}
	return out
}

// basisAt names an edition of a block a change set's operation addresses.
type basisAt struct{ block, edition string }

// askedForKey marks the context of a change set with the translations that
// somebody asked for in place of an edit. The run's report does not count those
// as replaced edits.
type askedForKey struct{}

// statedBasesKey marks the context of a change set that states its bases.
type statedBasesKey struct{}

// WithStatedBases returns ctx for applying set, a change set whose writer
// knows the source of some of the derived editions it writes and of no other:
// kapi pull, writing a venue's translations, knows the source of those the
// venue's record says were made from the source the checkout holds. Each
// operation names that source as its basis, and the record of the set keeps
// the basis of those editions and of no other. Without it the record keeps
// the basis the service gives every derived edition an operation names none
// for, the authoritative edition the change set found.
func WithStatedBases(ctx context.Context, set change.Set) context.Context {
	stated := map[basisAt]bool{}
	for _, op := range set.Ops {
		if op.Basis != "" {
			stated[basisAt{op.At.Block, op.At.EditionText()}] = true
		}
	}
	return context.WithValue(ctx, statedBasesKey{}, stated)
}

// statedOriginsKey marks the context of a change set that states who made its
// translations.
type statedOriginsKey struct{}

// StatedOrigin is who made the translation that an operation writes at At.
type StatedOrigin struct {
	At     change.Ref
	Origin model.Origin
}

// WithStatedOrigins returns ctx for applying a change set whose writer copies
// translations that others made: kapi pull, writing a venue's. The record of
// each one keeps its maker as the producer (copiedProducer). Without it the
// record has the writer alone, and the wording of a person looks the same as the
// draft of a run.
func WithStatedOrigins(ctx context.Context, origins []StatedOrigin) context.Context {
	makers := make(map[basisAt]model.Origin, len(origins))
	for _, o := range origins {
		if o.Origin.Kind != "" || o.Origin.Tool != "" {
			makers[basisAt{o.At.Block, o.At.EditionText()}] = o.Origin
		}
	}
	return context.WithValue(ctx, statedOriginsKey{}, makers)
}

// copiedProducer is the producer on record for a copied translation: the kind,
// the engine and the tool of its maker. The governing context stays the one the
// record has without it, because the rules in force here are those of this
// project.
func copiedProducer(recorded *model.Origin, made model.Origin) *model.Origin {
	out := model.Origin{Kind: made.Kind, Engine: made.Engine, Tool: made.Tool}
	if recorded != nil {
		out.Tool = cmp.Or(out.Tool, recorded.Tool)
		out.ContextFingerprint, out.VoiceLocale = recorded.ContextFingerprint, recorded.VoiceLocale
	}
	return &out
}

// editDoc names the document a change addressed. A change addresses a
// document by its project-relative path, or by its key; a key is kept as it
// is.
func (r *editRecorder) editDoc(ctx context.Context, doc string) projector.EditDoc {
	if reconcile.IsDocumentKey(doc) {
		return projector.EditDoc{Key: doc}
	}
	return projector.EditDoc{Key: r.app.documentKey(ctx, r.root, doc), Path: doc}
}

// keptRuns says which of an edition's run sequences a record keeps.
type keptRuns struct {
	before, after bool
}

// editTransition renders one recorded transition. Its identity evidence comes
// from the block after the change where the transition carries none, so every
// record can re-attach history after a reorder.
func editTransition(t change.Transition, keep keptRuns) projector.EditTransition {
	edition := t.Ref.EditionText()
	key, contentHash, contextHash := t.Key, t.ContentHash, t.ContextHash
	if b := t.Block; b != nil {
		if text, err := b.EditionKeyOf(t.Ref.Edition).MarshalText(); err == nil && len(text) > 0 {
			edition = string(text)
		}
		if key == "" {
			key = b.Key
		}
		if contentHash == "" || contextHash == "" {
			id := model.ComputeIdentity(b)
			if contentHash == "" {
				contentHash = id.ContentHash
			}
			if contextHash == "" {
				contextHash = id.ContextHash
			}
		}
	}
	out := projector.EditTransition{
		Block: t.Ref.Block, Key: key, Edition: edition,
		Before: t.BeforeRev, After: t.AfterRev, Basis: t.Basis,
		ContentHash: contentHash, ContextHash: contextHash,
		Tool: t.Tool,
	}
	for _, k := range t.Ops {
		out.Ops = append(out.Ops, string(k))
	}
	// How a tool produced the edition, as it stamped it, and which agent wrote
	// it. The commit check says what governed a person's or an agent's wording,
	// and the read that found an edit made outside kapi says what governed the
	// text then (observedRead.govern).
	o := producerOf(t)
	if o.ContextFingerprint == "" && t.Governing != "" && writesTranslation(t) {
		o.ContextFingerprint, o.VoiceLocale = t.Governing, t.Ref.Edition.Locale
	}
	if o != (model.Origin{}) {
		out.Producer = &o
	}
	if keep.before {
		out.BeforeRuns = t.Before
	}
	if keep.after {
		out.AfterRuns = t.After
	}
	return out
}

// overriddenIn returns the overridden findings that concern one document: the
// ones placed in it, and the ones placed nowhere.
func overriddenIn(doc string, findings []change.Finding) []change.Finding {
	var out []change.Finding
	for _, f := range findings {
		if f.At == nil || f.At.Doc == doc {
			out = append(out, f)
		}
	}
	return out
}

// recordRedaction is a project's declared redaction policies as the recorder
// applies them to what a record keeps: the runs of each document under the
// policy that governs the document's file (RedactionFor).
type recordRedaction struct {
	app   *App
	proj  *project.KapiProject
	root  string
	vault string
}

// newRecordRedaction returns the redaction a record of the project rooted at
// root applies, or nil when proj declares no policy.
func newRecordRedaction(a *App, proj *project.KapiProject, layout project.Layout) (*recordRedaction, error) {
	if !RedactionDeclared(proj) {
		return nil, nil
	}
	if err := layout.PrepareVault(); err != nil {
		return nil, err
	}
	return &recordRedaction{app: a, proj: proj, root: layout.Root, vault: layout.RedactionVaultPath()}, nil
}

// policiesFor returns the policy that governs a document, named by its key
// and, where the caller knows it, its project-relative path, and whether a
// record of the document can keep runs at all. A document with no path is
// looked up in the project's document index. A document whose file is still
// unknown falls under every policy the project declares. Under one, it is
// redacted with that one. Under several, no single pass of the redact tool
// covers it, and the passes in turn would number their tokens alike and
// overwrite each other's originals in the vault, so its record keeps no runs
// and no note. A policy that detects entities keeps none either.
func (r *recordRedaction) policiesFor(ctx context.Context, key, path string) (policies []project.ResolvedRedaction, keepsRuns bool) {
	if path == "" && key != "" {
		path, _ = r.app.documentIndexOrEmpty(ctx, r.root).PathOf(key)
	}
	if path == "" {
		policies = r.proj.DeclaredRedactions()
		return policies, len(policies) <= 1 && !detectsEntities(policies)
	}
	path = filepath.ToSlash(path)
	// An archive member (container!entry) sits in the container's file.
	if i := strings.Index(path, "!"); i > 0 {
		path = path[:i]
	}
	if resolved := r.proj.RedactionForPath(path); resolved.Spec != nil {
		policies = []project.ResolvedRedaction{resolved}
	}
	return policies, !detectsEntities(policies)
}

// detectsEntities reports a policy among policies that detects entities.
func detectsEntities(policies []project.ResolvedRedaction) bool {
	return slices.ContainsFunc(policies, func(p project.ResolvedRedaction) bool {
		return slices.Contains(p.Spec.Detectors, "entities")
	})
}

// redactRuns is a set of run sequences redacted together under one policy.
// Each sequence is redacted as the source of a block of its own, named by the
// content it holds, so the originals the vault keeps under that name are
// always the ones the placeholders replaced.
type redactRuns struct {
	spec  *project.RedactionSpec
	ids   []string
	sinks []*[]model.Run
}

func (g *redactRuns) add(id string, runs *[]model.Run) {
	if len(*runs) > 0 {
		g.ids = append(g.ids, id)
		g.sinks = append(g.sinks, runs)
	}
}

// redactGroups redacts each set under its policy, in recipe order of the
// policies, and writes the result back to each sequence. A sequence belongs
// to one set only (policiesFor), so the vault never holds two passes' tokens
// for one sequence.
func (r *recordRedaction) redactGroups(ctx context.Context, groups map[string]*redactRuns) error {
	for _, declared := range r.proj.DeclaredRedactions() {
		g := groups[declared.At]
		if g == nil || len(g.ids) == 0 {
			continue
		}
		blocks := make([]*model.Block, len(g.ids))
		for i, id := range g.ids {
			b := &model.Block{ID: id, Translatable: true}
			b.SetSourceRuns(slices.Clone(*g.sinks[i]))
			blocks[i] = b
		}
		if err := RedactAtIngest(ctx, blocks, g.spec, r.root, r.vault, ""); err != nil {
			return err
		}
		for i, b := range blocks {
			src, _ := b.Edition(model.EditionKey{})
			*g.sinks[i] = src.Runs
		}
	}
	return nil
}

// apply redacts the runs and the notes of a record's edits in place, each
// edit under the policy of its document. A nil redaction leaves them as they
// are. A document whose record can keep no runs (policiesFor) is left with no
// runs and no note.
func (r *recordRedaction) apply(ctx context.Context, edits []projector.Edit) error {
	if r == nil {
		return nil
	}
	groups := map[string]*redactRuns{}
	notes := make([][]model.Run, len(edits))
	for i := range edits {
		e := &edits[i]
		policies, keepsRuns := r.policiesFor(ctx, e.Doc.Key, e.Doc.Path)
		if !keepsRuns {
			e.Note = ""
			for j := range e.Transitions {
				e.Transitions[j].BeforeRuns, e.Transitions[j].AfterRuns = nil, nil
			}
			continue
		}
		if len(policies) == 0 {
			continue
		}
		p := policies[0]
		g := groups[p.At]
		if g == nil {
			g = &redactRuns{spec: p.Spec}
			groups[p.At] = g
		}
		for j := range e.Transitions {
			t := &e.Transitions[j]
			at := "edit:" + e.Doc.Key + "#" + t.Block + "@" + t.Edition + ":"
			g.add(at+t.Before, &t.BeforeRuns)
			g.add(at+t.After, &t.AfterRuns)
		}
		if e.Note != "" {
			notes[i] = []model.Run{{Text: &model.TextRun{Text: e.Note}}}
			g.add("note:"+model.ComputeContentHash(e.Note), &notes[i])
		}
	}
	if err := r.redactGroups(ctx, groups); err != nil {
		return err
	}
	for i := range edits {
		if notes[i] != nil {
			edits[i].Note = model.RenderRunsWithData(notes[i])
		}
	}
	return nil
}

// producerOf is the origin a tool or an agent left on the derived edition a
// transition leaves, or the zero origin.
func producerOf(t change.Transition) model.Origin {
	if t.Block == nil || t.Role != change.RoleDerived || t.Ref.Edition.IsZero() {
		return model.Origin{}
	}
	ed, ok := t.Block.Edition(t.Ref.Edition)
	if !ok || ed.Origin.Kind == model.OriginHuman {
		return model.Origin{}
	}
	return ed.Origin
}
