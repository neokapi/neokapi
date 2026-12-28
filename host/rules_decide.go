package host

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/termtext"
)

// Deciding about suggestions, as `kapi rules` asks a person.
//
// core/rulesview builds the questions and fills in their counts. This file
// reads what it needs: the recipe, the operation log as the person reading
// sees it, and one read of the project's source, made before the first
// question. Every answer is the ContextReviewRequest `kapi context review`
// records its decisions with.

// The kinds of decision a person is asked about.
const (
	RuleDecisionName         = rulesview.DecisionName
	RuleDecisionWord         = rulesview.DecisionWord
	RuleDecisionNote         = rulesview.DecisionNote
	RuleDecisionMemory       = rulesview.DecisionMemory
	RuleDecisionVoice        = rulesview.DecisionVoice
	RuleDecisionDisagreement = rulesview.DecisionDisagreement
)

// RulesDecideView is every suggestion waiting for a person, as questions.
type RulesDecideView struct {
	Project   string         `json:"project"`
	Decisions []RuleDecision `json:"decisions"`
	// Counts are the rules listing's counts, for the line a project with
	// nothing to decide prints.
	Counts RulesCounts `json:"counts"`
	// Hint is the command that files suggestions from the patterns in the
	// files, for a project with none waiting.
	Hint string `json:"hint,omitempty"`

	st     *rulesState
	blocks []rulesview.Block
	// stamp names the source the blocks were read from: each file's path,
	// size and modification time, and the recipe's.
	stamp string
	// taken reports a form that is a word of the terms or of a question already
	// (rulesview.TakenForms).
	taken func(form string) bool
}

// RuleDecision is one question.
type RuleDecision struct {
	// ID names the suggestion, and Short is the form a person types. A
	// disagreement has no id of its own: each option carries its side's.
	ID    string `json:"id,omitempty"`
	Short string `json:"short,omitempty"`
	Kind  string `json:"kind"`
	// Question is what the person is asked.
	Question string `json:"question"`
	// Reason says what a disagreement is about.
	Reason string `json:"reason,omitempty"`
	// Sentence is the suggestion as a sentence.
	Sentence string `json:"sentence"`
	// Options are the forms of a name, or the sides of a disagreement.
	// Chosen is the option a keep takes unless the person picks another: the
	// form the suggestion names, or the side the files use most.
	Options []RuleOption `json:"options,omitempty"`
	Chosen  int          `json:"chosen"`
	// Uncounted marks a question whose project's source was not read for the
	// counts. A project on this machine is always counted.
	Uncounted bool `json:"uncounted,omitempty"`
	// Consequence says what keeping it does, for a decision with no options,
	// and Reported where a check then reports it.
	Consequence string             `json:"consequence,omitempty"`
	Reported    rulesview.Reported `json:"reported"`
	// Also is the other forms of the words the rule avoids, with what keeping
	// the rule with them does. Consequence is for the words alone.
	Also *rulesview.Offer `json:"also,omitempty"`
	// Seen is where the suggestion was seen. SeenAt is its place in the
	// project's source as it is now, and SeenLost why there is none.
	Seen     *optypes.Evidence `json:"seen,omitempty"`
	SeenAt   *passage.Address  `json:"seen_at,omitempty"`
	SeenLost rulesview.Lost    `json:"seen_lost,omitempty"`
	// Applies is where a kept rule holds.
	Applies string `json:"applies"`
	// SuggestedBy names who suggested it.
	SuggestedBy string `json:"suggested_by,omitempty"`
	// Times is how often they suggested it and LastAt when last, for a
	// suggestion said more than once. One answer settles all of them.
	Times  int       `json:"times,omitempty"`
	LastAt time.Time `json:"last_at,omitzero"`
	// Voice is what accepting a suggested edit of a voice changes.
	Voice *rulesview.VoiceQuestion `json:"voice,omitempty"`

	others     []string
	subject    optypes.Subject
	scope      contextop.Scope
	recordedBy optypes.Actor
}

// RuleOption is one answer to a question.
type RuleOption struct {
	// Form is one wording of a name; ID and Short name one side of a
	// disagreement, and Sentence states it.
	Form     string `json:"form,omitempty"`
	ID       string `json:"id,omitempty"`
	Short    string `json:"short,omitempty"`
	Sentence string `json:"sentence,omitempty"`
	// Blocks and Files count where the project's source writes the form, or
	// the wording the side says to use.
	Blocks int `json:"blocks"`
	Files  int `json:"files"`
	// Consequence says what keeping this option does, and Reported where a
	// check then reports it.
	Consequence string             `json:"consequence"`
	Reported    rulesview.Reported `json:"reported"`
	// Also is the other forms of the words this option avoids.
	Also *rulesview.Offer `json:"also,omitempty"`

	others     []string
	subject    optypes.Subject
	scope      contextop.Scope
	recordedBy optypes.Actor
}

// DecideRules reads the suggestions waiting in a project as questions. It
// records nothing.
func (a *App) DecideRules(ctx context.Context, req RulesRequest) (*RulesDecideView, error) {
	st, err := a.rulesState(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	return a.decideView(ctx, st, req.WithCounts, true, req.Reuse)
}

// decideView reads the questions. With counted false it reads no block of the
// project's source, so no option counts its uses and none states what keeping
// it does: what recording an answer needs, and no more. reuse is a view read
// earlier whose blocks are counted again while the source is unchanged.
func (a *App) decideView(ctx context.Context, st *rulesState, withCounts, counted bool, reuse *RulesDecideView) (*RulesDecideView, error) {
	digest, err := a.digestModel(ctx, ContextDigestRequest{Project: st.recipe})
	if err != nil {
		return nil, err
	}
	v := &RulesDecideView{Project: string(st.key), Decisions: []RuleDecision{}, st: st}

	questions := rulesview.Questions(digest, st.records)
	if counted {
		if len(rulesview.PossibleForms(questions, st.language)) > 0 {
			concepts, cerr := a.projectConcepts(st.cmd, project.GovernancePoint{})
			if cerr != nil {
				return nil, cerr
			}
			v.taken = rulesview.TakenForms(concepts, questions)
		}
		if wanted := rulesview.BlocksWanted(questions); wanted != nil {
			v.blocks, v.stamp = a.ruleBlocks(ctx, st, wanted, reuse)
		}
	}
	counter := v.counter(questions...)
	for i := range questions {
		if counted {
			counter.Fill(&questions[i])
		}
		v.Decisions = append(v.Decisions, ruleDecisionFrom(questions[i]))
	}

	if len(v.Decisions) == 0 || withCounts {
		listing, lerr := a.listRules(ctx, st)
		if lerr != nil {
			return nil, lerr
		}
		v.Counts = listing.Counts
	}
	if len(v.Decisions) == 0 {
		v.Hint = "kapi context suggest"
	}
	return v, nil
}

// Consequence states what a keep does that the question does not state itself:
// one with a form to write that the person typed, or with some of the forms
// that were offered (rulesview.Counter.Consequence).
func (v *RulesDecideView) Consequence(d RuleDecision, option int, form string, forms []profile.FormOffer) rulesview.Kept {
	question := d.Model()
	return v.counter(question).Consequence(question, option, form, forms)
}

// counter counts for some questions over the blocks the view read, where its
// project's scopes apply.
func (v *RulesDecideView) counter(questions ...rulesview.Decision) rulesview.Counter {
	source := rulesview.SourceOf(rulesview.WantedBy(questions), v.blocks)
	return rulesview.Counter{Space: v.st.space, Applies: v.st.applies, Source: source, Language: v.st.language, Taken: v.taken}
}

// ruleDecisionFrom converts a question from the model's shape.
func ruleDecisionFrom(d rulesview.Decision) RuleDecision {
	out := RuleDecision{
		ID: d.ID, Short: d.Short, Kind: d.Kind, Question: d.Question, Reason: d.Reason,
		Sentence: d.Sentence, Chosen: d.Chosen,
		Uncounted: d.Uncounted, Consequence: d.Consequence, Reported: d.Reported, Also: d.Also,
		Seen: d.Seen, SeenAt: d.SeenAt, SeenLost: d.SeenLost,
		Applies: d.Applies, SuggestedBy: d.SuggestedBy,
		Times: d.Times, LastAt: d.LastAt, Voice: d.Voice,
		others: d.Others, subject: d.Subject, scope: d.Scope, recordedBy: d.RecordedBy,
	}
	for _, o := range d.Options {
		out.Options = append(out.Options, RuleOption{
			Form: o.Form, ID: o.ID, Short: o.Short, Sentence: o.Sentence,
			Blocks: o.Blocks, Files: o.Files, Consequence: o.Consequence, Reported: o.Reported, Also: o.Also,
			others: o.Others, subject: o.Subject, scope: o.Scope, recordedBy: o.RecordedBy,
		})
	}
	return out
}

// Model converts a question to the shape core/rulesview holds it in, which
// host/screens shapes for a screen.
func (d RuleDecision) Model() rulesview.Decision {
	out := rulesview.Decision{
		ID: d.ID, Short: d.Short, Kind: d.Kind, Question: d.Question, Reason: d.Reason,
		Sentence: d.Sentence, Chosen: d.Chosen,
		Uncounted: d.Uncounted, Consequence: d.Consequence, Reported: d.Reported, Also: d.Also,
		Seen: d.Seen, SeenAt: d.SeenAt, SeenLost: d.SeenLost,
		Applies: d.Applies, SuggestedBy: d.SuggestedBy,
		Times: d.Times, LastAt: d.LastAt, Voice: d.Voice,
		Others: d.others, Subject: d.subject, Scope: d.scope, RecordedBy: d.recordedBy,
	}
	for _, o := range d.Options {
		out.Options = append(out.Options, rulesview.Option{
			Form: o.Form, ID: o.ID, Short: o.Short, Sentence: o.Sentence,
			Blocks: o.Blocks, Files: o.Files, Consequence: o.Consequence, Reported: o.Reported, Also: o.Also,
			Others: o.others, Subject: o.subject, Scope: o.scope, RecordedBy: o.recordedBy,
		})
	}
	return out
}

// ruleBlocks reads the blocks of the project's source files that wanted names,
// once, with the coordinates of the point each file sits at, and the stamp of
// what it read. When reuse read the same files and neither they nor the recipe
// have changed since, its blocks are returned without reading a file. A file that
// will not read is left out: a count is advice, and not worth failing the
// question over.
func (a *App) ruleBlocks(ctx context.Context, st *rulesState, wanted func(string) bool, reuse *RulesDecideView) ([]rulesview.Block, string) {
	a.InitRegistries()
	pctx := project.NewProjectContext(st.proj, st.recipe)
	resolved, err := pctx.ResolveContent(a.FormatReg)
	if err != nil {
		return nil, ""
	}
	resolved = slices.DeleteFunc(resolved, func(rf project.ResolvedFile) bool { return !wanted(filepath.ToSlash(rf.Relative)) })
	stamp := sourceStamp(st.root, st.recipe, resolved)
	if reuse != nil && reuse.st != nil && reuse.st.key == st.key && reuse.stamp == stamp {
		return reuse.blocks, stamp
	}
	formats, err := a.newCheckFormats(st.cmd)
	if err != nil {
		return nil, ""
	}
	var out []rulesview.Block
	read := map[string]bool{}
	for _, rf := range resolved {
		if read[rf.Path] {
			continue
		}
		read[rf.Path] = true
		rel := filepath.ToSlash(rf.Relative)
		_, _, coordinates, perr := governedPoint(st.proj, project.GovernancePoint{Path: rel, At: st.at})
		if perr != nil {
			continue
		}
		name, cfg := formats.forFile(a, rf.Path)
		blocks, berr := a.readBlocksAs(ctx, st.root, rf.Path, name, cfg, a.SourceLocale())
		if berr != nil {
			continue
		}
		for _, b := range blocks {
			out = append(out, rulesview.Block{Path: rel, Coordinates: coordinates, Text: b.SourceText(), Doc: rel, Key: change.BlockKey(b), Name: b.Name})
		}
	}
	return out, stamp
}

// sourceStamp names the source a count reads: the recipe and each resolved
// file beneath root, by path, size and modification time. Two stamps are
// equal while no file has been added, removed or written.
func sourceStamp(root, recipe string, resolved []project.ResolvedFile) string {
	var b strings.Builder
	line := func(path string) {
		b.WriteString(path)
		if info, err := statInProject(root, path); err == nil {
			fmt.Fprintf(&b, "\t%d\t%d", info.Size(), info.ModTime().UnixNano())
		}
		b.WriteByte('\n')
	}
	line(recipe)
	for _, rf := range resolved {
		line(rf.Path)
	}
	return b.String()
}

// KeepRequest is the decision that keeps option (an index into Options, -1
// for none) or, when form is set, the name as a form the person typed. forms is
// the answer about the other forms the question showed with it.
func (d RuleDecision) KeepRequest(option int, form string, forms rulesview.FormAnswer) ContextReviewRequest {
	about := func(id string) map[string]rulesview.FormAnswer {
		if len(forms.Forms) == 0 && !forms.Exact {
			return nil
		}
		return map[string]rulesview.FormAnswer{id: forms}
	}
	if d.Kind == RuleDecisionDisagreement {
		if option < 0 || option >= len(d.Options) {
			option = d.Chosen
		}
		return ContextReviewRequest{Choose: d.Options[option].ID, Forms: about(d.Options[option].ID)}
	}
	req := ContextReviewRequest{Keep: []string{d.ID}, Forms: about(d.ID)}
	if d.Voice != nil {
		req.Revision = d.Voice.Revision
	}
	if form == "" && option >= 0 && option < len(d.Options) {
		form = d.Options[option].Form
	}
	if rule, ok := d.subject.Rule(); ok && form != "" && form != rule.Replacement {
		req.Replacement = form
	}
	return req
}

// DropRequest is the decision that sets the suggestion aside, every side of a
// disagreement included.
func (d RuleDecision) DropRequest() ContextReviewRequest {
	if d.Kind != RuleDecisionDisagreement {
		return ContextReviewRequest{Drop: []string{d.ID}}
	}
	ids := make([]string, len(d.Options))
	for i, o := range d.Options {
		ids[i] = o.ID
	}
	return ContextReviewRequest{Drop: ids}
}

// RecordedBy is who suggested what the question is about: the suggestion's
// actor, or the first side's for a disagreement.
func (d RuleDecision) RecordedBy() optypes.Actor { return d.recordedBy }

// RecordedBy is who suggested the side an option stands for. An option that is
// a form of a name has none of its own.
func (o RuleOption) RecordedBy() optypes.Actor { return o.recordedBy }

// Label is the wording a question is about, for a list that shows each
// question on one line. For a name it is the form the suggestion says to
// write, and for a word rule the wording it avoids, which both sides of a
// disagreement share. A content-memory pair gives its source, and a note its
// prose.
func (d RuleDecision) Label() string { return d.Model().Label() }

// Avoided counts the wordings a word rule's check reports: the term and its
// other forms. A question about anything else counts none.
func (d RuleDecision) Avoided() int { return d.Model().Avoided() }

// Find returns the question id belongs to, and the option it names: id is a
// suggestion's own, one side's of a disagreement, or that of a record that says
// the same as either. The option is -1 for a suggestion's own id.
func (v *RulesDecideView) Find(id string) (RuleDecision, int, bool) {
	id = v.st.waiting.ID(id)
	for _, d := range v.Decisions {
		if id != "" && d.ID == id {
			return d, -1, true
		}
		for i, o := range d.Options {
			if id != "" && o.ID == id {
				return d, i, true
			}
		}
	}
	return RuleDecision{}, -1, false
}

// The answers a person gives to a question, as RuleDecideRequest.Action
// names them. Not a rule is a drop.
const (
	RuleAnswerKeep  = "keep"
	RuleAnswerDrop  = "drop"
	RuleAnswerLater = "later"
)

// RuleDecideRequest is one answer to one question, for a surface that asks
// the questions `kapi rules` asks and records each answer as it is given.
type RuleDecideRequest struct {
	// Actor is who is answering. An empty Kind is a command line, where the
	// environment answers (host/contextactor.go).
	Actor optypes.Actor
	// Project is the recipe path.
	Project string
	// ID names the suggestion, or for a disagreement the side a keep chooses.
	ID string
	// Answer is RuleAnswerKeep, RuleAnswerDrop or RuleAnswerLater.
	Answer string
	// Form is the form a kept name says to write: one of the options, or one
	// the person typed. Empty keeps the form the suggestion names.
	Form string
	// Forms is the answer about the other forms the question offered: the ones
	// the person was shown and accepted. The zero answer keeps the words alone.
	Forms rulesview.FormAnswer
	// Revision is the revision of a change to a voice that a keep accepts, as
	// the question carried it (rulesview.VoiceQuestion).
	Revision string
	Note     string
}

// RuleDecideResult is what one answer recorded: the review round a keep or a
// drop is, or the suggestions a later leaves waiting.
type RuleDecideResult struct {
	Answer string               `json:"answer"`
	Review *ContextReviewResult `json:"review,omitempty"`
	Later  []string             `json:"later,omitempty"`
}

// DecideRule records one answer to one question: a keep, a not a rule or a
// later, through the calls `kapi rules` makes for k, n and l (KeepRequest,
// DropRequest and LeaveRulesForLater). It reads the questions again first,
// without counting uses, so an answer to a suggestion decided meanwhile is
// refused rather than recorded twice.
func (a *App) DecideRule(ctx context.Context, req RuleDecideRequest) (RuleDecideResult, error) {
	out := RuleDecideResult{Answer: req.Answer}
	st, err := a.rulesState(ctx, req.Project)
	if err != nil {
		return out, err
	}
	v, err := a.decideView(ctx, st, false, false, nil)
	if err != nil {
		return out, err
	}
	d, option, ok := v.Find(req.ID)
	if !ok {
		return out, fmt.Errorf("no suggestion %s waits for a decision", contextop.ShortID(req.ID))
	}
	var review ContextReviewRequest
	switch req.Answer {
	case RuleAnswerKeep:
		if d.Voice != nil {
			if err := d.Voice.Shown(req.Revision); err != nil {
				return out, err
			}
		}
		review = d.KeepRequest(option, req.Form, req.Forms)
	case RuleAnswerDrop:
		review = d.DropRequest()
	case RuleAnswerLater:
		ids := []string{d.ID}
		if d.Kind == RuleDecisionDisagreement {
			ids = ids[:0]
			for _, o := range d.Options {
				ids = append(ids, o.ID)
			}
		}
		later, lerr := a.LeaveRulesForLater(ctx, req.Project, ids)
		out.Later = later.Later
		return out, lerr
	default:
		return out, fmt.Errorf("answer %q is none of keep, drop and later", req.Answer)
	}
	review.Actor, review.Project, review.Note = req.Actor, req.Project, req.Note
	res, err := a.DecideContextReview(ctx, review)
	out.Review = &res
	return out, err
}

// FormatText lists every question without asking it: what a terminal-less
// `kapi rules` prints, with the id each decision takes.
func (v *RulesDecideView) FormatText(w io.Writer) error {
	if len(v.Decisions) == 0 {
		_, err := fmt.Fprintf(w, "No suggestions to decide. %s.\nFind some in the files with: %s\n", v.Counts.Line(), v.Hint)
		return err
	}
	for i, d := range v.Decisions {
		if _, err := fmt.Fprintf(w, "\n[%d/%d] ", i+1, len(v.Decisions)); err != nil {
			return err
		}
		if err := d.Write(w, d.Chosen); err != nil {
			return err
		}
	}
	line := "\nDecide with: kapi rules --keep <id>, --drop <id> or --later <id>"
	if slices.ContainsFunc(v.Decisions, func(d RuleDecision) bool { return d.Kind == RuleDecisionDisagreement }) {
		// A side of a disagreement is kept by choosing it; --keep refuses it.
		line = "\nDecide with: kapi rules --keep <id>, --choose <id> (one side where two disagree), --drop <id> or --later <id>"
	}
	if slices.ContainsFunc(v.Decisions, func(d RuleDecision) bool { return d.Offered(d.Chosen) != nil }) {
		line += "\n--only-word keeps a rule without the forms after \"Also:\"."
	}
	_, err := fmt.Fprintln(w, line)
	return err
}

// Offered is the other forms the question offers with option chosen, nil for
// none.
func (d RuleDecision) Offered(chosen int) *rulesview.Offer {
	if chosen >= 0 && chosen < len(d.Options) {
		return d.Options[chosen].Also
	}
	return d.Also
}

// WriteKept prints the forms offered with a rule, and what keeping it does.
func WriteKept(w io.Writer, consequence string, also *rulesview.Offer) error {
	line := ""
	if also != nil {
		line, consequence = "  Also: "+termtext.Shown(also.String())+"\n", also.Consequence
	}
	if consequence != "" {
		line += "  " + termtext.Shown(consequence) + "\n"
	}
	_, err := io.WriteString(w, line)
	return err
}

// Write prints one question with option chosen marked: the question, the
// options with their counts, the other forms of its words, what keeping the
// chosen one does, and where the suggestion was seen. What somebody suggested goes through termtext.Shown, so
// a person reads what they accept.
func (d RuleDecision) Write(w io.Writer, chosen int) error {
	var b strings.Builder
	b.WriteString(termtext.Shown(d.Question))
	if d.Short != "" {
		b.WriteString("  #" + d.Short)
	}
	b.WriteString("\n")
	if d.Reason != "" {
		b.WriteString("  " + capitalSentence(termtext.Shown(d.Reason)) + "\n")
	}
	if d.Voice != nil {
		writeVoiceChanges(&b, d.Voice)
	} else if d.Sentence != "" && (len(d.Options) == 0 || d.Kind != RuleDecisionName) {
		b.WriteString("  " + termtext.Shown(d.Sentence) + "\n")
	}
	for i, o := range d.Options {
		mark := " "
		if i == chosen {
			mark = "*"
		}
		label := o.Form
		if d.Kind == RuleDecisionDisagreement {
			label = o.Sentence + "  #" + o.Short
		}
		fmt.Fprintf(&b, "  %s %d) %s  %s in %s\n", mark, i+1, termtext.Shown(label), rulesview.BlockCount(o.Blocks), fileCount(o.Files))
	}
	if d.Kind == RuleDecisionName {
		fmt.Fprintf(&b, "    %d) Other…\n", len(d.Options)+1)
	}
	consequence := d.Consequence
	if chosen >= 0 && chosen < len(d.Options) {
		consequence = d.Options[chosen].Consequence
	}
	if err := WriteKept(&b, consequence, d.Offered(chosen)); err != nil {
		return err
	}
	if line := seenLine(d.Seen); line != "" {
		b.WriteString("  Seen " + line + "\n")
	}
	if again := saidAgain(d.Times, d.LastAt); again != "" {
		b.WriteString("  Suggested by " + termtext.Shown(d.SuggestedBy) + again + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// writeVoiceChanges prints what accepting a suggested edit changes in a voice:
// each field as it reads now and as it then does.
func writeVoiceChanges(b *strings.Builder, q *rulesview.VoiceQuestion) {
	for _, c := range q.Changes {
		b.WriteString("  " + termtext.Shown(c.Field) + "\n")
		if c.From != "" {
			writeVoiceValue(b, "now", c.From)
		}
		writeVoiceValue(b, "after", cmp.Or(c.To, "(removed)"))
	}
	if q.Omitted > 0 {
		fmt.Fprintf(b, "  and %d more\n", q.Omitted)
	}
}

// writeVoiceValue prints one value whole, each of its lines under the first.
func writeVoiceValue(b *strings.Builder, label, value string) {
	for line := range strings.SplitSeq(value, "\n") {
		fmt.Fprintf(b, "    %-5s %s\n", label, termtext.Shown(line))
		label = ""
	}
}

// fileCount renders a count of files.
func fileCount(n int) string {
	if n == 1 {
		return "1 file"
	}
	return strconv.Itoa(n) + " files"
}

// seenLine renders where a suggestion was seen: the quote and its file.
func seenLine(e *optypes.Evidence) string {
	if e == nil {
		return ""
	}
	switch {
	case e.Quote != "" && e.Path != "":
		return strconv.Quote(e.Quote) + " in " + termtext.Path(e.Path)
	case e.Quote != "":
		return strconv.Quote(e.Quote)
	case e.Path != "":
		return "in " + termtext.Path(e.Path)
	case e.URL != "":
		return "at " + termtext.Shown(e.URL)
	}
	return ""
}

// RulesLaterResult is what leaving suggestions for later did: nothing is
// recorded, and checks keep reporting each one.
type RulesLaterResult struct {
	Later []string `json:"later"`
}

// FormatText says which suggestions wait.
func (r RulesLaterResult) FormatText(w io.Writer) error {
	for _, id := range r.Later {
		if _, err := fmt.Fprintf(w, "Left #%s for later. Checks keep reporting it until you decide.\n", contextop.ShortID(id)); err != nil {
			return err
		}
	}
	return nil
}

// LeaveRulesForLater checks that each id names a suggestion still waiting and
// records nothing, which is what answering "later" at a review prompt does.
func (a *App) LeaveRulesForLater(ctx context.Context, project string, ids []string) (RulesLaterResult, error) {
	out := RulesLaterResult{Later: []string{}}
	for _, id := range ids {
		subject, err := a.ContextSubject(ctx, project, id)
		if err != nil {
			return out, err
		}
		if subject.Established || !subject.Status.Advisory() {
			return out, fmt.Errorf("operation %s is %s, not a suggestion waiting for a decision", contextop.ShortID(subject.ID), subject.Status)
		}
		out.Later = append(out.Later, subject.ID)
	}
	return out, nil
}

// RulesNarrowRequest limits a kept rule to part of a project.
type RulesNarrowRequest struct {
	// Actor is who is acting. An empty Kind is a command line, where the
	// environment answers (host/contextactor.go).
	Actor   optypes.Actor
	Project string
	// ID names the rule, or a decision about it.
	ID string
	// To is a collection the recipe declares, or a folder of the project.
	To   string
	Note string
}

// RulesNarrowResult is what narrowing a rule recorded.
type RulesNarrowResult struct {
	Operation ContextOperation `json:"operation"`
	// To is what the person named, and Collection the collection whose point
	// the rule now holds at: the one named, or the one a folder's files
	// belong to.
	To         string `json:"to"`
	Collection string `json:"collection,omitempty"`
	// Applies is where the rule holds now.
	Applies string `json:"applies"`
}

// FormatText says where the rule holds now.
func (r RulesNarrowResult) FormatText(w io.Writer) error {
	short := contextop.ShortID(r.Operation.Target)
	line := fmt.Sprintf("Narrowed #%s: it applies to %s now", short, r.Applies)
	if r.Collection != "" && r.Collection != r.To {
		line = fmt.Sprintf("Narrowed #%s to the %s collection, which %s/ belongs to: it applies to %s now", short, r.Collection, r.To, r.Applies)
	}
	if r.Operation.Landed != "" {
		line += " (" + r.Operation.Landed + ")"
	}
	_, err := fmt.Fprintln(w, line+".")
	return err
}

// NarrowRule limits a kept rule to the point a collection or a folder sits at.
//
// A rule's scope is a set of coordinates (contextop.Scope), the same one
// `kapi context review --widen-to` takes axes out of. Narrowing adds the
// coordinates of the point the collection or folder resolves to, and records
// it as a keep of the rule at that scope, the way a keep with a lifetime
// records one. The rule's concept in the terms store moves with it. A place
// that adds no coordinate the rule does not already hold cannot be told
// apart by a scope, and is refused with the reason.
func (a *App) NarrowRule(ctx context.Context, req RulesNarrowRequest) (RulesNarrowResult, error) {
	to := strings.TrimSuffix(filepath.ToSlash(strings.TrimSpace(req.To)), "/")
	if to == "" {
		return RulesNarrowResult{}, errors.New("name a collection or a folder to narrow the rule to, with --to")
	}
	st, err := a.rulesState(ctx, req.Project)
	if err != nil {
		return RulesNarrowResult{}, err
	}
	s, err := a.contextOps(ctx, st.recipe)
	if err != nil {
		return RulesNarrowResult{}, err
	}
	defer s.refreshRulesFiles(ctx)
	target, err := s.ledger.Subject(ctx, req.ID)
	if err != nil {
		return RulesNarrowResult{}, err
	}
	switch {
	case target.Status != optypes.StatusEstablished:
		return RulesNarrowResult{}, fmt.Errorf("operation %s is %s; keep it before narrowing it", contextop.ShortID(target.ID), target.Status)
	case target.Subject.Kind == optypes.SubjectMemory:
		return RulesNarrowResult{}, errors.New("a content-memory pair applies across the project and cannot be narrowed")
	case target.Scope.Level == contextop.LevelWorkspace:
		return RulesNarrowResult{}, errors.New("this rule applies across the workspace, in the workspace's rule store, which has no collections: drop it and keep it in this project to narrow it")
	}

	point, err := a.narrowPoint(ctx, st, to)
	if err != nil {
		return RulesNarrowResult{}, err
	}
	rc, collection, coordinates, err := governedPoint(st.proj, point)
	if err != nil {
		return RulesNarrowResult{}, err
	}
	narrowed := target.Scope
	merged := maps.Clone(narrowed.Coordinates)
	if merged == nil {
		merged = map[string]string{}
	}
	for axis, value := range coordinates {
		held, ok := merged[axis]
		switch {
		case !ok:
			merged[axis] = value
		case held != value && !st.space.Contains(axis, held, value):
			return RulesNarrowResult{}, fmt.Errorf("this rule does not apply at %s: it applies at %s=%s, and %s is at %s=%s", to, axis, held, to, axis, value)
		default:
			merged[axis] = value
		}
	}
	if maps.Equal(merged, narrowed.Coordinates) && !narrowed.AllProfiles {
		if maps.Equal(coordinates, st.places.Root) {
			return RulesNarrowResult{}, fmt.Errorf("%s is at the project's own point: it has no profile, channel or coordinate of its own, and a rule applies at a set of coordinates, so there is nothing to set it apart from the rest of the project. Give it a profile or coordinates in kapi.yaml, or narrow to a collection that has them", to)
		}
		return RulesNarrowResult{}, fmt.Errorf("this rule already applies only at the point of %s", to)
	}
	narrowed.Coordinates = merged
	narrowed.AllProfiles = false
	narrowed.Level = contextop.LevelProject

	actor, note, err := s.actorFor(ctx, req.Actor, req.Note)
	if err != nil {
		return RulesNarrowResult{}, err
	}
	// The writes this records are admitted as the same actor.
	ctx = contextop.WithActor(ctx, actor)
	written, err := s.ledger.Append(ctx, contextop.Record{
		Actor:   actor,
		Kind:    contextop.KindKeep,
		Target:  target.ID,
		Project: target.Project,
		Scope:   narrowed,
		Note:    note,
	})
	if err != nil {
		return RulesNarrowResult{}, teachRefusal(err)
	}
	if written.Demoted {
		// A narrowing its actor may not make is a suggestion and moves nothing.
		return RulesNarrowResult{Operation: ContextOperation{Record: written}, To: req.To}, nil
	}
	target.Scope = narrowed
	if profile := rc.Ref().Profile; profile != "" {
		// The concept lands at the profile the narrowed point sits under.
		target.Basis.Profile = profile
	}
	landed, err := s.landAt(ctx, target, true)
	if err != nil {
		return RulesNarrowResult{}, err
	}
	applies, _ := st.applies(narrowed)
	return RulesNarrowResult{
		Operation: ContextOperation{Record: written, Landed: landed},
		To:        to, Collection: collection, Applies: applies,
	}, nil
}

// narrowPoint resolves what `--to` names: a collection the recipe declares,
// or a folder of the project, read at the point its source files sit at.
func (a *App) narrowPoint(_ context.Context, st *rulesState, to string) (project.GovernancePoint, error) {
	for _, c := range st.proj.Collections {
		if c.Name == to {
			return project.GovernancePoint{Collection: to, At: st.at}, nil
		}
	}
	info, err := statInProject(st.root, filepath.Join(st.root, filepath.FromSlash(to)))
	if err != nil || !info.IsDir() {
		var names []string
		for _, c := range st.places.Collections {
			names = append(names, c.Name)
		}
		if len(names) == 0 {
			return project.GovernancePoint{}, fmt.Errorf("%s is neither a collection of this project nor a folder in it", to)
		}
		return project.GovernancePoint{}, fmt.Errorf("%s is neither a collection of this project nor a folder in it; its collections are %s", to, strings.Join(names, ", "))
	}
	// Every source file in the folder has to sit at one point, or no one
	// scope covers the folder alone.
	a.InitRegistries()
	pctx := project.NewProjectContext(st.proj, st.recipe)
	resolved, rerr := pctx.ResolveContent(a.FormatReg)
	if rerr != nil {
		return project.GovernancePoint{}, rerr
	}
	var first project.GovernancePoint
	var at map[string]string
	for _, rf := range resolved {
		rel := filepath.ToSlash(rf.Relative)
		if !strings.HasPrefix(rel, to+"/") {
			continue
		}
		point := project.GovernancePoint{Path: rel, At: st.at}
		_, _, coordinates, perr := governedPoint(st.proj, point)
		if perr != nil {
			continue
		}
		if at == nil {
			first, at = point, coordinates
			continue
		}
		if !maps.Equal(at, coordinates) {
			return project.GovernancePoint{}, fmt.Errorf("the files in %s are at more than one point: narrow the rule to one of the collections there", to)
		}
	}
	if at == nil {
		return project.GovernancePoint{Path: to + "/" + rulesRootSample, At: st.at}, nil
	}
	return first, nil
}
