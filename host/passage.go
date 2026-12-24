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
	"github.com/neokapi/neokapi/core/project"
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
	decided := &decidedDocuments{
		Source: &passage.Documents{Service: svc, Describe: layout.describe},
		ledger: a.changeHistory(layout.root),
	}
	r := &passage.Reader{
		Source:  decided,
		Markers: []passage.Marker{&checkMarks{app: a, recipe: recipe, layout: layout}, decided},
		Keyed:   func(format string) bool { return a.FormatReg.NamesBlocksByKey(registry.FormatID(format)) },
	}
	return r.Read(ctx, q)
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

// decidedDocuments are the documents of a checkout with the decisions on the
// translation a passage shows, which the project's ledger holds. The review
// queue goes by the same decisions: once the translation or its source has
// changed, the passage shows an undecided translation, and the queue has it
// back.
type decidedDocuments struct {
	passage.Source
	// ledger is nil outside a project, where nothing is decided.
	ledger *blockHistory
	// on is the decision on each block of the last stretch that has one.
	on map[string]state.UnitState
}

// Stretch reads the blocks q asks for and says which of their translations a
// reviewer has decided on. A rejected one has left the review queue, so no
// reviewer has anything to decide about it.
func (d *decidedDocuments) Stretch(ctx context.Context, q passage.Query) (*passage.Stretch, error) {
	st, err := d.Source.Stretch(ctx, q)
	if err != nil {
		return nil, err
	}
	d.on = map[string]state.UnitState{}
	shown := q.Edition
	if shown.IsZero() {
		shown = st.Edition
	}
	if shown.IsZero() || d.ledger == nil {
		return st, nil
	}
	states := &documentStates{ctx: ctx, h: d.ledger, doc: change.DocInfo{Doc: st.Document.Doc}}
	for i := range st.Blocks {
		b := &st.Blocks[i]
		if !b.Translatable {
			continue
		}
		u, ok := states.decision(b.Block, shown)
		if !ok {
			continue
		}
		if u.Status == model.TargetStatusEstablished {
			b.Status = string(u.Status)
		} else {
			b.Rejected, b.AwaitsDraft = true, true
		}
		d.on[change.BlockKey(b.Block)] = u
	}
	return st, nil
}

// Kinds is the one kind the ledger holds.
func (*decidedDocuments) Kinds() []passage.MarkKind {
	return []passage.MarkKind{passage.MarkDecision}
}

// Marks are the decisions on the translations of the last stretch.
func (d *decidedDocuments) Marks(_ context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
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
				// term-check reports a missed term by a sentence alone, and
				// termMarks has it on its words.
				if at := d.Location.Block; asked[at] && d.Rule != termCheckRule {
					out = append(out, check.TranslationMarks(at, q.Edition, []check.Diagnostic{d})...)
				}
			}
		}
	}
	return out, nil
}

// termMarks are the terms q's blocks use that their translation has to render,
// and the places it does, by the rules `kapi check` holds the translation to.
// There are none where the passage shows the document's own edition.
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
	rules, err := m.app.gateTermRules(projectCommand(ctx, "passage", m.recipe), declared, string(source), string(loc),
		m.app.governancePointIn(nil, m.layout.root, rf.Path))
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
		overlays := coretools.TermCheckOverlays(cfg, b.SourceRuns(), e.Runs)
		out = append(out, passage.TermMarks(change.BlockKey(b.Block), q.Edition, written && len(e.Runs) > 0, overlays)...)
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
