package host

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
)

// Whose write a translation is.
//
// A text can take another name, and the block history files its translation
// under the one it had. The reader then finds the write by the translation it
// left (loopWrites.wrote). Two texts of a document can read the same in
// translation, one of them put into the file outside kapi, so that write may be
// another text's. It is a text's own when the history says that somebody still
// has the translation and no other text of the document answers to it.

// heldText is a text of a document, by the name it has now, and what a reader
// finds in it.
type heldText struct {
	unit string
	read state.Reading
}

// heldTexts lists the texts of a document by the revision of the translation
// each holds. It is nil for a document that could not be read.
type heldTexts struct {
	byRev map[string][]heldText
	// left holds, by revision, the writes that are left over for the texts whose
	// source and name say nothing (unclaimed). Each is worked out once.
	left map[string]map[string]history.Row
}

// textsIn lists the texts among blocks as read finds them.
func textsIn(blocks []*model.Block, read func(*model.Block) state.Reading) *heldTexts {
	t := &heldTexts{byRev: map[string][]heldText{}, left: map[string]map[string]history.Row{}}
	for _, b := range blocks {
		if b != nil && b.Translatable {
			r := read(b)
			t.byRev[r.Revision] = append(t.byRev[r.Revision], heldText{unit: blockKey(b), read: r})
		}
	}
	return t
}

// wroteIn is wrote for a document whose texts are known, which texts gives when
// they are needed, the one named block among them. The change it returns is one
// that left the translation under the text's own name, one that made it from the
// source the text has, or one that no other text answers to. Failing those it is
// the latest change under the text's name, whose After then names another
// translation. Only a text named by its place in the document takes another
// name. Any other text keeps its own, and a write under another name from
// another source is not its write.
func (w *loopWrites) wroteIn(doc, block, edition string, read state.Reading, texts func() *heldTexts) (history.Row, bool) {
	row, ok := w.wroteEdition(doc, block, edition, read)
	if !ok || row.After != read.Revision {
		if edit, found := w.renamedEdit(doc, block, edition, read, texts); found {
			return edit, true
		}
		return row, ok
	}
	if row.Block == block || read.HoldsBasis(row.Basis) {
		return row, ok
	}
	if held := texts(); held != nil && w.takesNames(doc, block) {
		left, known := held.left[read.Revision]
		if !known {
			left = unclaimed(holdersOf(w.touching(doc, edition, read.Revision), read.Revision), held.byRev[read.Revision])
			held.left[read.Revision] = left
		}
		if row, ok := left[block]; ok {
			return row, true
		}
	}
	return w.last(doc, block, edition)
}

// renamedEdit is the edit without a source that left the translation read holds,
// where the text had another name then. Only a text named by its place in the
// document takes another name. The record does not show whose edit it is where
// two texts have this translation, now or on record.
func (w *loopWrites) renamedEdit(doc, block, edition string, read state.Reading, texts func() *heldTexts) (history.Row, bool) {
	if w == nil || w.open() == nil || read.Revision == "" || read.Revision == model.AbsentRevision {
		return history.Row{}, false
	}
	edits := w.editsWithoutSource(doc, edition, read.Revision)
	if len(edits) == 0 || slices.ContainsFunc(edits, func(r history.Row) bool { return r.Block != edits[0].Block }) {
		return history.Row{}, false
	}
	if !w.takesNames(doc, block) {
		return history.Row{}, false
	}
	held := texts()
	return edits[0], held != nil && len(held.byRev[read.Revision]) == 1
}

// takesNames reports whether a text of a document is named by its place in it. It
// takes the name of another text once a text above it is added or removed.
func (w *loopWrites) takesNames(doc, block string) bool {
	return reconcile.InList(block) || w.namesByPlace(doc)
}

// namesByPlace reports whether the project claims a document and its format
// names the texts by their place in it.
func (w *loopWrites) namesByPlace(doc string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.placed == nil {
		w.placed = map[string]bool{}
		recipe := project.LayoutAt(w.root).RecipePath
		proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
		if err != nil {
			return false
		}
		files, _ := project.NewProjectContext(proj, recipe).ResolveContent(w.app.FormatReg)
		docs := w.app.documentIndexOrEmpty(w.ctx, w.root)
		for _, rf := range files {
			if !w.app.FormatReg.NamesBlocksByKey(registry.FormatID(rf.Format)) {
				w.placed[docs.Scope(w.root, rf.Path)] = true
			}
		}
	}
	return w.placed[doc]
}

// touching lists the changes that left the translation rev in a document or
// replaced it, oldest first. The document's history is read once.
func (w *loopWrites) touching(doc, edition, rev string) []history.Row {
	if w == nil || w.open() == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	touched, ok := w.touched[doc]
	if !ok {
		touched = map[[2]string][]history.Row{}
		// Without a history that can be read there is no write.
		rows, err := w.hist.Document(w.ctx, doc)
		w.note(err)
		for _, r := range slices.Backward(rows) {
			after, before := [2]string{r.Edition, r.After}, [2]string{r.Edition, r.Before}
			touched[after] = append(touched[after], r)
			if before != after {
				touched[before] = append(touched[before], r)
			}
		}
		w.touched[doc] = touched
	}
	return touched[[2]string{edition, rev}]
}

// edited reports whether an edit left the translation rev of a block in a
// document, and whether any change on record did. A text can have taken another
// name since, so without a change under the name block, those under any
// name are read. A read that overlaps a run can record the run's draft as wording
// found outside kapi. The draft was on record before, so that is no edit. A run
// that only came to the wording it found there did not leave it (foundByFlow).
func (w *loopWrites) edited(doc, edition, block, rev string) (edited, recorded bool) {
	left := slices.DeleteFunc(slices.Clone(w.touching(doc, edition, rev)), func(r history.Row) bool { return r.After != rev })
	if own := slices.DeleteFunc(slices.Clone(left), func(r history.Row) bool { return r.Block != block }); len(own) > 0 {
		left = own
	}
	for i, r := range left { // oldest first
		if isEdit(r) && (i == 0 || r.Actor != history.ActorExternal) {
			return true, true
		}
	}
	made := func(r history.Row) bool { return r.After == rev && !foundByFlow(r) }
	if !slices.ContainsFunc(left, made) && w.takesNames(doc, block) {
		left = w.touching(doc, edition, rev)
	}
	return false, slices.ContainsFunc(left, made)
}

// foundByFlow reports whether a run came to a translation that the file had
// already, as one does that recycles it from the content memory. Somebody else can
// have written that translation.
func foundByFlow(r history.Row) bool {
	return flowWrote(r.Origin) && r.Before == r.After
}

// changed reports whether any change to an edition of a document is on record.
func (w *loopWrites) changed(doc, edition string) bool {
	w.touching(doc, edition, "")
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for at := range w.touched[doc] {
		if at[0] == edition {
			return true
		}
	}
	return false
}

// isEdit reports whether r is an edit: by a person, by an agent, or outside
// kapi. A run, a merge and a pull write as a tool. The record of a pull has the
// maker of the translation as its producer, so one that a person or an agent
// wrote at the venue is an edit too.
func isEdit(r history.Row) bool {
	if r.Origin == history.OriginPull {
		return byWriter(r.Producer)
	}
	switch r.Actor {
	case string(change.ActorPerson), string(change.ActorAgent), history.ActorExternal:
		return true
	}
	return false
}

// holders are the writes of the texts that have one translation: the latest
// that names its source for each of them. A write that was taken is gone.
type holders struct {
	rows []history.Row
	gone []bool
	// The writes, oldest first: all of them, by the revision and by the hash of
	// the source, by the name of the text, and by its name and the revision.
	all                []int
	source, hash, name map[string][]int
	named              map[[2]string][]int
	// asked counts the writes looked at.
	asked int
}

func newHolders() *holders {
	return &holders{source: map[string][]int{}, hash: map[string][]int{}, name: map[string][]int{}, named: map[[2]string][]int{}}
}

func (h *holders) add(r history.Row) {
	i := len(h.rows)
	h.rows, h.gone, h.all = append(h.rows, r), append(h.gone, false), append(h.all, i)
	h.source[r.Basis] = append(h.source[r.Basis], i)
	h.hash[r.ContentHash] = append(h.hash[r.ContentHash], i)
	h.name[r.Block] = append(h.name[r.Block], i)
	at := [2]string{r.Block, r.Basis}
	h.named[at] = append(h.named[at], i)
}

// take removes the oldest write in list that is there. It returns the list
// after it, so no write is passed over twice.
func (h *holders) take(list []int) (rest []int, taken bool) {
	for i, at := range list {
		h.asked++
		if !h.gone[at] {
			h.gone[at] = true
			return list[i+1:], true
		}
	}
	return nil, false
}

// takeOf is take for the writes that index lists under key.
func takeOf[K string | [2]string](h *holders, index map[K][]int, key K) bool {
	rest, taken := h.take(index[key])
	index[key] = rest
	return taken
}

// holdersOf replays the changes that left the translation rev in a document or
// replaced it, oldest first.
func holdersOf(rows []history.Row, rev string) *holders {
	h := newHolders()
	for _, r := range rows {
		switch {
		case r.After != rev:
			// A read files what it finds changed under the name the text has by
			// then, which can have been another text's.
			if (r.ContentHash != "" && takeOf(h, h.hash, r.ContentHash)) || r.Origin == history.OriginObserved || takeOf(h, h.name, r.Block) {
				continue
			}
			h.all, _ = h.take(h.all)
		case !madeFromSource(r):
		case r.Before == rev:
			// The text took another name, or its source changed under it.
			_ = takeOf(h, h.named, [2]string{r.Block, r.Basis}) || takeOf(h, h.source, r.Basis) || takeOf(h, h.name, r.Block)
			h.add(r)
		default:
			h.add(r)
		}
	}
	return h
}

// unclaimed is the write among h that each of texts answers to where its name
// and its source say nothing, by its name. The others take the write that names
// their source or their name first. What is left answers for the texts that are
// left, unless there are more of them: then nothing says whose it is.
func unclaimed(h *holders, texts []heldText) map[string]history.Row {
	fromIts := func(t heldText, take func(basis string) bool) bool {
		return take(t.read.Basis) || slices.ContainsFunc(t.read.Bases, take)
	}
	for _, takes := range []func(heldText) bool{
		func(t heldText) bool {
			return fromIts(t, func(basis string) bool { return takeOf(h, h.named, [2]string{t.unit, basis}) })
		},
		func(t heldText) bool {
			return fromIts(t, func(basis string) bool { return takeOf(h, h.source, basis) })
		},
		func(t heldText) bool { return takeOf(h, h.name, t.unit) },
	} {
		var rest []heldText
		for _, t := range texts {
			if !takes(t) {
				rest = append(rest, t)
			}
		}
		texts = rest
	}
	var left []history.Row
	for i, r := range h.rows {
		if !h.gone[i] {
			left = append(left, r)
		}
	}
	if len(texts) > len(left) {
		return nil
	}
	left = left[len(left)-len(texts):]
	out := make(map[string]history.Row, len(texts))
	for i, t := range texts {
		out[t.unit] = left[i]
	}
	return out
}

// documentTexts reads the texts of the document at rel, a path in the project
// at root, with their translations into edition. It is nil for a document the
// project does not translate so, or one that cannot be read. known gives, by
// name, what the texts among them that have changed since are to be read as.
func (a *App) documentTexts(ctx context.Context, root, rel string, edition model.EditionKey, known map[string]state.Reading) *heldTexts {
	blocks, ok, _ := a.translatedBlocks(ctx, root, project.LayoutAt(root).RecipePath, rel, edition)
	if !ok {
		return nil
	}
	return textsIn(blocks, a.readingWith(edition.Locale, known))
}

// readingWith reads a block with its translation into locale. known gives, by name,
// what the texts that have changed since are to be read as.
func (a *App) readingWith(locale model.LocaleID, known map[string]state.Reading) func(*model.Block) state.Reading {
	return func(b *model.Block) state.Reading {
		if read, ok := known[blockKey(b)]; ok {
			return read
		}
		return state.ReadTarget(b, locale, model.LocaleID(a.SourceLocale()))
	}
}

// translatedBlocks reads the document at rel, a path in the project at root with the
// manifest recipe, with its translations into edition. It is false for a document the project does not translate
// so, and for one that cannot be read, which has an error.
func (a *App) translatedBlocks(ctx context.Context, root, recipe, rel string, edition model.EditionKey) ([]*model.Block, bool, error) {
	blocks, _, ok, err := a.translatedDocument(ctx, root, recipe, rel, edition)
	return blocks, ok, err
}

// translatedDocument is translatedBlocks, and says how the translated file
// stands beside the document.
func (a *App) translatedDocument(ctx context.Context, root, recipe, rel string, edition model.EditionKey) (blocks []*model.Block, over Overlaid, ok bool, err error) {
	u, ok, err := a.translationUnit(root, recipe, rel, edition)
	if err != nil || !ok {
		return nil, over, false, err
	}
	blocks, _, over, err = a.bilingualFile(ctx, u)
	return blocks, over, err == nil, err
}

// translationUnit is the document at rel with its translation into edition, as
// the manifest recipe of the project at root has them. It is false for a document
// that the project does not translate so.
func (a *App) translationUnit(root, recipe, rel string, edition model.EditionKey) (VerifyUnit, bool, error) {
	locale := edition.Locale
	if edition.Canonical() != model.Variant(locale).Canonical() {
		return VerifyUnit{}, false, nil
	}
	proj, err := project.LoadWithOptions(recipe, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return VerifyUnit{}, false, err
	}
	rf, claimed := claimedSource(a.FormatReg, project.NewProjectContext(proj, recipe), filepath.ToSlash(rel))
	if !claimed {
		return VerifyUnit{}, false, nil
	}
	if rf.Item != nil && rf.Item.Target != "" {
		units := a.unitsOfFileIn(proj, root, rf, []model.LocaleID{locale}, "")
		if len(units) == 0 {
			return VerifyUnit{}, false, nil
		}
		return units[0], true, nil
	}
	// A file that holds its translations in it has no other.
	u := VerifyUnit{SourcePath: rf.Path, TargetPath: rf.Path, Locale: string(locale), Collection: rf.Collection, DisplayPath: rel, ProjectRoot: root}
	u.SourceFormat, u.SourceConfig, u.TargetFormat, u.TargetConfig = unitFormatBinding(a.FormatReg, proj, rf, rf.Path)
	return u, true, nil
}

// translationInFile reads the document at rel with the translations into edition
// that its file has, and none of those in the workspace home. It reads the file
// that the language has outside a run, also where a run has a draft of it. The
// blocks are nil for a document that the project does not translate so, and for a
// translation that has no file.
func (a *App) translationInFile(ctx context.Context, root, recipe, rel string, edition model.EditionKey) ([]*model.Block, TranslatedFile, Overlaid, error) {
	u, ok, err := a.translationUnit(root, recipe, rel, edition)
	if err != nil || !ok {
		return nil, TranslatedFile{}, Overlaid{}, err
	}
	if file, drafted := a.draftDestination(edition.Locale, u.TargetPath); drafted {
		u.TargetPath = file
	}
	format, _ := a.unitFormat(u.TargetFormat, u.TargetConfig)
	file := TranslatedFile{Root: root, Source: u.SourcePath, Path: u.TargetPath, Format: format, Locale: edition.Locale}
	blocks, _, over, err := a.readBilingual(ctx, u, false)
	return blocks, file, over, err
}
