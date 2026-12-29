package host

import (
	"context"
	"slices"

	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rulesview"
)

// offeredForms answers a review with the forms that the questions about the
// suggestions it keeps offer: all of them, since the command lists them under
// each one (RulesDecideView.FormatText, ContextDigest.FormatText).
func (a *App) offeredForms(ctx context.Context, req ContextReviewRequest) (map[string]rulesview.FormAnswer, error) {
	var ids []string
	for _, id := range append(slices.Clone(req.Keep), req.Choose) {
		if id == "" || id == ContextReviewAll {
			continue
		}
		subject, err := a.ContextSubject(ctx, req.Project, id)
		if err != nil {
			// The decision itself reports what is wrong with the id.
			return nil, nil //nolint:nilerr // reported by the keep or the choice
		}
		ids = append(ids, subject.ID)
	}
	if len(ids) == 0 && !slices.Contains(req.Keep, ContextReviewAll) {
		return nil, nil
	}
	offers, err := a.formOffers(ctx, req.Project, req.Replacement, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]rulesview.FormAnswer, len(offers))
	for id, forms := range offers {
		out[id] = rulesview.FormAnswer{Forms: forms}
	}
	return out, nil
}

// WithAskedForms is a new suggestion with the other forms of its words that the
// question about it asks a person about, so whoever recorded it can say so. It
// reads no text of the project, and leaves out a form that the suggestion lists
// itself, and one that is offered only where a text writes it. The suggestion is recorded already, so a project that cannot be
// read for the forms gives none.
func (a *App) WithAskedForms(ctx context.Context, recipe string, op ContextOperation) ContextOperation {
	if _, reports := op.CheckedRule(); !reports || op.Status != optypes.StatusSuggested || len(rulesview.OfferedForms(op.Subject, model.LocaleEnglish, nil, rulesview.KnownWords{})) == 0 {
		return op
	}
	st, v, err := a.offering(ctx, recipe)
	if err != nil {
		return op
	}
	rule, _ := op.Subject.Rule()
	op.AlsoAsked = slices.DeleteFunc(rulesview.OfferedForms(op.Subject, st.language, nil, v.known), func(f profile.FormOffer) bool {
		return slices.Contains(rule.WordForms, f)
	})
	return op
}

// offering reads the questions with the words that the project's terms and the
// questions have already, and no text of the project.
func (a *App) offering(ctx context.Context, recipe string) (*rulesState, *RulesDecideView, error) {
	st, err := a.rulesState(ctx, recipe)
	if err != nil {
		return nil, nil, err
	}
	v, err := a.decideView(ctx, st, false, false, nil)
	if err != nil {
		return nil, nil, err
	}
	concepts, err := a.projectConcepts(st.cmd, project.GovernancePoint{})
	if err != nil {
		return nil, nil, err
	}
	all := make([]rulesview.Decision, len(v.Decisions))
	for i, d := range v.Decisions {
		all[i] = d.Model()
	}
	v.known = rulesview.Known(concepts, all)
	return st, v, nil
}

// formOffers are the other forms offered with the suggestions that wait, by the
// id a decision takes: a suggestion's, or that of one side of a disagreement.
// ids limits the answer to some of them, and none asks for each. form is the
// form to write where the person changes it, empty for the suggestion's own. The
// project's source is read only when it can offer something.
func (a *App) formOffers(ctx context.Context, recipe, form string, ids []string) (map[string][]profile.FormOffer, error) {
	st, v, err := a.offering(ctx, recipe)
	if err != nil {
		return nil, err
	}

	type asked struct {
		decision RuleDecision
		option   int
	}
	about := map[string]asked{}
	var questions []rulesview.Decision
	possible := func(id string, d RuleDecision, option int, subject optypes.Subject) {
		if id = st.waiting.ID(id); id == "" || len(ids) > 0 && !slices.ContainsFunc(ids, func(named string) bool { return st.waiting.ID(named) == id }) {
			return
		}
		if form != "" {
			subject, _ = rulesview.EditSubject(subject, form, nil)
		}
		if len(rulesview.OfferedForms(subject, st.language, func(string) bool { return true }, v.known)) == 0 {
			return
		}
		about[id] = asked{d, option}
		questions = append(questions, d.Model())
	}
	for _, d := range v.Decisions {
		if d.Kind != RuleDecisionDisagreement {
			possible(d.ID, d, -1, d.subject)
			continue
		}
		for i, o := range d.Options {
			possible(o.ID, d, i, o.subject)
		}
	}
	if len(about) == 0 {
		return nil, nil
	}
	v.blocks, _ = a.ruleBlocks(ctx, st, rulesview.BlocksWanted(questions), nil)
	counter := v.counter(questions...)
	out := make(map[string][]profile.FormOffer, len(about))
	for id, q := range about {
		if also := counter.Consequence(q.decision.Model(), q.option, form, nil).Also; also != nil {
			out[id] = also.Forms
		}
	}
	return out, nil
}
