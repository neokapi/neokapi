package backend

// Decide asks about each suggestion waiting for a person as one question, with
// the evidence as its options.
//
// The host reads the questions `kapi rules` asks (DecideRules), with each
// option's blocks and files and what keeping it does. It records an answer
// through the calls `kapi rules` makes for k, n and l (DecideRule). This file
// shapes the questions for the screen and passes the answers on. It decides
// nothing of its own.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/screens"
)

// rulesDecideTimeout caps one read of the questions. The read counts each
// option's uses over every block of the project's source, so it takes longer
// than a read of the log alone.
const rulesDecideTimeout = 2 * time.Minute

// RulesDecideView reads the questions about the project a tab holds.
func (a *App) RulesDecideView(tabID string) (*screentypes.RulesDecideViewDTO, error) {
	op, err := a.decideTab(tabID)
	if err != nil {
		return nil, err
	}
	out := &screentypes.RulesDecideViewDTO{
		Project:     string(op.workspaceKey),
		ProjectName: projectDisplayName(op.Project, op.Path),
		Decisions:   []screentypes.RuleDecisionDTO{},
	}
	// Asked before the questions are read, so an answer that is not looking
	// holds everything the look found.
	out.Looking = op.looking()
	ctx, cancel := context.WithTimeout(context.Background(), rulesDecideTimeout)
	defer cancel()
	// The last read's blocks are counted again while the source is unchanged,
	// so an answer does not cost a read of every file.
	op.decideMu.Lock()
	last := op.decideView
	op.decideMu.Unlock()
	view, err := a.hostEngine().DecideRules(ctx, host.RulesRequest{Project: op.Path, WithCounts: true, Reuse: last})
	if err != nil {
		return nil, err
	}
	op.decideMu.Lock()
	op.decideView = view
	op.decideMu.Unlock()

	out.Rules, out.Suggested, out.Narrowed = view.Counts.Rules, view.Counts.Suggested, view.Counts.Narrowed
	for _, d := range view.Decisions {
		out.Decisions = append(out.Decisions, ruleDecisionDTO(d))
	}
	return out, nil
}

// DecideRule records one answer: "keep" (with the form a kept name writes,
// empty for the one the suggestion names), "drop" for not a rule, or "later",
// which records nothing. id names the suggestion, or for a disagreement the
// side a keep chooses. revision is the revision of a change to a voice that a
// keep accepts, as the question carried it, and empty for anything else.
// wordForms are the other forms of the rule's words that the person was shown
// and accepted, and exact says that they left some out, so that none is offered
// again. Keeping is the first act that gives a folder opened without a recipe its
// kapi.yaml.
func (a *App) DecideRule(tabID, id, answer, form, revision string, wordForms []screentypes.FormOfferDTO, exact bool) (*screentypes.RuleDecideResultDTO, error) {
	switch answer {
	case host.RuleAnswerKeep:
		a.actionUsed("keep_suggestion")
	case host.RuleAnswerDrop:
		a.actionUsed("drop_suggestion")
	}
	op, err := a.decideTab(tabID)
	if err != nil {
		return nil, err
	}
	if answer == host.RuleAnswerKeep {
		if err := a.ensureRecipeForKey(op.workspaceKey); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), contextFeedTimeout)
	defer cancel()
	res, err := a.hostEngine().DecideRule(ctx, host.RuleDecideRequest{
		Actor:    deskPerson(),
		Project:  op.Path,
		ID:       id,
		Answer:   answer,
		Form:     form,
		Forms:    rulesview.FormAnswer{Forms: screens.AcceptedForms(wordForms), Exact: exact},
		Revision: revision,
	})
	if res.Review != nil {
		a.emitEvent("workspace:changed", nil)
	}
	if err != nil {
		return nil, err
	}
	out := &screentypes.RuleDecideResultDTO{Answer: res.Answer, Later: len(res.Later)}
	if r := res.Review; r != nil {
		out.Kept, out.Dropped = len(r.Kept), len(r.Dropped)
		if r.Chosen != nil {
			out.Kept++
			out.Dropped += len(r.Chosen.SetAside)
		}
	}
	return out, nil
}

// RulesDecideConsequence states what a keep does that the question does not
// state itself, counted over the blocks the last read of the questions counted.
// id names the suggestion or the side of a disagreement. form is a form of a
// name that the person typed, or the option they chose. wordForms are the other
// forms of the rule's words they left in: null for the words alone, with the
// forms to offer beside it.
func (a *App) RulesDecideConsequence(tabID, id, form string, wordForms []screentypes.FormOfferDTO) (*screentypes.RuleConsequenceDTO, error) {
	op, err := a.decideTab(tabID)
	if err != nil {
		return nil, err
	}
	op.decideMu.Lock()
	view := op.decideView
	op.decideMu.Unlock()
	if view == nil {
		return nil, errors.New("read the questions before asking what an answer does")
	}
	d, option, ok := view.Find(id)
	if !ok {
		return nil, fmt.Errorf("no suggestion %s waits for a decision", contextop.ShortID(id))
	}
	if d.Kind != host.RuleDecisionName && form != "" {
		return nil, errors.New("only a name takes a form of its own")
	}
	return screens.ConsequenceFrom(view.Consequence(d, option, form, screens.AcceptedForms(wordForms))), nil
}

// decideTab is the tab a Decide call is for, which holds a checkout: a tab
// over a project's context alone has no files to count uses in.
func (a *App) decideTab(tabID string) (*openProject, error) {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	if op.contextOnly {
		return nil, errors.New("no checkout of this project is on this machine, and the questions count uses in its files")
	}
	return op, nil
}

// ruleDecisionDTO shapes one question for the screen, its options the most
// used first.
func ruleDecisionDTO(d host.RuleDecision) screentypes.RuleDecisionDTO {
	return screens.RuleDecisionFrom(d.Model())
}
