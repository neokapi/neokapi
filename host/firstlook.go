package host

import (
	"context"
	"path/filepath"
	"time"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
)

// FirstLookDue reports whether the first look at the project at recipe is still
// to come: a checkout, or a folder bound as a draft, that carries no stamp of
// the suggestions pass. It reads the stamp alone, so a surface can ask on every
// open. A workspace that opens for reading only has nowhere to file what the
// look finds, and none is due there.
func (a *App) FirstLookDue(ctx context.Context, recipe string) bool {
	ws, key, root := a.firstLookAt(ctx, recipe)
	if ws == nil {
		return false
	}
	settled, err := suggestPassSettled(ctx, ws, key, root)
	return err == nil && !settled
}

// FirstLook runs the suggestions pass (`kapi context suggest`) the first time a
// project is looked at, by `kapi explain` or by opening it in Kapi Desktop, so
// a new project shows what its files already do. It runs over a checkout with
// no suggestPassStampPath stamp, in a project whose context log holds no rule
// and no suggestion that answers. A project whose log holds one is stamped
// instead, so a later look reads the stamp alone.
//
// What it finds is filed in the workspace's log. It writes nothing into the
// project's folder. A look that ctx cancels while it reads the files files
// nothing and stays due.
func (a *App) FirstLook(ctx context.Context, recipe string) error {
	if !a.FirstLookDue(ctx, recipe) {
		return nil
	}
	s, err := a.contextOps(ctx, recipe)
	if err != nil || !s.checkedOut() {
		return err
	}
	records, err := s.ledger.Records(ctx, contextop.Filter{Project: s.key, Subjects: true})
	if err != nil {
		return err
	}
	for _, r := range records {
		if r.Status.Answers() {
			return stampPass(ctx, s.ws, s.key, s.root, suggestPassStampPath)
		}
	}
	_, err = s.suggestFromFiles(ctx, false)
	return err
}

// firstLookAt is the workspace a look at the project at recipe files into, with
// the project's key and root there. The workspace is nil where a look cannot
// record.
func (a *App) firstLookAt(ctx context.Context, recipe string) (*workspace.Workspace, workspace.ProjectKey, string) {
	identity, _ := recipeIdentity(recipe)
	if identity == "" {
		return nil, "", ""
	}
	ws, err := a.Workspace(ctx)
	if err != nil || ws == nil || ws.Describe().ReadOnly {
		return nil, "", ""
	}
	return ws, workspace.ProjectKey(identity), filepath.Dir(recipe)
}

// checkStampPath is the path of the stamp that records a check of every file of
// a checkout by somebody, in the table suggestPassStampPath is kept in.
const checkStampPath = "/kapi check"

// NoteProjectChecked records that a check somebody asked for, over every file of
// the project at recipe, reached its verdict: `kapi check` with no file named,
// or a run a person starts in Kapi Desktop. ProjectStepsTaken reads it. A check an
// app runs by itself is not recorded.
func (a *App) NoteProjectChecked(ctx context.Context, recipe string, verdict check.Verdict) error {
	if verdict != check.VerdictPassed && verdict != check.VerdictFailed {
		return nil
	}
	ws, key, root := a.firstLookAt(ctx, recipe)
	if ws == nil {
		return nil
	}
	if noted, err := passStamped(ctx, ws, key, root, checkStampPath); err != nil || noted {
		return err
	}
	return stampPass(ctx, ws, key, root, checkStampPath)
}

// StepsTaken is what a project's own record shows was done before, for the
// first steps an overview lists (screens.OverviewSteps).
type StepsTaken struct {
	// Decided reports that a person kept or dropped something.
	Decided bool
	// Checked reports a finished check of every file (NoteProjectChecked), or
	// the check of the project an assistant's Stop hook recorded.
	Checked bool
	// RulesChanged is when the rules in force last changed by a decision, zero
	// when none has changed them. A check that ran before it does not cover the
	// rules as they are.
	RulesChanged time.Time
}

// ProjectStepsTaken reads what the project at recipe shows was done before,
// from its context log and the stamps of its checkout.
func (a *App) ProjectStepsTaken(ctx context.Context, recipe string) (StepsTaken, error) {
	var out StepsTaken
	s, err := a.contextOps(ctx, recipe)
	if err != nil {
		return out, err
	}
	records, err := s.ledger.Records(ctx, contextop.Filter{Project: s.key, Kinds: []contextop.Kind{
		contextop.KindKeep, contextop.KindDrop, contextop.KindEdit, contextop.KindWiden, contextop.KindReset,
		contextop.KindEstablish, contextop.KindCheck,
	}})
	if err != nil {
		return out, err
	}
	for _, r := range records {
		switch r.Kind {
		case contextop.KindCheck:
			out.Checked = out.Checked || (r.Check != nil && r.Check.Reached() && !r.Check.OneFile())
			continue
		case contextop.KindKeep, contextop.KindDrop:
			out.Decided = out.Decided || r.Status == optypes.StatusEstablished
		}
		if r.At.After(out.RulesChanged) {
			out.RulesChanged = r.At
		}
	}
	if !out.Checked && s.checkedOut() {
		if out.Checked, err = passStamped(ctx, s.ws, s.key, s.root, checkStampPath); err != nil {
			return out, err
		}
	}
	return out, nil
}

// lookDecided reports whether a person has kept or dropped something in the
// project at recipe, false when its log cannot be read.
func (a *App) lookDecided(ctx context.Context, recipe string) bool {
	taken, err := a.ProjectStepsTaken(ctx, recipe)
	return err == nil && taken.Decided
}

// noteWholeCheck notes a `kapi check` that named no file and no diff, which
// covers every file of the project (NoteProjectChecked). A note that cannot be
// written leaves the check as it is.
func (a *App) noteWholeCheck(cmd Command, args []string, report check.Report) {
	if len(args) > 0 || report.Target.Kind == "diff" {
		return
	}
	recipe, err := ResolveProjectPath(cmd)
	if err != nil || recipe == "" || project.IsDraft(recipe) {
		return
	}
	_ = a.NoteProjectChecked(CmdContext(cmd), recipe, report.Verdict)
}
