package reviewdeck

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	editdiff "github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/review"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/memory"
)

// Fix candidates are the ready-made corrections a reviewer picks from for one
// translation: the draft with the term rules applied, what the content memory
// holds approved for the same words or for this text before it changed, and on
// request an AI rewrite for a reason the reviewer gives. Each is a run sequence a set_content sends as it stands,
// with a word diff against the draft. Kapi Desktop, the CLI and the Bowrain
// server compute them here, so every surface offers the same fixes.

// FixKind says where a fix candidate comes from.
type FixKind string

const (
	// FixTerm is the draft with the replacements its term rules name.
	FixTerm FixKind = "term"
	// FixMemory is a translation from the content memory: one approved for the
	// same words, or the one approved for this text before it changed.
	FixMemory FixKind = "memory"
	// FixAI is a model's rewrite of the draft for a given reason.
	FixAI FixKind = "ai"
)

// FixReason is why a reviewer says a translation is not right.
type FixReason string

const (
	FixReasonWrongTerm   FixReason = "wrong_term"
	FixReasonMeaning     FixReason = "meaning"
	FixReasonTone        FixReason = "tone"
	FixReasonPlaceholder FixReason = "placeholder"
	FixReasonGrammar     FixReason = "grammar"
)

// FixReasons lists every reason, in the order a reason sheet offers them.
var FixReasons = []FixReason{FixReasonWrongTerm, FixReasonMeaning, FixReasonTone, FixReasonPlaceholder, FixReasonGrammar}

// ParseFixReason reads a reason as a request names it. The empty string is no
// reason.
func ParseFixReason(s string) (FixReason, error) {
	r := FixReason(strings.TrimSpace(s))
	if r == "" || slices.Contains(FixReasons, r) {
		return r, nil
	}
	return "", fmt.Errorf("unknown reason %q: expected one of wrong_term, meaning, tone, placeholder, grammar", s)
}

// describe is the reason as an instruction to a model reads it.
func (r FixReason) describe() string {
	switch r {
	case FixReasonWrongTerm:
		return "it uses the wrong term; use the terminology the rules give"
	case FixReasonMeaning:
		return "it does not say what the source says; keep the meaning of the source exactly"
	case FixReasonTone:
		return "its tone is wrong; match the voice the guidance describes"
	case FixReasonPlaceholder:
		return "a placeholder or inline code is wrong; keep every placeholder and code of the source, in an order the sentence needs"
	case FixReasonGrammar:
		return "its grammar or spelling is wrong; correct it and change nothing else"
	}
	return ""
}

// FixChange is one substitution a term fix made.
type FixChange struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Count int    `json:"count"`
}

// FixCandidate is one correction offered for a translation.
type FixCandidate struct {
	Kind FixKind `json:"kind"`
	// Label is the line a surface shows for the candidate.
	Label string `json:"label"`
	// Runs is the corrected translation in the content model, codes with
	// their data, for a surface to draw.
	Runs []model.Run `json:"runs"`
	// Text is Runs as a reader reads it, each code as the data it holds.
	Text string `json:"text"`
	// EditText is Runs in the placeholder form a set_content's text takes,
	// each code an <x id="…"/>. A change set's runs carry no code data, so
	// a fix sends this, or Runs with each code's data removed.
	EditText string `json:"edit_text"`
	// Diff is a word diff of the draft against Text.
	Diff editdiff.Diff `json:"diff"`
	// ChangedValues are the numbers and dates of the draft that the candidate
	// changes (check.ChangedValues). A term fix has none, because its rules set
	// the words it writes.
	ChangedValues []check.ValueChange `json:"changed_values,omitzero"`
	// Reasons are the reasons the candidate addresses.
	Reasons []FixReason `json:"reasons"`
	// Changes are the substitutions of a term fix.
	Changes []FixChange `json:"changes,omitempty"`
	// Score is how closely the words an approved translation was found for
	// match this text's, from 0 to 100. Only capitals, spacing and
	// punctuation can differ.
	Score *int `json:"score,omitempty"`
	// Source is the wording a translation was approved for, when this text
	// has changed since, written as Text is.
	Source string `json:"source,omitempty"`
}

// DroppedFix is a candidate that was computed and not offered, with the
// reason.
type DroppedFix struct {
	Kind  FixKind `json:"kind"`
	Label string  `json:"label"`
	Why   string  `json:"why"`
}

// FixAIChain builds the tool chain an AI rewrite runs: a one-block translate
// configured with instruction, as the caller resolves its provider and the
// governance at the unit's point. The returned release frees what the
// assembly opened and is always safe to call.
type FixAIChain func(ctx context.Context, instruction string) ([]tool.Tool, func(), error)

// FixCandidatesRequest is one translation unit and what governs it.
type FixCandidatesRequest struct {
	// Block holds the source and the draft. It is read, never changed.
	Block *model.Block
	// Source and Target are the languages of the source and the draft.
	Source, Target model.LocaleID
	// Reason orders the candidates and steers the AI rewrite.
	Reason FixReason
	// TermRules are the word rules in force for the target language at the
	// unit's point. Their replacements make the term fix.
	TermRules []profile.TermRuleSet
	// Memory is the content memory approved translations are read from. Nil
	// offers none.
	Memory memory.ContentMemory
	// MemoryProjectID is the unit's project where several share the memory:
	// its answers come first, and the unit's history is read in it.
	MemoryProjectID string
	// MemoryProjects are the projects whose answers for the same words are
	// offered. Nil takes every project's.
	MemoryProjects *memory.ProjectAllowList
	// AI, when set, asks for an AI rewrite through the chain it builds.
	AI FixAIChain
	// Findings are the unit's current findings, as lines, which the AI
	// rewrite is asked to resolve.
	Findings []string
	// Instruction is extra guidance for the AI rewrite.
	Instruction string
	// Note words the note for a kind of candidate that err keeps away. Nil
	// shows err as it is, which suits a reader on the machine it happened on.
	Note func(kind FixKind, err error) string
}

// note is the line that says why a kind of candidate is missing.
func (r FixCandidatesRequest) note(kind FixKind, err error) string {
	switch {
	case r.Note != nil:
		return r.Note(kind, err)
	case kind == FixMemory:
		return "the content memory could not be read: " + err.Error()
	}
	return "no AI rewrite: " + err.Error()
}

// ErrEmptyRewrite is a model's answer that holds no translation.
var ErrEmptyRewrite = errors.New("the model returned an empty translation. Try a more specific instruction")

// FixCandidatesResult is what FixCandidates offers.
type FixCandidatesResult struct {
	Candidates []FixCandidate `json:"candidates"`
	Dropped    []DroppedFix   `json:"dropped"`
	// Notes say why a kind of candidate is missing.
	Notes []string `json:"notes"`
}

// memoryAlternatives is how many approved translations of the same words
// FixCandidates offers.
const memoryAlternatives = 3

// FixCandidates computes the corrections for one translation: the term fix
// (FixTerm), what the content memory holds approved for it (FixMemory) and,
// when req.AI is set, an AI rewrite (FixAI). A fix is one tap, so the memory
// offers only what was approved for the same words (review.ApprovedAnswers)
// and what was approved for this text before it changed
// (review.EarlierAnswer), never the translation of a text that reads alike. A
// candidate identical to the draft, or to a candidate before it, is left out. Every candidate passes the inline-code
// guard a set_content of it meets in the change service; one that does not
// is listed under Dropped. The candidates are ordered by req.Reason, with the
// translation of words that have changed since last.
func FixCandidates(ctx context.Context, req FixCandidatesRequest) (*FixCandidatesResult, error) {
	if req.Block == nil {
		return nil, errors.New("fix candidates: no block")
	}
	if req.Target == "" {
		return nil, errors.New("fix candidates: no target language")
	}
	draft := req.Block.TargetRuns(req.Target)
	out := &FixCandidatesResult{Candidates: []FixCandidate{}, Dropped: []DroppedFix{}, Notes: []string{}}
	seen := map[string]bool{fixKey(draft): true}
	offer := func(c FixCandidate) {
		key := fixKey(c.Runs)
		if seen[key] {
			return
		}
		if why := fixRefusal(req.Block, req.Target, c.Runs); why != "" {
			out.Dropped = append(out.Dropped, DroppedFix{Kind: c.Kind, Label: c.Label, Why: why})
			return
		}
		seen[key] = true
		c.Text = model.RenderRunsWithData(c.Runs)
		c.EditText = model.RunsEditText(c.Runs)
		c.Diff = editdiff.Compare(model.RenderRunsWithData(draft), c.Text)
		if c.Kind != FixTerm && len(draft) > 0 {
			c.ChangedValues = check.ChangedValues(draft, c.Runs, req.Target)
		}
		out.Candidates = append(out.Candidates, c)
	}

	if len(draft) > 0 {
		if runs, changes := TermFix(draft, req.TermRules, req.Target); len(changes) > 0 {
			offer(FixCandidate{Kind: FixTerm, Label: termFixLabel(changes), Runs: runs,
				Reasons: []FixReason{FixReasonWrongTerm}, Changes: changes})
		}
	}

	approved, err := approvedFixes(ctx, req)
	if err != nil {
		out.Notes = append(out.Notes, req.note(FixMemory, err))
	}
	sameWords, unfit := 0, map[string]bool{}
	for _, c := range approved {
		if c.Source == "" && sameWords == memoryAlternatives {
			continue
		}
		if len(c.Runs) == 0 {
			// The memory can hold many of one kind, and one line says it for all.
			if !unfit[c.Label] {
				out.Dropped = append(out.Dropped, DroppedFix{Kind: c.Kind, Label: c.Label, Why: "its links, formatting or placeholders are not those of this block"})
			}
			unfit[c.Label] = true
			continue
		}
		before := len(out.Candidates)
		offer(c)
		if c.Source == "" {
			sameWords += len(out.Candidates) - before
		}
	}

	if req.AI != nil {
		instruction := FixInstruction(model.RenderRunsWithData(draft), req.Reason, req.Findings, req.Instruction)
		chain, release, err := req.AI(ctx, instruction)
		if err != nil {
			out.Notes = append(out.Notes, req.note(FixAI, err))
		} else {
			runs, perr := ProposeRewrite(ctx, chain, req.Block, req.Target)
			release()
			switch {
			case perr != nil:
				out.Notes = append(out.Notes, req.note(FixAI, perr))
			default:
				reasons := []FixReason{}
				label := "AI rewrite"
				if req.Reason != "" {
					reasons = append(reasons, req.Reason)
					label = "AI rewrite for " + strings.ReplaceAll(string(req.Reason), "_", " ")
				}
				if !model.DiffRunCodes(req.Block.SourceRuns(), runs).Balanced() {
					out.Dropped = append(out.Dropped, DroppedFix{Kind: FixAI, Label: label, Why: "it drops a placeholder of the source or adds one"})
				} else {
					offer(FixCandidate{Kind: FixAI, Label: label, Runs: runs, Reasons: reasons})
				}
			}
		}
	}

	order := fixOrder(req.Reason)
	rank := func(c FixCandidate) int {
		if c.Source != "" {
			return len(order)
		}
		return slices.Index(order, c.Kind)
	}
	slices.SortStableFunc(out.Candidates, func(a, b FixCandidate) int { return rank(a) - rank(b) })
	return out, nil
}

// approvedFixes are the translations the content memory holds approved for the
// unit: every one of its words, the best first, and then the one approved for
// the unit before its text changed. Each is written with the unit's own links
// and images (memory.ReuseFor), and has no runs where it cannot be. What was
// read comes back beside an error.
func approvedFixes(ctx context.Context, req FixCandidatesRequest) ([]FixCandidate, error) {
	if req.Memory == nil {
		return nil, nil
	}
	own := req.Block.SourceRuns()
	fix := func(e memory.Entry, label string) FixCandidate {
		c := FixCandidate{Kind: FixMemory, Label: label, Reasons: []FixReason{FixReasonWrongTerm, FixReasonMeaning, FixReasonPlaceholder}}
		if r, ok := memory.ReuseFor([]memory.Match{{Entry: e}}, own, req.Source, req.Target); ok {
			c.Runs = r.Target
		}
		return c
	}
	var out []FixCandidate
	matches, err := review.ApprovedAnswers(ctx, req.Memory, req.Block, req.Source, req.Target, req.MemoryProjectID, req.MemoryProjects)
	for _, m := range matches {
		c := fix(m.Entry, labelSameWords)
		score := int(m.Score*100 + 0.5)
		c.Score = &score
		out = append(out, c)
	}
	vr, ok := req.Memory.(memory.VersionReader)
	if !ok {
		return out, err
	}
	earlier, eerr := review.EarlierAnswer(ctx, vr, req.MemoryProjectID, req.Block, req.Source, req.Target)
	if earlier == nil {
		return out, cmp.Or(err, eerr)
	}
	was := earlier.Entry.Variant(req.Source)
	if model.RenderRunsWithData(was) == model.RenderRunsWithData(own) {
		return append(out, fix(earlier.Entry, labelSameWords)), err
	}
	c := fix(earlier.Entry, "Approved before the source changed")
	c.Source = model.RenderRunsWithData(was)
	return append(out, c), err
}

// labelSameWords names a translation approved for the words the text has now.
const labelSameWords = "Approved before for the same words"

// fixOrder is the order candidate kinds are offered in for a reason.
func fixOrder(r FixReason) []FixKind {
	switch r {
	case FixReasonMeaning, FixReasonPlaceholder:
		return []FixKind{FixMemory, FixAI, FixTerm}
	case FixReasonTone, FixReasonGrammar:
		return []FixKind{FixAI, FixMemory, FixTerm}
	}
	return []FixKind{FixTerm, FixMemory, FixAI}
}

// fixKey identifies a run sequence for the duplicate test.
func fixKey(runs []model.Run) string { return string(model.CanonicalRunsJSON(runs)) }

// termFixLabel names the substitutions a term fix made.
func termFixLabel(changes []FixChange) string {
	if len(changes) == 1 {
		return fmt.Sprintf("Use %q for %q", changes[0].To, changes[0].From)
	}
	parts := make([]string, len(changes))
	for i, c := range changes {
		parts[i] = fmt.Sprintf("%q for %q", c.To, c.From)
	}
	return "Use " + strings.Join(parts, ", ")
}

// termFixPasses bounds the substitutions a term fix makes, so rules whose
// replacements match one another cannot keep rewriting the text.
const termFixPasses = 16

// TermFix applies the replacements of the term rules sets hold to runs, a text
// in lang, one at a time, through the fix `kapi fix` applies (check.Fix) and the change
// service's in-memory apply, so a replacement keeps every inline code and
// leaves words that hold a code alone. It returns the result and the
// substitutions; no substitution leaves runs as they were.
//
// Every rule with a replacement applies, an advisory one included: a
// reviewer asked for a fix. A suggested rule, which nobody has established,
// does not.
func TermFix(runs []model.Run, sets []profile.TermRuleSet, lang model.LocaleID) ([]model.Run, []FixChange) {
	if len(sets) == 0 || len(runs) == 0 {
		return runs, nil
	}
	work := &model.Block{ID: "term-fix", Translatable: true}
	work.SetSourceRuns(model.CloneRuns(runs))
	var changes []FixChange
	skip := map[[2]string]bool{}
	for range termFixPasses {
		cur := work.SourceRuns()
		text := model.RunsText(cur)
		findings := profile.HitsToFindings(profile.MatchTermRulesInRuns(sets, text, cur), text, cur)
		applied := false
		for _, f := range findings {
			if f.Suggested || skip[[2]string{f.OriginalText, f.Metadata["replacement"]}] {
				continue
			}
			rev := model.EditionRevision(work, model.EditionKey{})
			op := check.Fix(f, cur, change.Ref{Block: work.ID}, rev, lang)
			if op == nil {
				continue
			}
			res := change.ApplyBlock(work, []change.Op{*op}, change.BlockEnv{Actor: change.Actor{Kind: change.ActorPerson}})
			if len(res) != 1 || res[0].Status != change.OpApplied {
				skip[[2]string{f.OriginalText, f.Metadata["replacement"]}] = true
				continue
			}
			changes = addFixChange(changes, f.OriginalText, f.Metadata["replacement"])
			applied = true
			break
		}
		if !applied {
			break
		}
	}
	if len(changes) == 0 {
		return runs, nil
	}
	return work.SourceRuns(), changes
}

func addFixChange(changes []FixChange, from, to string) []FixChange {
	for i := range changes {
		if changes[i].From == from && changes[i].To == to {
			changes[i].Count++
			return changes
		}
	}
	return append(changes, FixChange{From: from, To: to, Count: 1})
}

// fixRefusal is why a set_content of runs on b's target edition would be
// refused by the change service's guards, or "" when it would land. It
// applies the operation to a copy of b in preview.
func fixRefusal(b *model.Block, target model.LocaleID, runs []model.Run) string {
	work := snapshotBlock(b)
	key := model.EditionKey{Locale: target}
	op := change.Op{
		Kind:    change.KindSetContent,
		At:      change.Ref{Block: b.ID, Edition: key},
		IfMatch: model.EditionRevision(work, key),
		Body:    &change.SetContent{Runs: model.CloneRuns(runs)},
	}
	res := change.ApplyBlock(work, []change.Op{op}, change.BlockEnv{Actor: change.Actor{Kind: change.ActorPerson}, Preview: true})
	if len(res) == 1 && res[0].Error != nil {
		if res[0].Error.Code == change.CodeGuard {
			return "it would break a placeholder or inline code: " + res[0].Error.Message
		}
		return res[0].Error.Message
	}
	return ""
}

// FixInstruction is the translate instruction for a corrected translation:
// the current translation, the reviewer's reason, the findings to resolve,
// and any extra guidance. Kapi Desktop's "Fix with AI" and the fix sheet's AI
// rewrite send it.
func FixInstruction(current string, reason FixReason, findings []string, extra string) string {
	var sb strings.Builder
	sb.WriteString("Produce a corrected translation. The current translation is:\n")
	sb.WriteString(current)
	if d := reason.describe(); d != "" {
		sb.WriteString("\n\nThe reviewer says " + d + ".\n")
	}
	if len(findings) > 0 {
		sb.WriteString("\n\nIt has these review findings; resolve every one of them while preserving the meaning of the source:\n")
		for _, f := range findings {
			sb.WriteString("- " + f + "\n")
		}
	} else if reason == "" {
		sb.WriteString("\n\nImprove its accuracy and fluency while preserving the meaning of the source.\n")
	}
	if strings.TrimSpace(extra) != "" {
		sb.WriteString("\nAdditional guidance: " + extra)
	}
	return sb.String()
}

// ProposeRewrite runs chain (a one-block translate and the steps around it)
// over a copy of b and returns the translation it produced for target. b is
// left as it was. An empty translation is an error.
func ProposeRewrite(ctx context.Context, chain []tool.Tool, b *model.Block, target model.LocaleID) ([]model.Run, error) {
	work := snapshotBlock(b)

	if err := runTools(ctx, chain, work); err != nil {
		return nil, fmt.Errorf("ai rewrite: %w", err)
	}
	runs := work.TargetRuns(target)
	if strings.TrimSpace(model.RunsText(runs)) == "" && !model.RunsHaveInlineCodes(runs) {
		return nil, ErrEmptyRewrite
	}
	return runs, nil
}
