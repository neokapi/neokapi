package backend

// What the checks and the context say of one content file, for the page that
// shows it as a document: its blocks in file order with the findings on each,
// and the rules that hold there.
//
// The blocks and findings are a checks run over that file alone (runChecks),
// and the rules are the answer `kapi context <path>` prints (ContextAt). A fix
// is the finding's own change operation (check.Fix), applied through the
// change service as the person at the keyboard, so the format's writer keeps
// the rest of the file as it was.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/screens"
)

// readerRead is one read of a file, with the fixes its findings carry.
type readerRead struct {
	dto *screentypes.ReaderFileDTO
	// fixes maps a finding's id to its fix, kapi.change/v1 JSON; order lists
	// the fixable findings in file order.
	fixes map[string]string
	order []string
	// from maps a fixable finding's id to the words its fix replaces.
	from map[string]string
	// run is the checks run over the file the read was drawn from.
	run *CheckRunResult
}

// ReaderFile reads one content file of the project a tab holds. It answers with
// the file's blocks, with what a checks run over the file finds in each, in the
// source and in every translation. With them come the rules that hold there for
// text in the source language. relPath is project-relative, or absolute inside
// the project. A file the project keeps a translation in is refused: the source
// is what is read.
//
// The findings take the file's place in the last run over the project, so the
// counts on Home and the Checks page follow what a person does in a document.
func (a *App) ReaderFile(tabID, relPath string) (*screentypes.ReaderFileDTO, error) {
	r, err := a.readerRead(tabID, relPath)
	if err != nil {
		return nil, err
	}
	a.recordChecked(tabID, r)
	return r.dto, nil
}

// ReaderRules is what the context answer for a content file holds for text in
// one language.
type ReaderRules struct {
	Rules []screentypes.ReaderRuleDTO `json:"rules"`
	// RulesTotal counts the rules that hold, also those the answer leaves out.
	RulesTotal int `json:"rules_total"`
	// Attention says what could not be read, so that the list may be short.
	Attention []string `json:"attention"`
}

// ReaderRules reads the rules that hold in a content file for text in
// language. It checks nothing: the findings are the same whichever language
// the page of a document shows (ReaderFile), and checking a file takes many
// times as long as reading its rules.
func (a *App) ReaderRules(tabID, relPath, language string) (*ReaderRules, error) {
	loc, err := requireLocale(language)
	if err != nil {
		return nil, err
	}
	op, err := a.readerProject(tabID)
	if err != nil {
		return nil, err
	}
	rel, err := readerPath(op, relPath)
	if err != nil {
		return nil, err
	}
	return a.readerRulesAt(tabID, rel, string(loc))
}

// readerRulesAt is ReaderRules for rel, a file inside the project.
func (a *App) readerRulesAt(tabID, rel, language string) (*ReaderRules, error) {
	answer, err := a.ContextAt(tabID, rel, language, host.DefaultContextTermsLimit)
	if err != nil {
		return nil, fmt.Errorf("read the rules for %s: %w", rel, err)
	}
	out := &ReaderRules{Attention: append([]string{}, answer.Unanswered...)}
	out.Rules, out.RulesTotal = readerRules(answer)
	return out, nil
}

// recordChecked puts what r found in the place of its file in the last checks
// run over the project. The read ran the file's checks in every target
// language the whole-project run checks. A read whose checks could not run
// found nothing out, and leaves the last run as it is.
func (a *App) recordChecked(tabID string, r *readerRead) {
	if r.run.Verdict == string(check.VerdictDidNotRun) && r.run.DidNotRunCause != string(check.CauseNothingToCheck) {
		return
	}
	if op := a.getOpenProject(tabID); op != nil {
		op.replaceCheckedFile(r.dto.Abs, r.run)
	}
}

// FixFile applies every fix the file's findings carry as one change set and
// answers with the file read again. A fix the service refuses is set aside
// with its reason, and the rest are applied without it.
func (a *App) FixFile(tabID, relPath string) (*screentypes.ReaderFileDTO, error) {
	a.actionUsed("fix_file")
	r, err := a.readerRead(tabID, relPath)
	if err != nil {
		return nil, err
	}
	if len(r.order) == 0 {
		return r.dto, nil
	}
	return a.applyReaderFixes(tabID, relPath, r)
}

// applyReaderFixes applies the fixes of r as one change set through
// host.ApplyDocFixes, the function behind kapi fix: a fix the change service
// refuses is set aside with its reason and the rest land without it. It answers
// with the file read again.
func (a *App) applyReaderFixes(tabID, relPath string, r *readerRead) (*screentypes.ReaderFileDTO, error) {
	ctx, cancel := context.WithTimeout(context.Background(), changeTimeout)
	defer cancel()
	svc, err := a.changeServiceFor(ctx, tabID, nil)
	if err != nil {
		return nil, err
	}
	fixes := make([]host.DocFix, 0, len(r.order))
	for _, id := range r.order {
		var op change.Op
		if err := json.Unmarshal([]byte(r.fixes[id]), &op); err != nil {
			return nil, fmt.Errorf("read the fix for %s: %w", id, err)
		}
		// A fix is addressed to the source's own edition of this file. One
		// addressed anywhere else is not this page's to send.
		if op.At.Doc != r.dto.Path || !op.At.Edition.IsZero() {
			return nil, fmt.Errorf("the fix for %s is addressed to %s, not to the source of %s", id, op.At.Doc, r.dto.Path)
		}
		fixes = append(fixes, host.DocFix{ID: id, Op: op, From: r.from[id]})
	}
	var recipe string
	if op := a.getOpenProject(tabID); op != nil {
		recipe = op.Path
	}
	res, err := a.hostEngine().ApplyDocFixes(ctx, host.DocFixRequest{
		Service: svc, Actor: optypes.Actor{Kind: optypes.ActorPerson}, Recipe: recipe,
		Note: fmt.Sprintf("Fix %d in %s", len(fixes), r.dto.Path), File: r.dto.Abs, Fixes: fixes,
	})
	if err != nil {
		return nil, err
	}
	refused := make([]screentypes.ReaderRefusalDTO, 0, len(res.Refused))
	for _, rf := range res.Refused {
		refused = append(refused, screentypes.ReaderRefusalDTO{FindingID: rf.ID, Reason: rf.Message()})
	}

	out, err := a.readerRead(tabID, relPath)
	if err != nil {
		return nil, err
	}
	a.recordChecked(tabID, out)
	out.dto.Refused = append(out.dto.Refused, refused...)
	return out.dto, nil
}

// readerProject is the project whose files a tab reads.
func (a *App) readerProject(tabID string) (*openProject, error) {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	if op.contextOnly || op.Project == nil || op.Path == "" {
		return nil, errors.New("the tab has no kapi.yaml on disk")
	}
	return op, nil
}

// readerPath is relPath as the project names it: relative to its root, with
// slashes. A path outside the project is refused.
func readerPath(op *openProject, relPath string) (string, error) {
	name := strings.TrimSpace(relPath)
	// The Checks page names a file by its absolute path; one inside the
	// project reads as the project-relative path it is.
	if filepath.IsAbs(name) {
		if inner, rerr := filepath.Rel(filepath.Dir(op.Path), name); rerr == nil {
			name = inner
		}
	}
	rel := path.Clean(filepath.ToSlash(name))
	if rel == "." || rel == "" || strings.HasPrefix(rel, "../") || path.IsAbs(rel) {
		return "", fmt.Errorf("%q is not a file in the project", relPath)
	}
	return rel, nil
}

// readerRead reads relPath, checks it, and reads the rules for its source text.
func (a *App) readerRead(tabID, relPath string) (*readerRead, error) {
	op, err := a.readerProject(tabID)
	if err != nil {
		return nil, err
	}
	rel, err := readerPath(op, relPath)
	if err != nil {
		return nil, err
	}
	rf, err := a.readerSource(tabID, op, rel)
	if err != nil {
		return nil, err
	}

	targets, err := canonicalLocales(localeStrings(op.Project.Defaults.TargetLanguages))
	if err != nil {
		return nil, err
	}
	var blocks []*model.Block
	res, err := a.runChecks(tabID, ProjectFilter{Languages: targets}, checkScope{file: rel, blocks: &blocks})
	if err != nil {
		return nil, err
	}
	var findings []DesktopFinding
	for _, f := range res.Files {
		if f.Path == rf.Path {
			findings = append(findings, f.Findings...)
		}
	}

	out := &readerRead{
		dto: &screentypes.ReaderFileDTO{
			Path:     rel,
			Abs:      rf.Path,
			Format:   rf.Format,
			Blocks:   make([]screentypes.ReaderBlockDTO, 0, len(blocks)),
			Document: []screentypes.ReaderFindingDTO{},
			Findings: len(findings),
			Verdict:  res.Verdict,
			Refused:  []screentypes.ReaderRefusalDTO{},
		},
		fixes: map[string]string{},
		run:   res,
	}
	out.place(blocks, findings)

	rules, err := a.readerRulesAt(tabID, rel, string(op.Project.Defaults.SourceLanguage))
	if err != nil {
		return nil, err
	}
	out.dto.Rules, out.dto.RulesTotal, out.dto.Attention = rules.Rules, rules.RulesTotal, rules.Attention
	return out, nil
}

// readerSource finds the content file rel names among the files the recipe
// declares. A translation the recipe keeps is refused by name: the findings
// and the fixes are the source's, and the context answer for the file names the
// source it is an edition of, as `kapi context <path>` does.
func (a *App) readerSource(tabID string, op *openProject, rel string) (project.ResolvedFile, error) {
	pctx := project.NewProjectContext(op.Project, op.Path)
	resolved, err := pctx.ResolveContent(a.formatReg)
	if err != nil {
		return project.ResolvedFile{}, fmt.Errorf("resolve content: %w", err)
	}
	for _, rf := range resolved {
		if filepath.ToSlash(rf.Relative) != rel {
			continue
		}
		// A file declared for its comments holds no block a document shows:
		// its findings sit on comments, which the preview shows by line.
		if rf.CommentsOnly() {
			return project.ResolvedFile{}, fmt.Errorf("%s is read for its comments alone, which a document does not show", rel)
		}
		return rf, nil
	}
	if ans, aerr := a.ContextAt(tabID, rel, "", 1); aerr == nil && ans.EditionOf != nil {
		return project.ResolvedFile{}, fmt.Errorf("%s is the %s translation of %s: its findings are read with the source",
			rel, ans.EditionOf.Edition, ans.EditionOf.Source)
	}
	return project.ResolvedFile{}, fmt.Errorf("%s is not one of the project's content files", rel)
}

// place sets each finding on the block it names, in the order the run
// reported them, and keeps each one's fix (screens.PlaceFindings).
func (r *readerRead) place(blocks []*model.Block, findings []DesktopFinding) {
	checked := make([]screens.CheckedFinding, len(findings))
	for i, df := range findings {
		checked[i] = checkedFinding(df)
	}
	p := screens.PlaceFindings(blocks, checked)
	r.dto.Blocks, r.dto.Document, r.dto.Fixable = p.Blocks, p.Document, p.Fixable
	r.fixes, r.order, r.from = p.Fixes, p.Order, p.From
}

// checkedFinding is a desktop finding as a document places it.
func checkedFinding(df DesktopFinding) screens.CheckedFinding {
	return screens.CheckedFinding{
		BlockID: df.BlockID, Field: df.Field, Locale: df.Locale, Check: df.Check,
		Category: df.Category, Rule: df.Rule, OriginalText: df.OriginalText, Message: df.Message,
		Replacement: df.Replacement, Term: df.Term, Fails: df.Fails, Suggested: df.Suggested,
		Position: df.Position, Fix: df.Fix,
	}
}

// readerLabel is the line under a finding (screens.ReaderLabel).
func readerLabel(df DesktopFinding) string { return screens.ReaderLabel(checkedFinding(df)) }

// spellingKey folds a form to compare spellings (screens.SpellingKey).
func spellingKey(form string) string { return screens.SpellingKey(form) }

// readerRules turns the context answer for a file into the margin's rows, in
// the order `kapi context <path>` prints it. The voice comes first, then what
// to say and what not, and the wordings a rule elsewhere leaves correct here.
// The notes established at the file follow, and last the suggestions not
// already stated as a rule.
func readerRules(ans *host.ContextAnswer) ([]screentypes.ReaderRuleDTO, int) {
	out := []screentypes.ReaderRuleDTO{}
	if ans == nil {
		return out, 0
	}
	if row, ok := screens.ReaderToneRule(ans.VoiceParts); ok {
		out = append(out, row)
	}
	avoided := map[string]bool{}
	said := map[string]bool{}
	for _, rule := range ans.Rules {
		for _, n := range rule.Not {
			avoided[host.FoldWording(n)] = true
		}
		said[host.FoldWording(rule.Say)] = true
		out = append(out, screens.ReaderWordRule(rulesview.WordRule{
			Say: rule.Say, Also: rule.Also, Not: rule.Not, Note: rule.Note, Locale: rule.Locale, From: rule.From, Advisory: rule.Advisory,
		}))
	}
	for _, e := range ans.Elsewhere {
		out = append(out, screentypes.ReaderRuleDTO{
			Kind:   "keep",
			Rule:   strings.Join(e.Keep, ", ") + ", not " + e.Instead,
			Status: "established",
			From:   strings.Join(e.HeldIn, ", "),
		})
	}
	for _, n := range ans.EstablishedNotes {
		out = append(out, screentypes.ReaderRuleDTO{Kind: "note", Rule: n.Text, Status: n.Status, By: n.SuggestedBy, At: n.At})
	}
	for _, s := range ans.Suggestions {
		if s.Kind != "note" && avoided[host.FoldWording(s.Term)] &&
			(s.Replacement == "" || said[host.FoldWording(s.Replacement)]) {
			continue
		}
		row := screentypes.ReaderRuleDTO{Status: s.Status, By: s.SuggestedBy, At: s.At}
		switch {
		case s.Kind == "note":
			row.Kind, row.Rule = "note", s.Text
		case s.Sentence != "":
			row.Kind, row.Rule = "word", strings.TrimSuffix(s.Sentence, ".")
		case s.Term == "":
			row.Kind, row.Rule = "word", s.Replacement
		case s.Replacement != "" && s.Replacement != s.Term:
			row.Kind = "word"
			if spellingKey(s.Replacement) == spellingKey(s.Term) {
				row.Kind = "name"
			}
			row.Rule = s.Replacement + ", not " + strings.Join(append([]string{s.Term}, s.Forms...), ", ")
		default:
			row.Kind, row.Rule = "word", "Avoid "+strings.Join(append([]string{s.Term}, s.Forms...), ", ")
		}
		out = append(out, row)
	}
	total := len(out)
	if ans.RulesTotal > len(ans.Rules) {
		total += ans.RulesTotal - len(ans.Rules)
	}
	return out, total
}
