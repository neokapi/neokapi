package host

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/picture"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/state"
	coretools "github.com/neokapi/neokapi/core/tools"
)

// Passage reads a place in a document of the project at recipe: the text
// around it, how it can be drawn, and what is recorded about each part
// (kapi.passage/v1). The documents are read through the change service, so a
// passage shows a block as an edit of it would find it.
//
// What a check finds is gathered by running the check `kapi check` runs, over
// the one document, for the marks of its kinds that q asks for. A kind nothing
// here gathers is in the answer's Unread. A refusal is a *change.Error.
//
// A check holds the App it runs on, so a surface that reads passages while it
// checks gives each its own App.
func (a *App) Passage(ctx context.Context, recipe string, q passage.Request) (*passage.Passage, error) {
	opts := ChangeServiceOptions{Project: recipe, Origin: "passage", Unchecked: true}
	layout, err := a.newProjectLayout(opts)
	if err != nil {
		return nil, err
	}
	if !q.Ref.Edition.IsZero() {
		opts.TargetLocale = SoleTargetLocale([]model.EditionKey{q.Ref.Edition}, layout.source)
	}
	svc, err := a.ChangeService(ctx, opts)
	if err != nil {
		return nil, err
	}
	decided := &decisions{app: a, layout: layout}
	r := &passage.Reader{
		Source:  &passage.Documents{Service: svc, Describe: layout.describe, Stand: decided.stand},
		Markers: []passage.Marker{&checkMarks{app: a, recipe: recipe, layout: layout}, decided},
		Keyed:   func(format string) bool { return a.FormatReg.NamesBlocksByKey(registry.FormatID(format)) },
	}
	return r.Read(ctx, q)
}

// Picture reads a picture that a document of the project at recipe shows, by the id
// a passage gives it (passage.Picture.ID). It is read from the document's own file,
// and nothing is loaded from anywhere else. A picture that is not drawn is refused
// with a *change.Error.
func (a *App) Picture(ctx context.Context, recipe, doc, id string) (*picture.Image, error) {
	svc, err := a.ChangeService(ctx, ChangeServiceOptions{Project: recipe, Origin: "passage", Unchecked: true})
	if err != nil {
		return nil, err
	}
	return svc.Picture(ctx, doc, id)
}

// describe says what the recipe knows of the document at ref: the collection
// that claims it, the language it is written in, and the languages it is
// translated into. A document the recipe does not claim is named by its
// reference alone.
func (l *projectChangeLayout) describe(_ context.Context, ref string) (passage.Document, []model.EditionKey, error) {
	doc := passage.Document{Doc: ref}
	rf, ok := l.sourceFile(ref)
	if !ok {
		return doc, nil, nil
	}
	doc.Collection, doc.Format = rf.Collection, rf.Format
	doc.Language = string(l.source)
	units := l.editionUnits(rf)
	writes := make([]model.EditionKey, 0, len(units))
	for loc := range units {
		writes = append(writes, model.Variant(loc))
	}
	return doc, writes, nil
}

// decisions are the decisions on the translations of one document of a
// checkout, which the project's ledger holds. The review queue goes by the same
// decisions: once the translation or its source has changed, the passage shows
// an undecided translation, and the queue has it back.
type decisions struct {
	app    *App
	layout *projectChangeLayout
	// doc and locale say what records are about.
	doc     string
	locale  model.LocaleID
	records DocumentRecords
	// on is the decision on each block that has one, by its key.
	on map[string]state.UnitState
}

// stand says what a reviewer decided on the edition of b (passage.Documents).
// A rejected one has left the review queue, so no reviewer has anything to
// decide about it.
func (d *decisions) stand(ctx context.Context, doc string, b *passage.Block, edition model.EditionKey) {
	if !b.Translatable || edition.Canonical() != model.Variant(edition.Locale).Canonical() {
		return
	}
	if d.on == nil || d.doc != doc || d.locale != edition.Locale {
		d.doc, d.locale, d.on = doc, edition.Locale, map[string]state.UnitState{}
		d.records = d.read(ctx)
	}
	u, ok := d.records.Of(change.BlockKey(b.Block))
	if !ok {
		return
	}
	e, decided := decisionEntry(u)
	read := state.ReadTarget(b.Block, edition.Locale, model.LocaleID(d.app.SourceLocale()))
	if !decided || e.approvesUnknown() || !e.blessesTarget(read) || e.gradeBasis(read) == basisStale {
		return
	}
	if u.Status == model.TargetStatusEstablished {
		b.Status = string(u.Status)
	} else {
		b.Rejected, b.AwaitsDraft = true, true
	}
	d.on[change.BlockKey(b.Block)] = u
}

// read reads the decisions on the document's translations, each by the name
// its text has now. A project with no store holds none.
func (d *decisions) read(ctx context.Context) DocumentRecords {
	root := d.layout.root
	db := d.app.existingProjectDB(ctx, root)
	if db == nil {
		return DocumentRecords{}
	}
	scope := d.doc
	if !reconcile.IsDocumentKey(scope) {
		scope = d.app.documentIndexOrEmpty(ctx, root).Key(d.doc)
	}
	// Which decision is about which text is settled over the whole document,
	// and the passage holds a part of it.
	var blocks []*model.Block
	if rf, ok := d.layout.sourceFile(d.doc); ok {
		if u, ok := d.layout.editionUnits(rf)[model.NormalizeLocale(d.locale)]; ok {
			if read, _, err := d.app.bilingualBlocks(ctx, u); err == nil {
				blocks = read
			}
		}
	}
	records, err := d.app.translationRecords(ctx, db.Work(), root, scope, blocks, d.locale)
	if err != nil {
		return DocumentRecords{}
	}
	return records
}

// Kinds is the one kind the ledger holds.
func (*decisions) Kinds() []passage.MarkKind {
	return []passage.MarkKind{passage.MarkDecision}
}

// Marks are the decisions on the translations of q's blocks.
func (d *decisions) Marks(_ context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	var out []passage.Mark
	for _, b := range q.Blocks {
		key := change.BlockKey(b.Block)
		u, ok := d.on[key]
		if !ok {
			continue
		}
		decision, title := ReviewDecisionApproved, "Approved"
		if u.Status == model.TargetStatusDraft {
			decision, title = ReviewDecisionRejected, "Rejected"
		}
		said, _ := u.Decision.Said()
		if note, _, _ := strings.Cut(strings.TrimSpace(said), "\n"); note != "" {
			title += ": " + note
		}
		at := change.Ref{Block: key, Edition: q.Edition}
		out = append(out, passage.Mark{
			Kind: passage.MarkDecision, ID: at.String(), Ref: passage.Address{Ref: at}, State: decision, Title: title,
			Reasons: u.Decision.Reasons, By: u.Decision.By, At: u.Decision.At,
		})
	}
	return out, nil
}

// checkMarks marks a passage with what the check of its document finds: the
// words its terms say to avoid, what its voice says of the wording, and every
// other finding.
type checkMarks struct {
	app    *App
	recipe string
	layout *projectChangeLayout
}

// Kinds are the marks a check raises (check.PassageMarks).
func (m *checkMarks) Kinds() []passage.MarkKind {
	return []passage.MarkKind{passage.MarkTerm, passage.MarkFinding, passage.MarkVoice}
}

// Marks checks the document q's blocks are from, and its translation when the
// passage shows one.
func (m *checkMarks) Marks(ctx context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	doc := q.Document.Doc
	rf, ok := m.layout.sourceFile(doc)
	if !ok {
		return nil, fmt.Errorf("check %s: it is not one of the project's content files", doc)
	}
	file := ProjectCheckFileRef{Path: rf.Path}
	if path := m.targetPath(rf, q.Edition.Locale); path != "" {
		file.Targets = []ProjectCheckTargetRef{{Locale: string(q.Edition.Locale), Path: path}}
	}
	root := m.layout.root
	var run ProjectCheck
	err := m.app.WithDocumentCache(root, func() error {
		var err error
		run, err = m.app.ComputeProjectCheck(ctx, ProjectCheckRequest{
			Recipe: m.recipe, Root: root, SourceLang: string(m.layout.source), Files: []ProjectCheckFileRef{file},
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	// A run that did not do its work found nothing, which is not the same as
	// finding that nothing is wrong. A document with no content did have its
	// properties, the only blocks a passage of it can show, checked.
	if run.Report.Verdict == check.VerdictDidNotRun && run.Report.DidNotRunCause != check.CauseNothingToCheck {
		return nil, fmt.Errorf("check %s: %s", doc, strings.Join(run.Report.DidNotRun, "; "))
	}

	asked := make(map[string]bool, len(q.Blocks))
	for _, b := range q.Blocks {
		asked[change.BlockKey(b.Block)] = true
	}
	out, err := m.termMarks(ctx, rf, q)
	if err != nil {
		return nil, err
	}
	for _, f := range run.Files {
		for _, d := range f.Findings {
			if at := d.Location.Block; asked[at] && d.Location.CommentSHA256 == "" {
				out = append(out, check.PassageMarks(change.Ref{Block: at}, []check.Diagnostic{d})...)
			}
		}
		for _, t := range f.Targets {
			if model.NormalizeLocale(model.LocaleID(t.Locale)) != model.NormalizeLocale(q.Edition.Locale) {
				continue
			}
			for _, d := range t.Findings {
				// The findings of the terms have no position, and termMarks
				// has a mark for each on its words.
				if at := d.Location.Block; asked[at] && d.Check != termCheckFamily {
					out = append(out, check.TranslationMarks(at, q.Edition, []check.Diagnostic{d})...)
				}
			}
		}
	}
	return out, nil
}

// termMarks are the terms q's blocks use that their translation has to render,
// the places it does, and the words it is to avoid, by the rules `kapi check`
// applies to the translation. There are none where the passage shows the
// document's own edition.
func (m *checkMarks) termMarks(ctx context.Context, rf project.ResolvedFile, q passage.MarkQuery) ([]passage.Mark, error) {
	source := m.layout.source
	loc := SoleTargetLocale([]model.EditionKey{q.Edition}, source)
	if loc == "" {
		return nil, nil
	}
	declared, err := declaredTermRules(m.layout.proj, m.layout.root)
	if err != nil {
		return nil, err
	}
	cmd, point := projectCommand(ctx, "passage", m.recipe), m.app.governancePointIn(nil, m.layout.root, rf.Path)
	rules, err := m.app.gateTermRules(cmd, declared, string(source), string(loc), point)
	if err != nil {
		return nil, err
	}
	store, err := m.app.projectTermsAt(ctx, cmd, point, rf.Path)
	if err != nil {
		return nil, err
	}
	words, err := coretools.NewAvoidedWords(ctx, store, source, loc)
	if err != nil {
		return nil, err
	}
	cfg := &coretools.TermCheckConfig{TermRules: rules, SourceLocale: source, TargetLocale: loc}
	var out []passage.Mark
	for _, b := range q.Blocks {
		e, written := b.Edition(q.Edition)
		if !b.Translatable {
			continue
		}
		avoided, err := words.Findings(ctx, b.SourceRuns(), e.Runs)
		if err != nil {
			return nil, err
		}
		key := change.BlockKey(b.Block)
		overlays := coretools.TermCheckOverlaysBeside(cfg, b.SourceRuns(), e.Runs, avoided)
		out = append(out, passage.TermMarks(key, q.Edition, written && len(e.Runs) > 0, overlays)...)
		for _, f := range avoided {
			d := check.DiagnosticFrom(f, termCheckFamily, check.Location{})
			out = append(out, check.PassageMarks(change.Ref{Block: key, Edition: q.Edition}, []check.Diagnostic{d})...)
		}
	}
	return out, nil
}

// targetPath is the file of rf's translation into locale, and empty for one
// the recipe names no file for.
func (m *checkMarks) targetPath(rf project.ResolvedFile, locale model.LocaleID) string {
	u, ok := m.layout.editionUnits(rf)[model.NormalizeLocale(locale)]
	if !ok {
		return ""
	}
	if filepath.IsAbs(u.TargetPath) {
		return u.TargetPath
	}
	return filepath.Join(m.layout.root, u.TargetPath)
}
