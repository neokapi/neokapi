package host

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
)

// pullContext pulls a project's context through s, and names the changes this
// checkout had in force that the pull says wait for approval.
func (a *App) pullContext(ctx context.Context, projectPath string, s *workspace.Sync) (ContextPull, error) {
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return ContextPull{}, err
	}
	w, ws, err := a.projectLog(ctx, layout)
	if err != nil {
		return ContextPull{}, err
	}
	head, err := ws.Head(ctx)
	if err != nil {
		return ContextPull{}, err
	}
	start := time.Now()
	report, err := s.Pull(ctx)
	res := ContextPull{PullReport: report, Seconds: time.Since(start).Seconds()}
	if err != nil {
		return res, syncError(err, "pull", res.ToPush)
	}
	if report.Merged > 0 {
		if res.Waiting, err = a.waitingSince(ctx, ws, w.Key(), head); err != nil {
			return res, fmt.Errorf("read which changes wait for approval: %w", err)
		}
	}
	return res, nil
}

// waitingSince lists the changes to terms and voices that this machine
// recorded or read before local position head, and that a verdict received
// since keeps for a person to approve. A change that is in force without that
// approval, because somebody else's was approved, is left out, and so is one
// about a rule that somebody has dropped since.
func (a *App) waitingSince(ctx context.Context, ws *workspace.Workspace, key workspace.ProjectKey, head int64) ([]connector.WaitingChange, error) {
	verdicts, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: workspace.OpGateVerdict})
	if err != nil {
		return nil, err
	}
	held := workspace.HeldBack(verdicts, head)
	if len(held) == 0 {
		return nil, nil
	}
	writes, err := projector.HeldWrites(ctx, ws, key, held, head)
	if err != nil {
		return nil, err
	}
	rules, err := a.rulesInLog(ctx, ws, key, head)
	if err != nil {
		return nil, err
	}
	review, dropped := workspace.Waiting(verdicts), rules.droppedSince()
	inReview := func(id string) bool { return review[id] }
	var out []connector.WaitingChange
	for _, w := range writes {
		if w.InForce {
			continue
		}
		kind := connector.ConflictTerm
		if w.Log == projector.KindVoice {
			kind = connector.ConflictVoice
		} else if w.Change != projector.HeldRemoved && dropped[strings.ToLower(w.Name)] && !slices.ContainsFunc(w.Ops, inReview) {
			continue
		}
		out = append(out, connector.WaitingChange{Kind: kind, Name: w.Name, Change: string(w.Change)})
	}
	return append(out, rules.waiting(held, writes)...), nil
}

// rulesInLog is a project's context log after a pull.
type rulesInLog struct {
	records []contextop.Record
	byID    map[string]contextop.Record
	// before holds the operations that this machine had before the pull.
	before map[string]bool
}

// rulesInLog reads the context log of project key, which stood at local position
// head before the pull.
func (a *App) rulesInLog(ctx context.Context, ws *workspace.Workspace, key workspace.ProjectKey, head int64) (rulesInLog, error) {
	ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: contextop.OpKindPrefix})
	if err != nil {
		return rulesInLog{}, err
	}
	records, err := a.contextLedger(ctx, ws).Records(ctx, contextop.Filter{Project: key})
	if err != nil {
		return rulesInLog{}, err
	}
	out := rulesInLog{records: records, byID: make(map[string]contextop.Record, len(records)), before: map[string]bool{}}
	for _, r := range records {
		out.byID[r.ID] = r
	}
	for _, op := range ops {
		if op.Seq <= head {
			out.before[op.ID] = true
		}
	}
	return out, nil
}

// ruleWord is what a rule goes by: the word it says to avoid, or the word to use
// when it names none to avoid. It is empty for a record that states no term.
func ruleWord(r contextop.Record) string {
	if r.Subject.Kind != optypes.SubjectTerm || r.Subject.Term == nil {
		return ""
	}
	return cmp.Or(r.Subject.Term.Term, r.Subject.Term.Replacement)
}

// droppedSince returns, in lower case, the words of the rules that a drop in the
// pull ended, less those that another rule this machine had still states.
//
// It is for a term that the server keeps as a suggestion and asks no reviewer
// about, as when the workspace has the word already: only the term's rule waits
// then, and no verdict on the term follows a drop of it.
func (l rulesInLog) droppedSince() map[string]bool {
	out := map[string]bool{}
	for _, r := range l.records {
		if rule := l.byID[r.Target]; r.Kind == contextop.KindDrop && !l.before[r.ID] && l.before[rule.ID] && !rule.Status.Answers() {
			out[strings.ToLower(ruleWord(rule))] = true
		}
	}
	for _, r := range l.records {
		if l.before[r.ID] && r.Kind.Bears() && r.Status.Answers() {
			delete(out, strings.ToLower(ruleWord(r)))
		}
	}
	return out
}

// waiting lists the rules among the operations held names that stand in the
// context log alone, because the terms store holds no such rule: one whose
// forms differ only in case. writes are what the terms store holds of them.
func (l rulesInLog) waiting(held map[string]bool, writes []projector.HeldWrite) []connector.WaitingChange {
	var out []connector.WaitingChange
	for _, r := range l.records {
		if !held[r.ID] || !l.before[r.ID] {
			continue
		}
		about, change := r, connector.ChangeAdded
		if !r.Kind.Bears() {
			about = l.byID[r.Target]
			if r.Kind == contextop.KindDrop {
				change = connector.ChangeRemoved
			}
		}
		name := ruleWord(about)
		if name == "" || settledInLog(l.records, about, change) {
			continue
		}
		if slices.ContainsFunc(writes, func(w projector.HeldWrite) bool {
			return strings.EqualFold(w.Name, name)
		}) || slices.ContainsFunc(out, func(c connector.WaitingChange) bool { return c.Name == name }) {
			continue
		}
		out = append(out, connector.WaitingChange{Kind: connector.ConflictTerm, Name: name, Change: change})
	}
	return out
}

// settledInLog reports whether nothing about change waits, by the context log:
// the rule to add was dropped or withdrawn, another record establishes a rule that
// says the same in the same place, or the rule to remove is in force no longer.
func settledInLog(records []contextop.Record, about contextop.Record, change string) bool {
	if change == connector.ChangeRemoved {
		return about.Status != optypes.StatusEstablished
	}
	return !about.Status.Answers() || slices.ContainsFunc(records, func(r contextop.Record) bool {
		return r.ID != about.ID && r.Kind.Bears() && r.Status == optypes.StatusEstablished &&
			r.Subject.Kind == about.Subject.Kind && r.Subject.Phrase() == about.Subject.Phrase() &&
			r.Scope.Describe() == about.Scope.Describe()
	})
}
