package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/preset"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/termtext"
)

// One file holds the translations into one language, except in a format that
// holds every language (FormatRegistry.HoldsEveryLanguage). A project can ask
// for two in one: a PO file that names pt where the project translates into
// pt-BR, or a target without {lang} for French and German. A write of the
// second language replaces the first, so the project leaves that language of
// that file out: no command counts it, drafts it or writes it, and a report
// names it (targetLanguageError).

// targetLanguageError says why the file at a source's target takes no
// translation into asked.
type targetLanguageError struct {
	source, target string
	asked          model.LocaleID
	// holds are the languages the file names for the translations in it.
	holds []model.LocaleID
	// sharedBy are the languages of the project whose target is this file,
	// when there are several. The first has it while the file names none.
	sharedBy []model.LocaleID
	// unread is why the languages the file holds are not known, as for a file
	// over the limit of a read. It can hold any, so it takes none.
	unread error
}

func (e *targetLanguageError) Error() string { return e.target + " " + e.Reason() }

func (e *targetLanguageError) Unwrap() error { return e.unread }

// Reason is the error without the name of the file.
func (e *targetLanguageError) Reason() string {
	if e.unread != nil {
		return fmt.Sprintf("can't be read for the language it holds, so %s gets no %s translation there: %s",
			e.source, e.asked, termtext.Error(e.unread))
	}
	if len(e.sharedBy) > 0 {
		has := e.sharedBy[:1]
		if len(e.holds) > 0 {
			has = e.holds
		}
		return fmt.Sprintf("is the %s target of %s, and one file holds one language, which is %s here. Put {lang} in the target in %s, so that each language has a file",
			languageList(e.sharedBy, "and"), e.source, languageList(has, "and"), project.RecipeFileName)
	}
	return fmt.Sprintf("holds translations into %s, so %s gets no %s translation there. Write %s in %s if that is the language you mean, or change the language the file names",
		languageList(e.holds, "and"), e.source, e.asked, languageList(e.holds, "or"), project.RecipeFileName)
}

// languageList lists languages for a sentence, joined with last before the
// final one. A language can come from a file, so each is printed as plain text.
func languageList(locales []model.LocaleID, last string) string {
	if n := len(locales); n > 1 {
		return joinLocales(locales[:n-1]) + " " + last + " " + joinLocales(locales[n-1:])
	}
	return joinLocales(locales)
}

// targetLanguages answers which languages the targets of one source file take.
type targetLanguages struct {
	app  *App
	proj *project.KapiProject
	root string
	rf   project.ResolvedFile
	// shared maps each target path that several languages of the item name to
	// those languages, in the order the project declares them.
	shared map[string][]model.LocaleID
}

func (a *App) targetLanguagesOf(proj *project.KapiProject, root string, rf project.ResolvedFile) targetLanguages {
	t := targetLanguages{app: a, proj: proj, root: root, rf: rf, shared: map[string][]model.LocaleID{}}
	for _, loc := range rf.Item.ResolvedTargetLanguages(nil, proj.Defaults) {
		if path, err := project.ResolveTargetPathIn(rf.Item.Path, rf.Item.Base, rf.Item.Target, rf.Relative, string(loc), proj.Defaults.LocaleFormat); err == nil {
			path = t.abs(path)
			t.shared[path] = append(t.shared[path], loc)
		}
	}
	for path, locales := range t.shared {
		if len(locales) < 2 {
			delete(t.shared, path)
		}
	}
	return t
}

func (t targetLanguages) abs(path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(t.root, path)
	}
	return filepath.Clean(path)
}

// refuse is a *targetLanguageError when the file at path, the target for asked,
// takes no translation into asked, and nil when it does.
func (t targetLanguages) refuse(path string, asked model.LocaleID) error {
	path = t.abs(path)
	_, _, name, _ := unitFormatBinding(t.app.FormatReg, t.proj, t.rf, path)
	named, one, err := t.app.translationLanguagesIn(t.root, path, name)
	if err != nil {
		return &targetLanguageError{source: filepath.ToSlash(t.rf.Relative), target: relSlash(t.root, path), asked: asked, unread: err}
	}
	if !one {
		return nil
	}
	source := t.rf.Item.ResolvedSourceLanguage(nil, t.proj.Defaults)
	if source.IsEmpty() {
		source = model.LocaleID(t.app.SourceLocale())
	}
	spelled, other := format.SpellingOf(asked, source, named)
	shared := t.shared[path]
	if len(other) == 0 {
		first := slices.IndexFunc(shared, func(l model.LocaleID) bool { return spelled.IsEmpty() || format.SameLanguage(l, spelled) })
		if first < 0 || shared[first] == asked {
			return nil
		}
	}
	return &targetLanguageError{
		source: filepath.ToSlash(t.rf.Relative), target: relSlash(t.root, path),
		asked: asked, holds: other, sharedBy: shared,
	}
}

// CheckTargetLanguage is refuse for the file at path, the target item names for
// source, a project-relative path, in locale. It is nil for no locale.
func (a *App) CheckTargetLanguage(pctx *project.ProjectContext, item *project.ContentItem, source, path string, locale model.LocaleID) error {
	if locale.IsEmpty() {
		return nil
	}
	rf := project.ResolvedFile{Path: filepath.Join(pctx.ProjectDir, filepath.FromSlash(source)), Relative: source, Item: item, Format: itemFormatName(item)}
	if rf.Format == "" && a.FormatReg != nil {
		rf.Format = pctx.DetectFormat(a.FormatReg, rf.Path)
	}
	return a.targetLanguagesOf(pctx.Project, pctx.ProjectDir, rf).refuse(path, locale)
}

// targetElsewhere reports whether the translation into locale of the project's
// source file at path has a file of its own. It is false for a file that is no
// source of the project, and for one that keeps its translations beside its
// text.
func (a *App) targetElsewhere(path string, locale model.LocaleID) bool {
	item := a.projectItemFor(path)
	if item == nil || locale.IsEmpty() {
		return false
	}
	root := a.ProjectContext.ProjectDir
	rel, _ := projectRelPath(root, path)
	return itemTargetElsewhere(a.ProjectContext.Project, root, item, rel, locale)
}

// itemTargetElsewhere is targetElsewhere for the file at rel, a source of item.
func itemTargetElsewhere(proj *project.KapiProject, root string, item *project.ContentItem, rel string, locale model.LocaleID) bool {
	if item == nil || item.Target == "" {
		return false
	}
	target := expandTargetTemplate(item.Path, item.Base, item.Target, rel, string(locale), root, proj.Defaults.LocaleFormat)
	return !samePath(target, filepath.Join(root, filepath.FromSlash(rel)))
}

// at is the language of the project that the file at path, the target for asked,
// holds: asked, or another one whose target the file is too. ok is false when
// it holds none of them.
func (t targetLanguages) at(path, asked string) (held string, ok bool) {
	for _, loc := range append([]model.LocaleID{model.LocaleID(asked)}, t.shared[t.abs(path)]...) {
		if t.refuse(path, loc) == nil {
			return string(loc), true
		}
	}
	return "", false
}

// twoSpellings names each target that holds every language and has one of the
// project's twice: under the project's name for it, and under another spelling
// that is no target language of the project.
func (a *App) twoSpellings(ctx context.Context, proj *project.KapiProject, root string) []check.Warning {
	resolved, err := project.NewProjectContext(proj, filepath.Join(root, project.RecipeFileName)).ResolveContent(a.FormatReg)
	if err != nil {
		return nil
	}
	var out []check.Warning
	for _, rf := range resolved {
		seen := map[string]bool{}
		for _, u := range a.unitsOfFile(proj, root, rf, "") {
			name := preset.ParseFormatRef(u.TargetFormat).RegistryName()
			if seen[u.TargetPath] || !a.holdsEveryLanguage(registry.FormatID(name)) {
				continue
			}
			seen[u.TargetPath] = true
			blocks, err := a.readTarget(ctx, u)
			if err != nil {
				continue // coverage reports a target that does not read
			}
			held := map[model.LocaleID]bool{}
			for _, b := range blocks {
				for k := range b.EachTargetEdition {
					held[model.NormalizeLocale(k.Locale)] = true
				}
			}
			wanted := rf.Item.ResolvedTargetLanguages(nil, proj.Defaults)
			for _, loc := range wanted {
				for _, other := range slices.Sorted(maps.Keys(held)) {
					if !held[model.NormalizeLocale(loc)] || !format.SameLanguage(loc, other) ||
						slices.ContainsFunc(wanted, func(w model.LocaleID) bool { return model.NormalizeLocale(w) == other }) {
						continue
					}
					source := filepath.ToSlash(rf.Relative)
					out = append(out, check.Warning{Code: check.WarningTwoSpellings, Source: source,
						Message: fmt.Sprintf("%s holds %s and %s, two names for one language, and kapi writes %s. Write %s in %s if that is the one your app reads",
							relSlash(root, u.TargetPath), loc, termtext.Plain(string(other), localeNameLimit), loc, termtext.Plain(string(other), localeNameLimit), project.RecipeFileName)})
				}
			}
		}
	}
	return out
}

// translationLanguagesIn returns the languages the file at path names for its
// translations, and none when there is no such file. one is false for a format
// whose files hold several languages, or that does not say. err says that the
// file names languages and could not be read for them.
func (a *App) translationLanguagesIn(root, path, name string) (named []model.LocaleID, one bool, err error) {
	if a.FormatReg == nil {
		return nil, false, nil
	}
	id := registry.FormatID(a.readFormatIn(root, path, name))
	info := a.FormatReg.FormatInfo(id)
	if info == nil || info.Multilingual {
		return nil, false, nil
	}
	reader, err := a.FormatReg.NewReader(id)
	if err != nil {
		return nil, false, nil //nolint:nilerr // the read of the file reports it
	}
	defer reader.Close()
	if _, ok := reader.(format.TranslationLanguages); !ok {
		// A file of a format with one text per block is in one language.
		return nil, !info.HoldsTranslations(), nil
	}
	f, err := rootpath.Open(root, path)
	if err != nil {
		return nil, true, nil //nolint:nilerr // there is no file, or a write reports why it does not open
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return nil, true, err
	}
	key := namedLanguagesKey{path: path, format: id, size: stat.Size(), modified: stat.ModTime()}
	if held, ok := namedLanguages.Load(key); ok {
		return held.([]model.LocaleID), true, nil
	}
	named, err = format.NamedTranslationLanguages(reader, &model.RawDocument{URI: relSlash(root, path), Reader: io.NopCloser(f)})
	if err != nil {
		return nil, true, err
	}
	namedLanguages.Store(key, named)
	return named, true, nil
}

// undetermined is the language tag for a language nobody named (ISO 639-3).
const undetermined = model.LocaleID("und")

// unnamedLanguage is the language to read the translations in the file at path
// under when the file names none, or its source language: the one the project
// has the file for. It is undetermined for a file that names none where the
// project does not say either. It is empty for any other file, which is read as
// it says itself, and for a source file whose translations have files of their
// own. layout is nil outside a project.
func (a *App) unnamedLanguage(layout *projectChangeLayout, root, path, name string, source model.LocaleID) model.LocaleID {
	id := registry.FormatID(a.readFormatIn(root, path, name))
	if !a.holdsTranslations(id) {
		return ""
	}
	named, one, err := a.translationLanguagesIn(root, path, name)
	if err != nil || !one || slices.ContainsFunc(named, func(l model.LocaleID) bool { return !format.SameLanguage(l, source) }) {
		return "" // the read of the file reports err
	}
	held, elsewhere := layout.translationsIn(path)
	if held.IsEmpty() && !elsewhere && len(named) == 0 {
		return undetermined
	}
	return held
}

// translationsIn is the language the project has the file at path for: as the
// target of one of its sources, or as one that holds its own translations. It
// is empty for a file that is no target. elsewhere reports a source file whose
// translations have files of their own.
func (l *projectChangeLayout) translationsIn(path string) (held model.LocaleID, elsewhere bool) {
	if l == nil {
		return "", false
	}
	if abs, err := filepath.Abs(path); err == nil {
		path, _ = rootSpelled(l.root, abs)
	}
	rel, ok := projectRelPath(l.root, path)
	if !ok {
		return "", false
	}
	if mayNameTranslation(l.proj, rel) {
		// A broken pattern elsewhere in the recipe does not stop the read of
		// this file.
		if t, ok, err := l.translationFile(rel); ok && err == nil {
			return t.locale, false
		}
	}
	rf, ok := l.sourceFile(rel)
	return "", ok && rf.Item != nil && rf.Item.Target != ""
}

// changeLayout is the layout of proj, in root.
func (a *App) changeLayout(proj *project.KapiProject, root string) *projectChangeLayout {
	return &projectChangeLayout{app: a, root: root, proj: proj, pctx: project.NewProjectContext(proj, filepath.Join(root, project.RecipeFileName))}
}

// holdsUnnamedTranslations reports whether the source file of u holds
// translations whose language nobody names (unnamedLanguage).
func (a *App) holdsUnnamedTranslations(ctx context.Context, layout *projectChangeLayout, u VerifyUnit) (bool, error) {
	if u.OnlyComments {
		return false, nil
	}
	name, cfg := a.unitFormat(u.SourceFormat, u.SourceConfig)
	if a.unnamedLanguage(layout, u.ProjectRoot, u.SourcePath, name, model.LocaleID(a.SourceLocale())) != undetermined {
		return false, nil
	}
	blocks, err := a.readTargetAs(ctx, u.ProjectRoot, u.SourcePath, name, cfg, a.SourceLocale(), undetermined)
	return dropUndetermined(blocks), err
}

// dropUndetermined takes the translations read under undetermined from blocks,
// and reports whether there were any.
func dropUndetermined(blocks []*model.Block) (held bool) {
	for _, b := range blocks {
		if b.HasTarget(undetermined) {
			held = true
			b.RemoveEdition(model.Variant(undetermined))
		}
	}
	return held
}

// languageUnnamed says that the translations in file were left unchecked
// because nobody named their language, and fix what to write to name it, in a
// file of the format name.
func languageUnnamed(file, name string) (message, fix string) {
	message = file + " names no language for its translations, so they were not checked"
	fix = "name it in the file"
	if line, ok := languageLines[preset.ParseFormatRef(name).RegistryName()]; ok {
		fix = "name it in the file, as " + line + " does"
	}
	return message, fix + ", or make the file a target in " + project.RecipeFileName
}

// languageLines is how a file of each format names the language of its
// translations, with German as the example.
var languageLines = map[string]string{
	"po":     `"Language: de\n" in the header`,
	"xliff":  `target-language="de" on <file>`,
	"xliff2": `trgLang="de" on <xliff>`,
	"ts":     `language="de" on <TS>`,
}

// namedLanguages keeps the languages a file names while the file stays as it
// is. A run asks for them at every step of every language.
var namedLanguages sync.Map

type namedLanguagesKey struct {
	path     string
	format   registry.FormatID
	size     int64
	modified time.Time
}

// leftOutTarget is a language of a file that the project leaves out.
type leftOutTarget struct {
	source, target string // absolute
	collection     string
	err            *targetLanguageError
}

// leftOutTargets lists the languages of files the project leaves out, of
// localeFilter alone when it is set.
func (a *App) leftOutTargets(proj *project.KapiProject, root string, resolved []project.ResolvedFile, localeFilter string) []leftOutTarget {
	var out []leftOutTarget
	for _, rf := range resolved {
		if rf.Item == nil || rf.Item.Target == "" || rf.CommentsOnly() {
			continue
		}
		languages := a.targetLanguagesOf(proj, root, rf)
		for _, loc := range rf.Item.ResolvedTargetLanguages(nil, proj.Defaults) {
			if localeFilter != "" && string(loc) != localeFilter {
				continue
			}
			target := expandTargetTemplate(rf.Item.Path, rf.Item.Base, rf.Item.Target, rf.Relative, string(loc), root, proj.Defaults.LocaleFormat)
			if target == "" {
				continue
			}
			if left, ok := errors.AsType[*targetLanguageError](languages.refuse(target, loc)); ok {
				out = append(out, leftOutTarget{source: rf.Path, target: target, collection: rf.Collection, err: left})
			}
		}
	}
	return out
}

// leftOutOf is leftOutTargets over the project's content, or over the sources
// and targets args names.
func (a *App) leftOutOf(proj *project.KapiProject, root string, args []string, localeFilter string) ([]leftOutTarget, error) {
	resolved, err := project.NewProjectContext(proj, filepath.Join(root, project.RecipeFileName)).ResolveContent(a.FormatReg)
	if err != nil {
		return nil, fmt.Errorf("resolve project content: %w", err)
	}
	left := a.leftOutTargets(proj, root, resolved, localeFilter)
	if len(args) == 0 || len(left) == 0 {
		return left, nil
	}
	files, err := resolveFiles(args)
	if err != nil {
		return nil, err
	}
	named := map[string]bool{}
	for _, f := range files {
		if abs, err := filepath.Abs(f); err == nil {
			named[abs] = true
		}
	}
	return slices.DeleteFunc(left, func(l leftOutTarget) bool { return !named[l.source] && !named[l.target] }), nil
}

// leftOutWarnings names what leftOutTargets lists.
func leftOutWarnings(left []leftOutTarget) []check.Warning {
	var out []check.Warning
	for _, l := range left {
		out = append(out, check.Warning{Code: check.WarningTargetLanguage, Message: l.err.Error(), Source: l.err.source})
	}
	return out
}

// leftOutError fails a run that left out n translated files in another
// language, once its result, which names each of them, is printed. Everything
// else the run had to do is done.
func leftOutError(n int) error {
	switch n {
	case 0:
		return nil
	case 1:
		return errors.New("1 translated file was left as it is, as named above; everything else is done")
	}
	return fmt.Errorf("%d translated files were left as they are, as named above; everything else is done", n)
}

// isLeftOut reports whether a run refused a file because its target holds
// another language, which stops that file and nothing else.
func isLeftOut(err error) bool {
	var project *targetLanguageError
	var file *format.OtherLanguageError
	return errors.As(err, &project) || errors.As(err, &file)
}

// leftOutFiles is the error of a run over several files that refused some of
// them (isLeftOut) and is done with the rest. It is nil when there are none.
func leftOutFiles(refused []error) error {
	switch len(refused) {
	case 0:
		return nil
	case 1:
		return refused[0]
	}
	return fmt.Errorf("%d translated files were left as they are; everything else is done:\n  %w", len(refused), errors.Join(refused...))
}
