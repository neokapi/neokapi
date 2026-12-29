package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/container"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/preset"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
)

// This file builds the change service (core/change) for a surface of the kapi
// host: the CLI, MCP and Kapi Desktop each call it, hand it a change set and
// the actor their transport vouches for, and write nothing themselves.

// Inside a project the service resolves a document reference the way the
// recipe does. A project-relative path names a source file, read with the
// format and the configuration its content item binds. The file of one of its
// translations (the target template's output) names that edition of the
// source. An archive member is container!entry.

// An edition that lives in a target file is joined to the source by key, then
// by translation-invariant address, then by position. A target file that does
// not exist yet is written from the source's skeleton, as kapi merge writes
// one. Outside a project a reference is a path under the working directory,
// read with the format detection finds.

// Decisions and asset operations (decide, term, memory, recipe) land through
// the host functions kapi apply and the review queue already use, after the
// content they refer to.

// ChangeServiceOptions says what a change service edits.
type ChangeServiceOptions struct {
	// Project is the recipe of the project the service edits in. Empty edits
	// the documents under Root, with no recipe.
	Project string
	// Root is the directory references resolve under outside a project;
	// empty is the working directory.
	Root string
	// Origin names the surface that applies change sets through the service
	// (apply, desktop, mcp), for the record.
	Origin string
	// Format names the format of every document, a preset included, in place
	// of what the recipe binds or detection finds.
	Format string
	// TargetLocale is the language of the translation a bilingual file holds,
	// for a format whose reader has to be told it (a PO catalog's msgstr).
	// Changes takes it from --target-lang.
	TargetLocale model.LocaleID
	// Encoding is the charset the documents are in, as a command's --encoding
	// names it. Empty takes the recipe's defaults.encoding, then UTF-8. A call
	// names its own, rather than reading the flag a command left on the App.
	Encoding string
	// AnyPath, outside a project, resolves a reference that leaves Root as a
	// path on the file system relative to Root, as a command line names the
	// files it is given. Without it such a reference is refused.
	AnyPath bool
	// BackupSuffix keeps a copy of each file a change replaces, beside it
	// with the suffix appended (kapi apply and ksed -i.bak).
	BackupSuffix string
	// PlainText reads a file no format claims as plain text unless its bytes
	// are binary, as the toolbox reads one (ksed). Without it such a file is
	// refused: no format reads it.
	PlainText bool
	// SourceLocale is the language the documents are written in, which wins
	// over the recipe's defaults.source_language; empty takes the recipe's,
	// else DefaultSourceLang. An edition in this language is the document's
	// own. Changes takes it from --source-lang. A long-lived host (the MCP
	// server, Kapi Desktop) passes the language it resolved for the call,
	// because the App's own source language belongs to whichever project
	// resolved one last.
	SourceLocale model.LocaleID
	// EditionOut, outside a project, is the file the one edition a change
	// set adds to a monolingual document is written to: the translation of
	// a file that holds another language (kapi apply --out). The first
	// edition named takes it, and an operation on any other is refused.
	EditionOut string

	// revisionsOnly builds a service whose reads name no edition's basis from
	// the block history: a flow's follower reads revisions alone, and a read
	// that asks the history for every block is the larger half of its cost.
	revisionsOnly bool

	// Materialize writes each translation's file a change writes from its
	// source's skeleton (filehome.Options.Materialize): kapi merge and kapi
	// pull write whole translations this way, where the editing surfaces
	// edit a translation's file in place.
	Materialize bool
	// Unchecked builds a service with no commit check: a change set it applies
	// meets no analyzer, reports no finding and records no governance
	// fingerprint. kapi pull uses it when the voice profile the recipe binds
	// is not on this machine. Its own gate holds each translation it writes to
	// the source's codes, placeholders and markup, which need no voice, and
	// the check would otherwise refuse every write for the voice it cannot
	// read.
	Unchecked bool
	// WriterHook, inside a project, is given every writer the service opens
	// for a source file, after the recipe configured it: kapi pull sets the
	// locale variants of a document's media on it.
	WriterHook func(format.DataFormatWriter)
	// Made, inside a project, lists the translations of the document ref into
	// locale the caller knows the original of, beside what the project recorded:
	// kapi pull gives the ones the server holds. Each names its original by Basis
	// and ContentHash, and the translation by Revision and TargetHash. A fresh
	// clone has recorded nothing, and once a document gains or loses a text this
	// is what says which one each translation in its file belongs to.
	Made func(ref string, locale model.LocaleID) []state.UnitState
	// BeforeSettle, when set, is called once a document is staged and before
	// its commit lock is taken (filehome.Options.BeforeSettle), which is where
	// a test holds one sender while another lands.
	BeforeSettle func(doc string)
}

// Changes builds the change service for the project cmd names, or for the
// working directory when it names none. origin names the surface.
func (a *App) Changes(cmd Command, origin string) (*change.Service, error) {
	recipe, err := ResolveProjectPath(cmd)
	if err != nil {
		return nil, err
	}
	return a.changeService(cmd.Context(), cmd, ChangeServiceOptions{Project: recipe, Origin: origin, Format: a.FormatFlag, Encoding: a.Encoding,
		TargetLocale: model.LocaleID(a.TargetLang), SourceLocale: model.LocaleID(a.SourceLang)})
}

// ChangeService builds the change service opts describes.
func (a *App) ChangeService(ctx context.Context, opts ChangeServiceOptions) (*change.Service, error) {
	return a.changeService(ctx, projectCommand(ctx, "change", opts.Project), opts)
}

// changeService builds the service; cmd names its project for the hooks that
// resolve one from a command.
func (a *App) changeService(ctx context.Context, cmd Command, opts ChangeServiceOptions) (*change.Service, error) {
	h, err := a.changeHome(opts)
	if err != nil {
		return nil, err
	}
	return a.serviceOver(ctx, cmd, opts, h)
}

// changeHome is where a change service finds and writes documents: the layout
// that locates them, what prepares the project before the first lock, and the
// root of the project and its manifest (empty outside one). The lock of each file is the one
// filehome.LockFile names, whichever home commits it.
type changeHome struct {
	layout  filehome.Layout
	prepare func() error
	root    string
	recipe  string
}

// changeHome builds the home opts describes.
func (a *App) changeHome(opts ChangeServiceOptions) (changeHome, error) {
	a.InitRegistries()
	if opts.Project != "" {
		pl, err := a.newProjectLayout(opts)
		if err != nil {
			return changeHome{}, err
		}
		pl.plainText = opts.PlainText
		l, err := project.LayoutFor(opts.Project)
		if err != nil {
			return changeHome{}, err
		}
		if !opts.Materialize {
			// An edition with no file lives in the workspace home while the
			// recipe withholds it, until a delivery writes it; a service
			// that materializes is that delivery, and writes every edition
			// to its file.
			pl.kept = a.newKeptPolicy(l.Root, pl.proj)
		}
		// The checkout's state directory is written when a change first takes
		// a lock, so a read leaves the project as it was.
		return changeHome{
			layout:  pl,
			prepare: sync.OnceValue(func() error { return project.EnsureLayout(l) }),
			root:    l.Root,
			recipe:  l.RecipePath,
		}, nil
	}
	dir := opts.Root
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return changeHome{}, err
		}
		dir = wd
	}
	out := opts.EditionOut
	if out != "" && !filepath.IsAbs(out) {
		wd, err := os.Getwd()
		if err != nil {
			return changeHome{}, err
		}
		out = filepath.Join(wd, out)
	}
	return changeHome{
		layout: &dirChangeLayout{app: a, root: dir, format: opts.Format, target: opts.TargetLocale, enc: ResolveEncodingName(opts.Encoding, ""), anywhere: opts.AnyPath, plainText: opts.PlainText,
			source: model.LocaleID(ResolveSourceLocale(string(opts.SourceLocale), "")), sourceNamed: opts.SourceLocale != "", out: out},
	}, nil
}

// serviceOver builds the change service that edits the documents of h.
func (a *App) serviceOver(ctx context.Context, cmd Command, opts ChangeServiceOptions, h changeHome) (*change.Service, error) {
	origin := opts.Origin
	if origin == "" {
		origin = "apply"
	}
	// The recorder opens before the home takes its first lock, after the
	// lock directory is prepared.
	recorder := a.changeRecorder(ctx, h.root)
	home := filehome.New(h.layout, filehome.Options{PrepareLocks: recorder.before(h.prepare), BackupSuffix: opts.BackupSuffix, Root: h.root,
		Materialize: opts.Materialize, BeforeSettle: opts.BeforeSettle})
	svcOpts := []change.Option{
		change.WithOrigin(origin),
		change.WithAssets(&changeAssets{app: a, recipe: opts.Project}),
	}
	if !opts.Unchecked {
		check, err := a.changeCommitCheck(changeHookCommand(ctx, cmd, opts.Project), opts.Project)
		if err != nil {
			return nil, err
		}
		if check != nil {
			svcOpts = append(svcOpts, change.WithCommitCheck(check))
		}
	}
	policy, err := a.changePolicy(opts.Project)
	if err != nil {
		return nil, err
	}
	if policy != nil {
		svcOpts = append(svcOpts, change.WithPolicy(policy))
	}
	if recorder != nil {
		svcOpts = append(svcOpts, change.WithRecorder(recorder))
	}
	if hist := a.changeHistory(h.root, h.recipe); hist != nil {
		if !opts.revisionsOnly {
			svcOpts = append(svcOpts, change.WithEditionStates(hist))
		}
		svcOpts = append(svcOpts, change.WithHistories(hist))
		if recorder != nil {
			// A read records what it finds changed outside kapi.
			svcOpts = append(svcOpts, change.WithObserver(&editObserver{hist: hist, rec: recorder}))
		}
	}
	// A reference into a KPZ (work.kpz!guide.md) names a document the KPZ's
	// workspace home keeps whole; every other reference is a file.
	root := h.root
	if root == "" {
		root = opts.Root
	}
	if root == "" {
		root, _ = os.Getwd()
	}
	homes := &kpzHomes{app: a, ctx: context.WithoutCancel(ctx), file: home, root: root}
	return change.NewService(filehome.Formats{Registry: a.FormatReg}, homes, svcOpts...), nil
}

// changeHookCommand is the command the hooks that resolve a project from a
// command are given. A service of the project at recipe, which cmd names,
// gets cmd. A service outside a project gets a command that resolves no
// project. So discovery from the working directory never puts an edit made
// outside a project under the governance of a project it happens to sit in.
// That command keeps the --source-lang cmd was given, the language the commit
// check reads a document outside a project in.
func changeHookCommand(ctx context.Context, cmd Command, recipe string) Command {
	switch {
	case recipe == "":
		d := detachedCommand(ctx, "change")
		if cmd != nil {
			if f := cmd.Flags().Lookup(sourceLangFlag); f != nil && f.Changed {
				d.Flags().String(sourceLangFlag, "", "")
				_ = d.Flags().Set(sourceLangFlag, f.Value.String())
			}
		}
		return d
	case cmd == nil:
		return projectCommand(ctx, "change", recipe)
	}
	return cmd
}

// projectCommand is a command that names the project at recipe with -p, for
// the functions that resolve a project from a command; "" names none.
func projectCommand(ctx context.Context, name, recipe string) Command {
	cmd := NewEnvCommand(ctx, name)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	AddProjectFlag(cmd)
	if recipe != "" {
		_ = cmd.Flags().Set(projectFlagName, recipe)
	}
	return cmd
}

// formatBinding binds a format to its reader and writer in the registry, each
// configured with cfg (the recipe's merged format configuration) and the
// writer encoding enc. A reader for a preset reference (format@preset) takes
// the preset's configuration under cfg.
func (a *App) formatBinding(name string, cfg map[string]any, enc string) filehome.Binding {
	ref := preset.ParseFormatRef(name)
	registryName := ref.RegistryName()
	id := registry.FormatID(registryName)
	return filehome.Binding{
		Name:     registryName,
		Declared: filehome.PluginDeclared(a.FormatReg, registryName),
		NewReader: func() (format.DataFormatReader, error) {
			var r format.DataFormatReader
			var err error
			if registryName != name {
				r, _, err = a.NewConfiguredReader(name)
			} else {
				r, err = a.FormatReg.NewReader(id)
			}
			if errors.Is(err, registry.ErrUnknownFormat) {
				// A format a plugin supplies: the refusal names the plugin to
				// install, as every other read of the format does.
				return nil, fmt.Errorf("%s: %w", formatInstallClause(a.discoveredPlugins(), registryName), err)
			}
			if err != nil {
				return nil, err
			}
			if err := applyFormatConfig(r, cfg); err != nil {
				return nil, fmt.Errorf("apply the %s configuration: %w", registryName, err)
			}
			return r, nil
		},
		NewWriter: func() (format.DataFormatWriter, error) {
			w, err := a.FormatReg.NewWriter(id)
			if err != nil {
				return nil, err
			}
			if enc != "" {
				w.SetEncoding(enc)
			}
			if err := applyWriterOutputConfig(w, cfg); err != nil {
				return nil, fmt.Errorf("apply the %s configuration: %w", registryName, err)
			}
			return w, nil
		},
	}
}

// editionsOf says how a format holds editions. A file of a translation
// interchange format (XLIFF, PO, TMX, Qt Linguist) keeps each translation
// beside its source, and so does a multilingual string catalog, which holds
// every language in one file; a file of any other format holds one edition.
func (a *App) editionsOf(name string) change.Editions {
	info := a.FormatReg.FormatInfo(registry.FormatID(preset.ParseFormatRef(name).RegistryName()))
	switch {
	case info == nil:
	case info.HoldsTranslations(), info.Family == registry.FamilyBilingualInterchange:
		return change.EditionsInFile
	}
	return change.EditionsPerFile
}

// holdsEveryLanguage reports that one file of a format holds a text in every
// language, each read as an edition of the source text.
func (a *App) holdsEveryLanguage(name registry.FormatID) bool {
	return a.FormatReg != nil && a.FormatReg.HoldsEveryLanguage(name)
}

// holdsTranslations reports that a file of a format holds translations beside
// its source text, in one language or in several.
func (a *App) holdsTranslations(name registry.FormatID) bool {
	return a.FormatReg != nil && a.editionsOf(string(name)) == change.EditionsInFile
}

// targetOf is the language a file of format name holds a translation in:
// target for a bilingual format, nothing for any other.
func (a *App) targetOf(name string, target model.LocaleID) model.LocaleID {
	if a.editionsOf(name) != change.EditionsInFile {
		return ""
	}
	return target
}

// dirChangeLayout serves the documents under a directory with no recipe: the
// format --format names, or the one detection finds, as kapi apply reads a
// file outside a project.
type dirChangeLayout struct {
	app    *App
	root   string
	format string
	source model.LocaleID
	target model.LocaleID
	// enc is the charset the documents are read and written in
	// (ChangeServiceOptions.Encoding, then UTF-8).
	enc string
	// anywhere resolves a reference that leaves root as a path on the file
	// system (ChangeServiceOptions.AnyPath).
	anywhere bool
	// plainText reads a file no format claims as plain text
	// (ChangeServiceOptions.PlainText).
	plainText bool
	// sourceNamed says the caller named the documents' language. Unnamed, a
	// monolingual document whose file or directory names a language
	// (pathLanguage) is written in that one.
	sourceNamed bool
	// out is the file of the one edition a change set adds
	// (ChangeServiceOptions.EditionOut), and claimed the document and
	// edition that took it.
	out     string
	outMu   sync.Mutex
	claimed string
}

func (l *dirChangeLayout) Locate(_ context.Context, doc string) (filehome.Doc, error) {
	ref, path, entry, err := filehome.ResolvePath(l.root, doc)
	if err != nil && l.anywhere {
		ref, path, entry, err = resolveAnywhere(l.root, doc, err)
	}
	if err != nil {
		return filehome.Doc{}, err
	}
	name := l.format
	if name == "" {
		if name, err = l.app.detectChangeFormat(l.root, path, entry, l.plainText); err != nil {
			return filehome.Doc{}, err
		}
	}
	enc := l.enc
	d := filehome.Doc{
		Ref: ref, Path: path, Entry: entry,
		Format:       l.app.formatBinding(name, nil, enc),
		SourceLocale: l.source,
		Encoding:     enc,
		Editions:     l.app.editionsOf(name),
		TargetLocale: l.app.targetOf(name, l.target),
	}
	if d.Editions == change.EditionsPerFile && entry == "" {
		if lang := pathLanguage(l.root, ref, path); lang != "" && !l.sourceNamed {
			d.SourceLocale, d.LanguageNamed = lang, true
		}
		source := d.SourceLocale
		d.NoEditionFile = func(model.EditionKey) string {
			return fmt.Sprintf("outside a project %s has one edition, its own (%s); "+
				"to write a translation of it, give the file with kapi apply --out, or work in a project whose kapi.yaml has a target for it", ref, source)
		}
		if l.out != "" {
			d.EditionFile = l.editionOut(ref)
		}
	}
	return d, nil
}

// editionOut is the EditionFile of document ref when --out names the file
// of the one edition the change set adds: the first document and edition to
// ask take it.
func (l *dirChangeLayout) editionOut(ref string) func(model.EditionKey) (filehome.EditionFile, bool) {
	return func(k model.EditionKey) (filehome.EditionFile, bool) {
		text, _ := k.Canonical().MarshalText()
		claim := ref + "@" + string(text)
		l.outMu.Lock()
		defer l.outMu.Unlock()
		if l.claimed != "" && l.claimed != claim {
			return filehome.EditionFile{}, false
		}
		l.claimed = claim
		return filehome.EditionFile{Ref: filepath.ToSlash(l.out), Path: l.out}, true
	}
}

// pathLanguageRe is a file or directory name that is a language tag with a
// two-letter language: nb, de-DE, pt_BR, zh-Hans.
var pathLanguageRe = regexp.MustCompile(`^[a-z]{2}(?:[-_][A-Za-z0-9]{2,8})*$`)

// languageDirs are the names of a directory that sorts files by language.
var languageDirs = []string{"i18n", "intl", "l10n", "lang", "langs", "language", "languages", "locale", "locales", "messages", "translation", "translations"}

// pathLanguage is the language a document's path names: its file name
// without the extension (locales/nb.json), else the directory holding it
// (docs/de/guide.md). ref is the document's reference and path its file on
// disk. The directories around path are read as statIn reads them, through
// root when path lies beneath it.
//
// Most two-letter names are language codes, and so are many names of code
// directories (io, my, to, is, id). So a bare two-letter name counts only
// where the files around it are sorted by language. That holds in a directory
// named for that (locales/nb.json, i18n/de/app.json). It also holds beside
// another name of the same kind that is a language (locales/en.json and
// locales/nb.json, docs/en/guide.md and docs/de/guide.md). A name with a region or script (nb-NO, pt_BR,
// zh-Hans) counts as it stands. Empty when the path names no language.
func pathLanguage(root, ref, path string) model.LocaleID {
	slashed := filepath.ToSlash(ref)
	base := pathpkg.Base(slashed)
	ext := pathpkg.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	dir := filepath.Dir(path)
	if id, ok := languageName(stem); ok && (strings.ContainsAny(stem, "-_") ||
		slices.Contains(languageDirs, strings.ToLower(filepath.Base(dir))) ||
		hasSibling(root, dir, stem, func(e os.DirEntry) bool {
			return !e.IsDir() && pathpkg.Ext(e.Name()) == ext && isLanguageName(strings.TrimSuffix(e.Name(), ext))
		})) {
		return id
	}
	if d := pathpkg.Dir(slashed); d == "." || d == "/" {
		return ""
	}
	name := filepath.Base(dir)
	id, ok := languageName(name)
	if !ok {
		return ""
	}
	parent := filepath.Dir(dir)
	if strings.ContainsAny(name, "-_") || slices.Contains(languageDirs, strings.ToLower(filepath.Base(parent))) ||
		hasSibling(root, parent, name, func(e os.DirEntry) bool {
			if !e.IsDir() || !isLanguageName(e.Name()) {
				return false
			}
			_, err := statIn(root, filepath.Join(parent, e.Name(), base))
			return err == nil
		}) {
		return id
	}
	return ""
}

// languageName is the language a file or directory name is a tag of.
func languageName(name string) (model.LocaleID, bool) {
	if !pathLanguageRe.MatchString(name) {
		return "", false
	}
	id, err := locale.Canonical(name)
	return id, err == nil
}

func isLanguageName(name string) bool {
	_, ok := languageName(name)
	return ok
}

// hasSibling reports whether dir holds an entry other than the one named
// name that sibling accepts. dir is listed as readDirIn lists it.
func hasSibling(root, dir, name string, sibling func(os.DirEntry) bool) bool {
	entries, err := readDirIn(root, dir)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		return e.Name() != name && !strings.HasPrefix(e.Name(), name+".") && sibling(e)
	})
}

// detectChangeFormat detects the format of a file, or of an archive member,
// by its name and then its content, as the toolbox detects one, so a format
// that claims no extension (a Qt Linguist catalog) is found by what the file
// holds. With plainText, a file no format claims is read as plain text unless
// its bytes are binary, as the toolbox reads one; without it, it is refused.
// A file beneath root is read through it (rootpath.Open).
func (a *App) detectChangeFormat(root, path, entry string, plainText bool) (string, error) {
	if entry != "" {
		return filehome.DetectFormat(a.FormatReg, path, entry)
	}
	f, err := rootpath.Open(root, path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if name, ok := a.resolveNamedFile(path, f); ok {
		return name, nil
	}
	if name, err := a.FormatReg.Detector().Detect(path, f, ""); err == nil && name != "" {
		return name, nil
	}
	if !plainText {
		if _, code := commentProviders.For(path); code {
			return "", &change.Error{Code: change.CodeUnsupported, Capability: "comment",
				Message: filepath.Base(path) + " is source code: kapi reads its comments for checks, and the change service writes no code comment; edit the comment with kapi apply, or in the file and check the file afterwards"}
		}
		return "", &change.Error{Code: change.CodeUnsupported, Capability: "format", Message: "no format reads " + filepath.Base(path)}
	}
	if a.binaryStream(f) {
		return "", &change.Error{Code: change.CodeUnsupported, Capability: "format", Message: filepath.Base(path) + ": " + errBinaryInput().Error()}
	}
	return FallbackFormat, nil
}

// projectChangeLayout serves the documents of a project.
//
// A reference to a source file resolves on its own, by the rule that names
// the item claiming a path (ProjectContext.ResolvePaths), so reading or
// editing a document costs the same in a project of ten files and of ten
// thousand. Only a reference that names no source file, such as the file of
// a translation, expands the recipe's content patterns, once per service, to
// find the source it belongs to.
type projectChangeLayout struct {
	app    *App
	root   string
	proj   *project.KapiProject
	pctx   *project.ProjectContext
	format string
	source model.LocaleID
	target model.LocaleID
	enc    string
	// plainText reads a file the recipe does not claim and no format reads
	// as plain text (ChangeServiceOptions.PlainText).
	plainText bool
	// writerHook is given every writer opened for a source file
	// (ChangeServiceOptions.WriterHook).
	writerHook func(format.DataFormatWriter)
	// made is ChangeServiceOptions.Made.
	made func(ref string, locale model.LocaleID) []state.UnitState
	// kept says when an edition with no file is kept in the workspace home;
	// nil for a service that writes every edition to its file (Materialize).
	kept *keptPolicy

	once  sync.Once
	index *projectChangeIndex
	err   error
}

// projectChangeIndex is what the recipe declares, by project-relative path.
type projectChangeIndex struct {
	// sources are the files the recipe claims as content.
	sources map[string]project.ResolvedFile
	// byTarget maps a translation's file to the source and the locale it
	// holds.
	byTarget map[string]targetOfSource
}

type targetOfSource struct {
	source string
	locale model.LocaleID
}

func (a *App) newProjectLayout(opts ChangeServiceOptions) (*projectChangeLayout, error) {
	proj, err := project.LoadWithOptions(opts.Project, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	pctx := project.NewProjectContext(proj, opts.Project)
	return &projectChangeLayout{
		app: a, root: pctx.ProjectDir, proj: proj, pctx: pctx, format: opts.Format, target: opts.TargetLocale,
		source:     model.LocaleID(ResolveSourceLocale(string(opts.SourceLocale), proj.Defaults.SourceLanguage)),
		enc:        ResolveEncodingName(opts.Encoding, proj.Defaults.Encoding),
		writerHook: opts.WriterHook, made: opts.Made,
	}, nil
}

// load expands the recipe's content once, for a reference that names no
// source file.
func (l *projectChangeLayout) load() (*projectChangeIndex, error) {
	l.once.Do(func() {
		ix := &projectChangeIndex{sources: map[string]project.ResolvedFile{}, byTarget: map[string]targetOfSource{}}
		files, err := l.pctx.ResolveContent(l.app.FormatReg)
		if err != nil {
			l.err = err
			return
		}
		for _, rf := range files {
			if rf.CommentsOnly() {
				continue
			}
			src := filepath.ToSlash(rf.Relative)
			ix.sources[src] = rf
			for loc, u := range l.editionUnits(rf) {
				ix.byTarget[filepath.ToSlash(u.DisplayPath)] = targetOfSource{source: src, locale: loc}
			}
		}
		l.index = ix
	})
	return l.index, l.err
}

// sourceFile resolves ref as a source file the recipe claims for its values,
// without expanding any pattern.
func (l *projectChangeLayout) sourceFile(ref string) (project.ResolvedFile, bool) {
	return claimedSource(l.app.FormatReg, l.pctx, ref)
}

// claimedSource resolves rel, a project-relative path, as the recipe claims
// it: the file, and true when an item claims its values. The format is the
// item's, or the one detection finds from the file's content, as
// ResolveContent finds it. Detection reads the file through the project
// root, so a file reached through a link out of the project is not read.
func claimedSource(reg *registry.FormatRegistry, pctx *project.ProjectContext, rel string) (project.ResolvedFile, bool) {
	files := pctx.ResolvePaths(reg, []string{rel}, func(rel string) (io.ReadSeeker, error) {
		return rootpath.OpenRegular(pctx.ProjectDir, filepath.Join(pctx.ProjectDir, filepath.FromSlash(rel)))
	})
	if len(files) != 1 || files[0].CommentsOnly() {
		return project.ResolvedFile{}, false
	}
	return files[0], true
}

// editionUnits is the file of each translation of rf the recipe declares,
// by language: its target languages, and its frozen languages, whose files a
// pull writes from the translations the server holds. A target in another
// format than its source is a conversion, and no edition of the source can be
// written through it.
func (l *projectChangeLayout) editionUnits(rf project.ResolvedFile) map[model.LocaleID]VerifyUnit {
	out := map[model.LocaleID]VerifyUnit{}
	if rf.Item == nil {
		return out
	}
	for _, u := range l.app.unitsOfFileIn(l.proj, l.root, rf, l.editionLocales(rf), "") {
		if u.TargetFormat == "" {
			continue
		}
		out[model.NormalizeLocale(model.LocaleID(u.Locale))] = u
	}
	return out
}

// editionLocales are the languages editionUnits lists.
func (l *projectChangeLayout) editionLocales(rf project.ResolvedFile) []model.LocaleID {
	locales := rf.Item.ResolvedTargetLanguages(nil, l.proj.Defaults)
	for _, loc := range l.proj.Defaults.ResolvedFrozenLanguages() {
		if !slices.Contains(locales, loc) {
			locales = append(locales, loc)
		}
	}
	return locales
}

// leftOutEditions says why a language of rf is not among units, where the file
// its target names holds another language (targetLanguages.refuse).
func (l *projectChangeLayout) leftOutEditions(rf project.ResolvedFile, units map[model.LocaleID]VerifyUnit) map[model.LocaleID]string {
	left := map[model.LocaleID]string{}
	if rf.Item == nil || rf.Item.Target == "" {
		return left
	}
	languages := l.app.targetLanguagesOf(l.proj, l.root, rf)
	for _, loc := range l.editionLocales(rf) {
		if _, ok := units[model.NormalizeLocale(loc)]; ok {
			continue
		}
		path := expandTargetTemplate(rf.Item.Path, rf.Item.Base, rf.Item.Target, rf.Relative, string(loc), l.root, l.proj.Defaults.LocaleFormat)
		if path == "" {
			continue
		}
		if err := languages.refuse(path, loc); err != nil {
			left[model.NormalizeLocale(loc)] = err.Error()
		}
	}
	return left
}

// mayNameTranslation reports whether ref, a project-relative slash-separated
// path, can be the file of a translation proj keeps: some item's target,
// filled for one of its languages, can spell it (project.TargetMayName).
// False means translationFile finds no translation at ref.
func mayNameTranslation(proj *project.KapiProject, ref string) bool {
	for i := range proj.Collections {
		for _, item := range proj.Collections[i].EffectiveItems() {
			if item.Target == "" {
				continue
			}
			for _, loc := range item.ResolvedTargetLanguages(nil, proj.Defaults) {
				if project.TargetMayName(project.ResolvePathPatternIn(item.Target, string(loc), proj.Defaults.LocaleFormat), ref) {
					return true
				}
			}
		}
	}
	return false
}

// translationFile finds the source and the language of the translation
// whose file ref names.
func (l *projectChangeLayout) translationFile(ref string) (targetOfSource, bool, error) {
	ix, err := l.load()
	if err != nil {
		return targetOfSource{}, false, err
	}
	t, ok := ix.byTarget[ref]
	return t, ok, nil
}

func (l *projectChangeLayout) Locate(ctx context.Context, doc string) (filehome.Doc, error) {
	ref, path, entry, err := filehome.ResolvePath(l.root, doc)
	if err != nil {
		// The file of a translation not written yet still names its edition.
		t, ok, lerr := l.translationFile(cleanRef(doc))
		if lerr != nil {
			return filehome.Doc{}, lerr
		}
		if ok {
			return l.editionDoc(ctx, t)
		}
		return filehome.Doc{}, err
	}
	if entry != "" {
		// An archive member is read with the project's configuration of the
		// member's format.
		name := l.format
		if name == "" {
			if name, err = l.app.detectChangeFormat(l.root, path, entry, l.plainText); err != nil {
				return filehome.Doc{}, err
			}
		}
		return filehome.Doc{Ref: ref, Path: path, Entry: entry, Format: l.app.formatBinding(name, l.formatConfig(name, "", nil), l.enc),
			SourceLocale: l.source, Encoding: l.enc, Editions: l.app.editionsOf(name), TargetLocale: l.app.targetOf(name, l.target)}, nil
	}
	if rf, ok := l.sourceFile(ref); ok {
		return l.sourceDoc(ctx, ref, rf), nil
	}
	t, ok, err := l.translationFile(ref)
	if err != nil {
		return filehome.Doc{}, err
	}
	if ok {
		return l.editionDoc(ctx, t)
	}
	// A file in the project the recipe does not claim: read as detection
	// finds it, with the project's defaults for its format.
	name := l.format
	if name == "" {
		if name = l.pctx.DetectFormat(l.app.FormatReg, path); name == "" {
			if name, err = l.app.detectChangeFormat(l.root, path, "", l.plainText); err != nil {
				return filehome.Doc{}, err
			}
		}
	}
	return filehome.Doc{Ref: ref, Path: path, Format: l.app.formatBinding(name, l.formatConfig(name, "", nil), l.enc),
		SourceLocale: l.source, Encoding: l.enc, Editions: l.app.editionsOf(name), TargetLocale: l.app.targetOf(name, l.target)}, nil
}

// heldLocale is the target language a bilingual file at rel holds: the one
// the file declares (declaredLanguages), else the project's only target
// language, else the one a directory or the name of the file names
// (locales/nb/messages.po, po/nb.po). A declared language that is a target
// language in another spelling (nb-NO for nb) is that target, and it goes
// before one that is none. Empty when none says.
func heldLocale(rel string, declared, langs []model.LocaleID) model.LocaleID {
	for _, d := range declared {
		for _, loc := range langs {
			if format.SameLanguage(loc, d) {
				return model.NormalizeLocale(loc)
			}
		}
	}
	if len(declared) > 0 {
		return model.NormalizeLocale(declared[0])
	}
	if len(langs) == 1 {
		return model.NormalizeLocale(langs[0])
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if n := len(parts); n > 0 {
		parts[n-1] = strings.TrimSuffix(parts[n-1], filepath.Ext(parts[n-1]))
	}
	var held model.LocaleID
	for _, loc := range langs {
		norm := model.NormalizeLocale(loc)
		for _, p := range parts {
			if model.NormalizeLocale(model.LocaleID(p)) != norm {
				continue
			}
			if held != "" && held != norm {
				return ""
			}
			held = norm
		}
	}
	return held
}

// declaredLanguages are the languages a bilingual file of format name at path
// names for its translations (App.translationLanguagesIn), without source, and
// none for a file that can't be read, which the read of the file reports.
func (a *App) declaredLanguages(root, name, path string, source model.LocaleID) []model.LocaleID {
	named, _, _ := a.translationLanguagesIn(root, path, name)
	return slices.DeleteFunc(slices.Clone(named), func(l model.LocaleID) bool { return format.SameLanguage(l, source) })
}

// formatConfig is the configuration a reader and writer of format name take
// in the project: the project's defaults for the format, and the content
// item's own configuration when the item binds that format (bound). A format
// that --format puts in place of the item's takes the defaults alone, because
// the item's configuration is written for another reader. A preset that --format
// sets applies over both.
func (l *projectChangeLayout) formatConfig(name, bound string, item *project.ContentItem) map[string]any {
	reg := func(n string) string { return preset.ParseFormatRef(n).RegistryName() }
	if item != nil && reg(name) != reg(bound) {
		item = nil
	}
	cfg := mergedFormatConfig(l.proj, reg(name), item)
	if name == l.format {
		return l.app.underPreset(cfg, name)
	}
	return cfg
}

// hooked is b with the layout's writer hook given every writer b opens.
func (l *projectChangeLayout) hooked(b filehome.Binding) filehome.Binding {
	if l.writerHook == nil || b.NewWriter == nil {
		return b
	}
	open := b.NewWriter
	b.NewWriter = func() (format.DataFormatWriter, error) {
		w, err := open()
		if err == nil {
			l.writerHook(w)
		}
		return w, err
	}
	return b
}

// sourceDoc is a source file the recipe claims, with the file of each of its
// translations. A translation whose file does not exist yet lives in the
// workspace home while the workspace keeps it, and one in a file that exists does
// so for the blocks that the workspace home has in place of the file (keptPolicy).
func (l *projectChangeLayout) sourceDoc(ctx context.Context, ref string, rf project.ResolvedFile) filehome.Doc {
	name := rf.Format
	if l.format != "" {
		name = l.format
	}
	d := filehome.Doc{
		Ref: ref, Path: rf.Path,
		Format:       l.hooked(l.app.formatBinding(name, l.formatConfig(name, rf.Format, rf.Item), l.enc)),
		SourceLocale: l.source, Encoding: l.enc, Editions: l.app.editionsOf(name), TargetLocale: l.app.targetOf(name, l.target),
	}
	targets := l.editionUnits(rf)
	left := l.leftOutEditions(rf, targets)
	d.NoEditionFile = func(k model.EditionKey) string {
		if rf.Item != nil && rf.Item.Target == "" {
			return "its collection has no target, so its translations have no file. Add a target to the collection in kapi.yaml"
		}
		return left[model.NormalizeLocale(k.Locale)]
	}
	switch {
	case len(targets)+len(left) > 0 && d.Editions == change.EditionsInFile:
		// A bilingual source (a PO catalog or template, an XLIFF file, a
		// Qt Linguist or string catalog) whose translations the recipe
		// writes to files of their own keeps them there. The French of
		// po/en.po is po/fr.po's, read and written in that file. The
		// source catalog's own msgstr holds no edition. Every surface
		// reads it the same way, whatever target language it was told.
		d.Editions, d.TargetLocale = change.EditionsPerFile, l.ownTarget(rf, targets)
	case d.Editions == change.EditionsInFile && d.TargetLocale == "" && rf.Item != nil:
		// A bilingual file that keeps its translation in it holds the
		// language it declares or one of the project's target languages,
		// which a read lists without being told it.
		d.TargetLocale = heldLocale(rf.Relative, l.app.declaredLanguages(l.root, name, rf.Path, l.source),
			rf.Item.ResolvedTargetLanguages(nil, l.proj.Defaults))
	}
	d.EditionFile = func(k model.EditionKey) (filehome.EditionFile, bool) {
		if k.Tone != "" || k.Channel != "" {
			return filehome.EditionFile{}, false
		}
		u, ok := targets[model.NormalizeLocale(k.Locale)]
		if !ok {
			return filehome.EditionFile{}, false
		}
		path := filepath.Join(l.root, u.DisplayPath)
		file := TranslatedFile{Root: l.root, Source: rf.Path, Path: path, Format: u.TargetFormat, Locale: k.Locale}
		var made func() []state.UnitState
		if l.made != nil {
			made = func() []state.UnitState { return l.made(ref, k.Locale) }
		}
		out := filehome.EditionFile{
			Ref:          filepath.ToSlash(u.DisplayPath),
			Path:         path,
			Format:       l.app.formatBinding(u.TargetFormat, u.TargetConfig, l.enc),
			Bilingual:    l.app.editionsOf(u.TargetFormat) == change.EditionsInFile,
			Multilingual: l.app.holdsEveryLanguage(registry.FormatID(preset.ParseFormatRef(u.TargetFormat).RegistryName())),
			Pairs:        l.app.editionPairs(file, l.source, l.app.formatBinding(u.TargetFormat, nil, "").Name == d.Format.Name, made),
		}
		var beside bool
		if out.Kept, beside = l.kept.keeps(ctx, ref, k.Canonical(), path); beside {
			out.Apart = l.app.besideFile(file)
		}
		return out, true
	}
	for loc, u := range targets {
		path := filepath.Join(l.root, u.DisplayPath)
		_, err := statIn(l.root, path)
		if err == nil || (l.kept != nil && l.kept.keeper.holds(ctx, ref, model.EditionKey{Locale: loc})) {
			d.Derived = append(d.Derived, model.EditionKey{Locale: loc})
		}
	}
	slices.SortFunc(d.Derived, func(a, b model.EditionKey) int { return strings.Compare(string(a.Locale), string(b.Locale)) })
	return d
}

// ownTarget is the language whose target is rf itself, a file kapi reads the
// original from and writes the translation to. Empty when each target is a file
// of its own, and for a format that holds every language, whose file names the
// language of each translation.
func (l *projectChangeLayout) ownTarget(rf project.ResolvedFile, targets map[model.LocaleID]VerifyUnit) model.LocaleID {
	for loc, u := range targets {
		if samePath(filepath.Join(l.root, u.DisplayPath), rf.Path) &&
			!l.app.holdsEveryLanguage(registry.FormatID(preset.ParseFormatRef(u.TargetFormat).RegistryName())) {
			return loc
		}
	}
	return ""
}

// editionDoc is the source a translation's file holds an edition of, with
// that edition named.
func (l *projectChangeLayout) editionDoc(ctx context.Context, t targetOfSource) (filehome.Doc, error) {
	rf, ok := l.index.sources[t.source]
	if !ok {
		return filehome.Doc{}, &change.Error{Code: change.CodeNotFound, Field: "at/doc", Message: "no document " + t.source}
	}
	d := l.sourceDoc(ctx, t.source, rf)
	k := model.EditionKey{Locale: t.locale}
	d.Edition = &k
	return d, nil
}

// resolveAnywhere resolves doc, a path relative to root that leads out of
// it, for a command line outside a project. cause is the refusal
// filehome.ResolvePath gave; anything but a reference that left root is
// returned as it was. The file's own directory becomes the root the path is
// resolved under, and the reference keeps the spelling doc gave, cleaned.
func resolveAnywhere(root, doc string, cause error) (ref, path, entry string, err error) {
	var ce *change.Error
	if !errors.As(cause, &ce) || ce.Code != change.CodeInvalid || doc == "" {
		return "", "", "", cause
	}
	file, member := doc, ""
	for i := range len(doc) {
		if doc[i] == '!' && i+1 < len(doc) && container.IsContainerPath(doc[:i]) {
			file, member = doc[:i], doc[i+1:]
			break
		}
	}
	abs := filepath.Clean(filepath.FromSlash(file))
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, abs)
	}
	inner := filepath.Base(abs)
	if member != "" {
		inner += "!" + member
	}
	if _, path, entry, err = filehome.ResolvePath(filepath.Dir(abs), inner); err != nil {
		return "", "", "", err
	}
	ref = filepath.ToSlash(filepath.Clean(filepath.FromSlash(file)))
	if entry != "" {
		ref += "!" + entry
	}
	return ref, path, entry, nil
}

// cleanRef is a reference as a project-relative, slash-separated path.
func cleanRef(doc string) string {
	return filepath.ToSlash(filepath.Clean(filepath.FromSlash(doc)))
}

// changeAssets applies decide and the asset operations through the host
// functions kapi apply and the review queue use.
type changeAssets struct {
	app    *App
	recipe string
	// scope is set on the copy Batch returns: what the change set's decisions
	// share, read once.
	scope *reviewScope
	batch bool
}

var _ change.AssetBatcher = (*changeAssets)(nil)

// Batch returns the Assets one change set's decisions are applied through,
// which share one reviewScope, and the function that releases it.
func (c *changeAssets) Batch(ctx context.Context) (change.Assets, func(context.Context) *change.Error) {
	b := &changeAssets{app: c.app, recipe: c.recipe, batch: true}
	return b, func(ctx context.Context) *change.Error {
		defer b.scope.close()
		if err := b.scope.flush(ctx); err != nil {
			return &change.Error{Code: change.CodeInvalid, Message: fmt.Sprintf("record the decisions: %v", err)}
		}
		return nil
	}
}

// reviewScope returns the batch's scope, opened on first use, or a scope of
// its own for an Assets applied outside a batch, which the caller closes.
func (c *changeAssets) reviewScope(ctx context.Context, batched bool) (*reviewScope, error) {
	if !batched {
		return c.app.newReviewScope(ctx, c.recipe, "")
	}
	if c.scope == nil {
		scope, err := c.app.newReviewScope(ctx, c.recipe, "")
		if err != nil {
			return nil, err
		}
		scope.batch = true
		c.scope = scope
	}
	return c.scope, nil
}

// flushDecisions records the decisions the batch holds before an operation
// that writes the ledger or the stores another way, so the change set's
// operations land in the order it gives them.
func (c *changeAssets) flushDecisions(ctx context.Context) *change.Error {
	if err := c.scope.flush(ctx); err != nil {
		return &change.Error{Code: change.CodeInvalid, Message: fmt.Sprintf("record the decisions: %v", err)}
	}
	return nil
}

// assetEntry is the kapi apply entry an asset operation lands as.
func assetEntry(set *change.Set, op change.Op) (changeEntry, *change.Error) {
	var evidence []optypes.Evidence
	if set != nil {
		for _, e := range set.Evidence {
			evidence = append(evidence, optypes.Evidence{Path: e.Path, Unit: e.Block, Quote: e.Quote, URL: e.URL})
		}
	}
	switch body := op.Body.(type) {
	case *change.Term:
		if body.Action != "upsert" {
			return changeEntry{}, &change.Error{Code: change.CodeUnsupported, Field: "action", Capability: "term." + body.Action,
				Message: fmt.Sprintf("a term is written with upsert; %s is not supported", body.Action)}
		}
		return changeEntry{Kind: kindTerm, Op: "upsert", Term: body.Term, Locale: body.Locale, Status: body.Status,
			Replacement: body.Replacement, Replaces: body.Replaces, DoNotTranslate: body.DoNotTranslate,
			Advisory: body.Advisory, Competitor: body.Competitor, Evidence: evidence}, nil
	case *change.Memory:
		if body.Action != "add" {
			return changeEntry{}, &change.Error{Code: change.CodeUnsupported, Field: "action", Capability: "memory." + body.Action,
				Message: fmt.Sprintf("a content-memory pair is written with add; %s is not supported", body.Action)}
		}
		return changeEntry{Kind: kindMemory, Op: "add", Source: body.From.Text, Target: body.To.Text,
			SourceLocale: body.From.Edition, TargetLocale: body.To.Edition, Evidence: evidence}, nil
	case *change.Recipe:
		return changeEntry{Kind: kindRecipe, Op: "set", Path: body.Path, Value: body.Value}, nil
	}
	return changeEntry{}, &change.Error{Code: change.CodeInvalid, Message: fmt.Sprintf("%s is not an asset operation", op.Kind)}
}

// whoOf is the actor an asset entry is applied as, and the note its record
// carries: the change set's own, or what applied it.
func whoOf(actor change.Actor, set *change.Set) changeActor {
	note := "applied through the change service"
	if set != nil && set.Note != "" {
		note = set.Note
	}
	return changeActor{Actor: contextActorOf(actor), Note: note}
}

// AssetFiles names the file a recipe operation writes: the project's recipe.
// The change service takes its lock with the documents' locks.
func (c *changeAssets) AssetFiles(op change.Op) []string {
	if op.Kind == change.KindRecipe && c.recipe != "" {
		return []string{c.recipe}
	}
	return nil
}

func (c *changeAssets) Prepare(ctx context.Context, actor change.Actor, op change.Op, target *change.DecisionTarget) *change.Error {
	if op.Kind == change.KindDecide {
		return c.prepareDecision(actor, op, target)
	}
	if c.recipe == "" {
		return &change.Error{Code: change.CodeUnsupported, Capability: string(op.Kind),
			Message: fmt.Sprintf("%s writes to a project's stores; there is no kapi project here", op.Kind)}
	}
	e, err := assetEntry(nil, op)
	if err != nil {
		return err
	}
	if refusal, refused := actorRefusal(whoOf(actor, nil), e); refused {
		return &change.Error{Code: change.CodeNotPermitted, Message: refusal.Detail}
	}
	switch e.Kind {
	case kindTerm:
		if strings.TrimSpace(e.Term) == "" {
			return &change.Error{Code: change.CodeInvalid, Field: "term", Message: "the term is empty"}
		}
	case kindMemory:
		if strings.TrimSpace(e.Source) == "" || strings.TrimSpace(e.Target) == "" || e.TargetLocale == "" {
			return &change.Error{Code: change.CodeInvalid, Field: "to", Message: "a content-memory pair needs both texts and the edition it translates to"}
		}
	case kindRecipe:
		if e.Path == "" {
			return &change.Error{Code: change.CodeInvalid, Field: "path", Message: "the field of kapi.yaml is empty"}
		}
	}
	return nil
}

func (c *changeAssets) Apply(ctx context.Context, actor change.Actor, set *change.Set, op change.Op, target *change.DecisionTarget) (change.OpStatus, *change.Error) {
	if op.Kind == change.KindDecide {
		return c.applyDecision(ctx, actor, set, op, target)
	}
	if err := c.flushDecisions(ctx); err != nil {
		return "", err
	}
	e, cerr := assetEntry(set, op)
	if cerr != nil {
		return "", cerr
	}
	res := c.app.applyRecordedAssetEntry(ctx, projectCommand(ctx, "change", c.recipe), whoOf(actor, set), e)
	switch res.Status {
	case "applied":
		return change.OpApplied, nil
	case "skipped":
		return change.OpUnchanged, nil
	}
	return "", &change.Error{Code: change.CodeInvalid, Message: res.Detail}
}

// prepareDecision checks a decision before anything is written: who may make
// it, and whether the host records it.
func (c *changeAssets) prepareDecision(actor change.Actor, op change.Op, target *change.DecisionTarget) *change.Error {
	body := op.Body.(*change.Decide)
	if c.recipe == "" {
		return &change.Error{Code: change.CodeUnsupported, Capability: "decide",
			Message: "a review decision is recorded in a project; there is no kapi project here"}
	}
	if actor.Kind != change.ActorPerson && body.Outcome != change.OutcomePrereview {
		return &change.Error{Code: change.CodeNotPermitted,
			Message: "an agent records a pre-review (decide with prereview), never a decision; a person decides"}
	}
	if target == nil {
		return &change.Error{Code: change.CodeNotFound, Message: "the decision has no edition"}
	}
	if target.Role != change.RoleAuthoritative && target.Rev == model.AbsentRevision {
		return &change.Error{Code: change.CodeNotFound, Field: "at/edition",
			Message: fmt.Sprintf("block %s has no %s edition to decide on, in its file or in the workspace home", target.Ref.Block, editionText(target.Ref.Edition))}
	}
	if body.Outcome == change.OutcomePrereview && body.Score == nil {
		return &change.Error{Code: change.CodeInvalid, Field: "score",
			Message: "a pre-review includes the score it gives, from 0 to 100"}
	}
	switch {
	case body.Outcome == change.OutcomeWithdraw:
		return &change.Error{Code: change.CodeUnsupported, Capability: "decide.withdraw", Message: "withdrawing a decision is not recorded by this host"}
	case target.Role == change.RoleAuthoritative && body.Outcome != change.OutcomeEstablish:
		return &change.Error{Code: change.CodeUnsupported, Capability: "decide." + string(body.Outcome),
			Message: "the document's own edition is approved by a person; it takes no other decision"}
	}
	return nil
}

// applyDecision records a decision on the edition it binds to, through the
// review queue's functions. The decision binds to the content the change set
// landed, which the service read under the commit lock (target.Text and
// target.SourceText): a write that reaches the file after it makes the
// decision stale, and never takes it over.
func (c *changeAssets) applyDecision(ctx context.Context, actor change.Actor, set *change.Set, op change.Op, target *change.DecisionTarget) (change.OpStatus, *change.Error) {
	body := op.Body.(*change.Decide)
	a := c.app
	if target.Role == change.RoleAuthoritative || body.Outcome == change.OutcomePrereview {
		// These write the ledger themselves, after the decisions before them.
		if err := c.flushDecisions(ctx); err != nil {
			return "", err
		}
	}
	if target.Role == change.RoleAuthoritative {
		wording := sourceWording{text: target.Text, rev: target.Rev}
		changed, err := a.approveSourceUnit(ctx, c.recipe, "", SourceUnitRef{File: filepath.FromSlash(target.Doc.Doc), Key: target.Ref.Block}, &wording)
		return decisionOutcome(changed, err)
	}
	// The decision binds to the edition as its home holds it: its file, or
	// the workspace home for a parked draft no file carries yet.
	decided := &decidedContent{source: target.SourceText, sourceRev: target.SourceRev, target: target.Text, targetRev: target.Rev}
	file := target.Place.File
	if file == "" {
		file = target.Doc.Doc
	}
	locale := string(target.Ref.Edition.Locale)
	ref := ReviewUnitRef{File: filepath.FromSlash(file), Key: target.Ref.Block, Locale: locale}
	if body.Outcome != change.OutcomePrereview {
		// The same refusal, in the same words, as the platform's change
		// route: a decision the platform would refuse never reaches a push.
		note := ""
		if set != nil {
			note = set.Note
		}
		if err := venue.CheckDecisionInput(note, body.Reasons); err != nil {
			return "", &change.Error{Code: change.CodeInvalid, Field: err.Field, Message: err.Message}
		}
	}
	switch body.Outcome {
	case change.OutcomePrereview:
		review := state.AIReview{Model: reviewerName(actor), At: nowRFC3339(), TargetHash: targetHash(decided.target), Revision: decided.targetRev}
		if body.Score != nil {
			review.Score = *body.Score
		}
		for _, r := range body.Reasons {
			review.Findings = append(review.Findings, state.AIReviewFinding{Message: r})
		}
		n, err := a.RecordAIReviews(ctx, c.recipe, "", locale, ref.File, map[string]state.AIReview{ref.Key: review})
		if err == nil && n == 0 {
			// The review queue holds no unit at this edition, so the
			// pre-review has nothing to annotate.
			return "", &change.Error{Code: change.CodeNotFound, Field: "at",
				Message: fmt.Sprintf("the review queue contains no %s translation of block %s in %s to record a pre-review on", locale, ref.Key, file)}
		}
		return decisionOutcome(n > 0, err)
	}
	verdict, note := ReviewDecisionApproved, ""
	if body.Outcome == change.OutcomeReject {
		verdict = ReviewDecisionRejected
		if set != nil {
			note = set.Note
		}
	}
	a.InitRegistries()
	batched := c.batch
	scope, err := c.reviewScope(ctx, batched)
	if err != nil {
		return decisionOutcome(false, err)
	}
	if !batched {
		defer scope.close()
	}
	changed, err := a.applyReviewDecision(ctx, scope, ref, verdict, note, venue.NormalizeReasons(body.Reasons), actor.AgentHost, decided)
	return decisionOutcome(changed, err)
}

// reviewerName is the name a pre-review is recorded under, which the review
// queue shows beside its score: agent/<client> for an agent, and the sender's
// own name for anyone else.
func reviewerName(actor change.Actor) string {
	if actor.Kind != change.ActorAgent {
		return actor.Name
	}
	if actor.Name == "" {
		return "agent"
	}
	return "agent/" + actor.Name
}

func decisionOutcome(changed bool, err error) (change.OpStatus, *change.Error) {
	if err != nil {
		return "", &change.Error{Code: change.CodeInvalid, Message: err.Error()}
	}
	if !changed {
		return change.OpUnchanged, nil
	}
	return change.OpApplied, nil
}
