package host

import (
	"context"
	"math"
	"path/filepath"
	"slices"
	"sync"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/history"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/memory"
)

// The previous versions of a text.
//
// A previous version is what a text said before and its translation then. The
// draft of a changed text is told it, and a reviewer sees it beside the
// translation. The text's own record names it: the decision on a translation,
// or the write that left it, each with the source it was made from
// (host/coverage.go, host/loopbasis.go). The content memory holds the words.
//
// The memory names a text by its place in a file, which a text of another file
// has too, and which another text of the same file takes when one is added
// above it. So an answer counts only when it holds the source and the
// translation that the record names.

// textVersions reads the previous versions of a project's texts. It reads the
// record once, each file once and each pair of the memory once, so it answers
// for one run or one request.
type textVersions struct {
	app    *App
	recipe string
	memory memory.ContentMemory

	mu     sync.Mutex
	loaded bool
	err    error
	index  reviewedIndex
	docs   DocumentIndex
	units  map[string][]VerifyUnit
	files  map[[2]string]*versionedDocument
	// recent lists the files read, the last asked about at the end.
	recent [][2]string
	// pairs holds what the memory answered, by the question.
	pairs map[versionQuestion]map[versionPair]memory.Entry
}

// openVersions is how many files textVersions keeps. A run asks about a file
// while it drafts it, and drafts a few at a time.
const openVersions = 32

// versionQuestion asks the memory for the entries that hold a translation of a
// revision, or that a text of a name was read from. read is the language the
// source was read in.
type versionQuestion struct {
	locale, source    model.LocaleID
	read              string
	translation, unit string
}

// versionPair is a source and a translation of it, each by its revision, or by
// its hash for a decision recorded before revisions.
type versionPair struct{ source, translation string }

// newTextVersions reads the previous versions of the texts of the project at
// recipe, in the words tm holds.
func (a *App) newTextVersions(recipe string, tm memory.ContentMemory) *textVersions {
	return &textVersions{app: a, recipe: recipe, memory: tm, files: map[[2]string]*versionedDocument{}, pairs: map[versionQuestion]map[versionPair]memory.Entry{}}
}

// of returns the versions of a text, newest first: the one that is the
// translation its file holds now, where the memory has it, and the ones before
// it. file is the source file as blockstore.SourceNamespace names it, and unit
// the text's key or id in it. It returns none for a text the record does not
// know.
func (v *textVersions) of(ctx context.Context, file, unit string, locale model.LocaleID) ([]memory.Version, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	d, err := v.file(ctx, file, locale)
	if d == nil || err != nil {
		return nil, err
	}
	b, ok := d.named[unit]
	if !ok {
		return nil, nil
	}
	var out []memory.Version
	for _, s := range d.said(b) {
		version, ok, err := v.worded(ctx, d, b, s)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, version)
		}
	}
	return out, nil
}

// inEveryLanguage returns of for each language the project translates the file
// into.
func (v *textVersions) inEveryLanguage(ctx context.Context, file, unit string) ([]memory.Version, error) {
	v.mu.Lock()
	units, err := v.translationsOf(ctx, file)
	v.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var out []memory.Version
	seen := map[string]bool{}
	for _, u := range units {
		if seen[u.Locale] {
			continue
		}
		seen[u.Locale] = true
		versions, err := v.of(ctx, file, unit, model.LocaleID(u.Locale))
		if err != nil {
			return nil, err
		}
		out = append(out, versions...)
	}
	return out, nil
}

// file is a source file with its translation into locale and what the project
// recorded about it. It is nil for a file the project does not translate into
// locale, or one with nothing recorded, which is not read.
func (v *textVersions) file(ctx context.Context, file string, locale model.LocaleID) (*versionedDocument, error) {
	key := [2]string{file, string(locale)}
	v.recent = append(slices.DeleteFunc(v.recent, func(k [2]string) bool { return k == key }), key)
	if len(v.recent) > openVersions {
		delete(v.files, v.recent[0])
		v.recent = v.recent[1:]
	}
	if d, read := v.files[key]; read {
		return d, nil
	}
	units, err := v.translationsOf(ctx, file)
	if err != nil {
		return nil, err
	}
	v.files[key] = nil
	i := slices.IndexFunc(units, func(u VerifyUnit) bool {
		return model.NormalizeLocale(model.LocaleID(u.Locale)) == model.NormalizeLocale(locale)
	})
	if i < 0 {
		return nil, nil
	}
	u, root := units[i], filepath.Dir(v.recipe)
	scope := v.docs.Scope(root, u.SourcePath)
	if len(v.index.records[reviewDocument{scope, u.Locale}]) == 0 && len(v.index.loop.madeIn(scope, u.Locale).rows) == 0 &&
		!v.index.loop.originalsChanged(u, scope) {
		return nil, nil
	}
	// The version before a withheld draft is the translation in the file. Every
	// run reads that one, so a run that makes the draft again sends the model the
	// same prompt, and the stored draft is used.
	blocks, missing, _, err := v.app.readBilingual(ctx, u, false)
	if err == nil && missing {
		blocks, missing, err = v.app.bilingualBlocks(ctx, u)
	}
	if err != nil || missing {
		return nil, err
	}
	v.files[key] = newVersionedDocument(v.index.document(scope, blocks, u.Locale),
		v.app.FormatReg.NamesBlocksByKey(registry.FormatID(u.SourceFormat)))
	return v.files[key], nil
}

// translationsOf lists the project's translations of a source file. The first
// call reads the project and its record.
func (v *textVersions) translationsOf(ctx context.Context, file string) ([]VerifyUnit, error) {
	if !v.loaded {
		v.loaded = true
		v.err = v.load(ctx)
	}
	return v.units[file], v.err
}

func (v *textVersions) load(ctx context.Context) error {
	proj, err := project.LoadWithOptions(v.recipe, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return err
	}
	root := filepath.Dir(v.recipe)
	units, err := v.app.deliveredUnits(proj, root)
	if err != nil {
		return err
	}
	v.units = map[string][]VerifyUnit{}
	for _, u := range units {
		file := blockstore.SourceNamespace(root, u.SourcePath)
		v.units[file] = append(v.units[file], u)
	}
	v.docs = v.app.documentIndexOrEmpty(ctx, root)
	v.index, err = v.app.loadReviewedCorrections(withExistingStoresOnly(ctx), proj, root)
	return err
}

// versionedDocument is a document with what its translations were before.
type versionedDocument struct {
	*reviewedDocument
	// byKey says that the format names each text by its key.
	byKey bool
	// named holds the texts by key, and by id where no other has it as a key.
	named map[string]*model.Block
	// left holds the writes that left a translation, with the source that each
	// names or was beside, latest first: of each text by its name, and of all of
	// them under "". Each translation is read once (leaving).
	left map[string]map[string][]history.Row
	// decided holds the sources of the decided translations, by the translation,
	// and one says which translations one text had (ofOneText).
	decided map[string][]string
	one     map[string]bool
	// looked counts the writes and decisions looked at.
	looked int
}

func newVersionedDocument(d *reviewedDocument, byKey bool) *versionedDocument {
	v := &versionedDocument{reviewedDocument: d, byKey: byKey, named: make(map[string]*model.Block, len(d.blocks)),
		left: map[string]map[string][]history.Row{}, decided: map[string][]string{}, one: map[string]bool{}}
	for _, b := range d.blocks {
		if _, taken := v.named[blockKey(b)]; !taken {
			v.named[blockKey(b)] = b
		}
	}
	for _, b := range d.blocks {
		if _, taken := v.named[b.ID]; !taken {
			v.named[b.ID] = b
		}
	}
	for _, u := range d.index.records[reviewDocument{d.scope, d.locale}] {
		if u.Revision != "" {
			v.decided[u.Revision] = append(v.decided[u.Revision], u.Basis)
		}
	}
	return v
}

// leaving lists the writes that left the translation rev, with the source that
// each names or was beside, latest first: those under the name unit, or all of
// them for "".
func (d *versionedDocument) leaving(rev, unit string) []history.Row {
	of, read := d.left[rev]
	if !read {
		of = map[string][]history.Row{}
		for _, r := range slices.Backward(d.index.loop.touching(d.scope, localeEdition(d.locale), rev)) {
			d.looked++
			if r.After == rev && (madeFromSource(r) || editWithoutSource(r)) {
				of[""] = append(of[""], r)
				of[r.Block] = append(of[r.Block], r)
			}
		}
		d.left[rev] = of
	}
	return of[unit]
}

// saidVersion is what the record says of one translation of a text: the source
// it was made from, its revision and what governed it, and the name the text
// had then.
type saidVersion struct {
	reviewedEntry
	unit string
}

// said lists what the record says of the translation b holds and of the ones it
// replaced, newest first. A translation a reviewer turned down is not among
// them. In a format that names its texts by their place, the list ends at a
// translation that several texts of the file had, because the record does not
// say which of them b was.
func (d *versionedDocument) said(b *model.Block) []saidVersion {
	read, unit := d.reading(b), blockKey(b)
	if read.Revision == "" || read.Revision == model.AbsentRevision {
		return nil
	}
	named := d.byKey && !reconcile.InList(unit)
	decided, _ := d.decision(b)
	var out []saidVersion
	add := func(e reviewedEntry, unit string) {
		if e.status != model.TargetStatusDraft {
			out = append(out, saidVersion{e, unit})
		}
	}
	e, ok := d.lookup(b)
	if ok = ok && e.blessesTarget(read); ok && (named || e.gradeBasis(read) == basisCurrent || d.ofOneText(read.Revision)) {
		e.governing = governingFingerprintOf(b, model.LocaleID(d.locale), d.reviewedDocument)
		add(e, unit)
	} else if ok {
		return nil
	}
	row, ok := d.write(b)
	seen := map[[2]string]bool{}
	for ok && row.Before != model.AbsentRevision && (row.After == read.Revision || len(seen) > 0) {
		seen[[2]string{row.After, row.Basis}] = true
		under := ""
		if named {
			under = unit
		} else if !d.ofOneText(row.Before) {
			return out
		}
		var before history.Row
		found := false
		for _, r := range d.leaving(row.Before, under) {
			d.looked++
			if found = !seen[[2]string{r.After, r.Basis}]; found {
				before = r
				break
			}
		}
		if decided.revision != "" && decided.revision == row.Before && (!found || decided.madeFrom(before)) {
			add(decided, row.Block)
		} else if found {
			add(writtenEntry(before), before.Block)
		}
		row, ok = before, found
	}
	return out
}

// madeFrom reports whether the entry is about the source that row was made
// from: by its revision, or by its hash where one of them has no revision.
func (e reviewedEntry) madeFrom(row history.Row) bool {
	if e.basis != "" && row.Basis != "" {
		return e.basis == row.Basis
	}
	return e.contentHash == "" || e.contentHash == row.ContentHash
}

// ofOneText reports whether the record names one text of the document that had
// the translation at rev. A write that left the wording as it was, for a source
// that changed, is of the text that had it.
func (d *versionedDocument) ofOneText(rev string) bool {
	one, known := d.one[rev]
	if known {
		return one
	}
	sources, first := map[string]bool{}, map[string]bool{}
	for _, r := range d.leaving(rev, "") {
		d.looked++
		sources[r.Basis] = true
		if r.Before != r.After {
			first[r.Basis] = true
		}
	}
	for _, basis := range d.decided[rev] {
		d.looked++
		if !sources[basis] {
			first[basis] = true
		}
	}
	d.one[rev] = len(first) <= 1
	return d.one[rev]
}

// worded is the version of b that s names, in the words the memory holds.
func (v *textVersions) worded(ctx context.Context, d *versionedDocument, b *model.Block, s saidVersion) (memory.Version, bool, error) {
	source, locale := d.index.source, model.LocaleID(d.locale)
	pair := versionPair{s.basis, s.revision}
	if pair.source == "" {
		pair.source = s.contentHash
	}
	if pair.translation == "" {
		pair.translation = s.targetHash
	}
	if pair.source == "" || pair.translation == "" {
		return memory.Version{}, false, nil
	}
	// answers are the pairs the memory holds for a question, asked once.
	answers := func(question versionQuestion, ask func() ([]memory.Entry, error)) (map[versionPair]memory.Entry, error) {
		read := b.Properties[model.PropReadSourceLocale]
		question.locale, question.source, question.read = locale, b.SourceLocale, read
		if pairs, asked := v.pairs[question]; asked {
			return pairs, nil
		}
		entries, err := ask()
		if err != nil {
			return nil, err
		}
		pairs := map[versionPair]memory.Entry{}
		for _, e := range entries {
			of := &model.Block{SourceLocale: b.SourceLocale, Properties: map[string]string{model.PropReadSourceLocale: read}}
			of.SetSourceRuns(e.Variant(source))
			of.SetTargetRuns(locale, e.Variant(locale))
			holds := state.ReadTarget(of, locale, source)
			for _, basis := range append([]string{holds.Basis, holds.ContentHash}, holds.Bases...) {
				for _, translation := range []string{holds.Revision, holds.TargetHash} {
					if _, first := pairs[versionPair{basis, translation}]; !first {
						pairs[versionPair{basis, translation}] = e
					}
				}
			}
		}
		v.pairs[question] = pairs
		return pairs, nil
	}

	var e memory.Entry
	found := false
	if m, ok := v.memory.(interface {
		FullScoreEntries(context.Context, []model.Run, model.LocaleID) ([]memory.Entry, error)
	}); ok && s.blessesTarget(d.reading(b)) {
		pairs, err := answers(versionQuestion{translation: d.reading(b).Revision}, func() ([]memory.Entry, error) {
			return m.FullScoreEntries(ctx, b.TargetRuns(locale), locale)
		})
		if err != nil {
			return memory.Version{}, false, err
		}
		e, found = pairs[pair]
	}
	if m, ok := v.memory.(memory.VersionReader); ok && !found {
		pairs, err := answers(versionQuestion{unit: s.unit}, func() ([]memory.Entry, error) {
			named, err := m.Versions(ctx, memory.VersionQuery{Unit: s.unit, Locale: locale, Limit: math.MaxInt32}, "")
			entries := make([]memory.Entry, len(named))
			for i, n := range named {
				entries[i] = n.Entry
			}
			return entries, err
		})
		if err != nil {
			return memory.Version{}, false, err
		}
		e, found = pairs[pair]
	}
	if !found {
		return memory.Version{}, false, nil
	}
	governing := s.governing
	if governing == "" {
		governing = e.FingerprintIn(locale)
	}
	// The other languages of the entry are not this text's.
	e.Variants = map[model.LocaleID][]model.Run{source: e.Variant(source), locale: e.Variant(locale)}
	return memory.Version{Entry: e, ContextFingerprint: governing}, true, nil
}

// recordedMemory is the content memory of a run in a project. What a text said
// before comes from the project's record of it.
type recordedMemory struct {
	corememory.Provider
	versions *textVersions
}

// PriorVersion returns the newest version of the text the request names in the
// file the call's context names (blockstore.SourceRel), when it was approved or
// made under the governing context of the request.
func (m recordedMemory) PriorVersion(ctx context.Context, req corememory.VersionRequest) (corememory.Version, bool) {
	file := blockstore.SourceRel(ctx)
	if file == "" || req.UnitKey == "" || req.GovernedBy == "" {
		return corememory.Version{}, false
	}
	versions, err := m.versions.of(ctx, file, req.UnitKey, req.Target)
	if err != nil || len(versions) == 0 || !versions[0].GovernedBy(req.GovernedBy) {
		return corememory.Version{}, false
	}
	e := versions[0].Entry
	return corememory.Version{Source: e.VariantText(req.Source), Target: e.VariantText(req.Target)}, true
}
