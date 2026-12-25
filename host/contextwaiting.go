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
// approval, because somebody else's was approved, is left out.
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
	var out []connector.WaitingChange
	for _, w := range writes {
		if w.InForce {
			continue
		}
		kind := connector.ConflictTerm
		if w.Log == projector.KindVoice {
			kind = connector.ConflictVoice
		}
		out = append(out, connector.WaitingChange{Kind: kind, Name: w.Name, Change: string(w.Change)})
	}
	logged, err := a.waitingInLog(ctx, ws, key, held, head, writes)
	return append(out, logged...), err
}

// waitingInLog lists the rules among the operations held names that stand in
// the context log alone, because the terms store holds no such rule: one whose
// forms differ only in case. writes are what the terms store holds of them.
func (a *App) waitingInLog(ctx context.Context, ws *workspace.Workspace, key workspace.ProjectKey, held map[string]bool, head int64, writes []projector.HeldWrite) ([]connector.WaitingChange, error) {
	ops, err := ws.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: contextop.OpKindPrefix})
	if err != nil {
		return nil, err
	}
	before := map[string]bool{}
	for _, op := range ops {
		if held[op.ID] && op.Seq <= head {
			before[op.ID] = true
		}
	}
	if len(before) == 0 {
		return nil, nil
	}
	records, err := a.contextLedger(ctx, ws).Records(ctx, contextop.Filter{Project: key})
	if err != nil {
		return nil, err
	}
	byID := make(map[string]contextop.Record, len(records))
	for _, r := range records {
		byID[r.ID] = r
	}
	var out []connector.WaitingChange
	for _, r := range records {
		if !before[r.ID] {
			continue
		}
		about, change := r, connector.ChangeAdded
		if !r.Kind.Bears() {
			about = byID[r.Target]
			if r.Kind == contextop.KindDrop {
				change = connector.ChangeRemoved
			}
		}
		if about.Subject.Kind != optypes.SubjectTerm || about.Subject.Term == nil || settledInLog(records, about, change) {
			continue
		}
		// A rule goes by the word it says to avoid, or by the word to use when
		// it names none to avoid.
		name := cmp.Or(about.Subject.Term.Term, about.Subject.Term.Replacement)
		if slices.ContainsFunc(writes, func(w projector.HeldWrite) bool {
			return strings.EqualFold(w.Name, name)
		}) || slices.ContainsFunc(out, func(c connector.WaitingChange) bool { return c.Name == name }) {
			continue
		}
		out = append(out, connector.WaitingChange{Kind: connector.ConflictTerm, Name: name, Change: change})
	}
	return out, nil
}

// settledInLog reports whether the context log puts in force what change does
// to the rule about without it: another record establishes a rule that says the
// same in the same place, or the rule to remove is in force no longer.
func settledInLog(records []contextop.Record, about contextop.Record, change string) bool {
	if change == connector.ChangeRemoved {
		return about.Status != optypes.StatusEstablished
	}
	return slices.ContainsFunc(records, func(r contextop.Record) bool {
		return r.ID != about.ID && r.Kind.Bears() && r.Status == optypes.StatusEstablished &&
			r.Subject.Kind == about.Subject.Kind && r.Subject.Phrase() == about.Subject.Phrase() &&
			r.Scope.Describe() == about.Scope.Describe()
	})
}
