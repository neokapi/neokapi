package screens

import (
	"slices"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/rulesview"
)

// RuleDecisionFrom shapes one question for a screen, its options the most
// used first.
func RuleDecisionFrom(d rulesview.Decision) screentypes.RuleDecisionDTO {
	out := screentypes.RuleDecisionDTO{
		ID:          d.ID,
		Short:       d.Short,
		Kind:        d.Kind,
		Question:    d.Question,
		Reason:      d.Reason,
		Sentence:    d.Sentence,
		Label:       d.Label(),
		Avoided:     d.Avoided(),
		Options:     []screentypes.RuleOptionDTO{},
		Other:       d.Kind == rulesview.DecisionName,
		Consequence: d.Consequence,
		Applies:     d.Applies,
		RecordedBy:  ActorFrom(d.RecordedBy),
	}
	if e := d.Seen; e != nil {
		out.Seen = &screentypes.ContextEvidenceDTO{Path: e.Path, Unit: e.Unit, Quote: e.Quote}
	}
	order := make([]int, len(d.Options))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int { return d.Options[y].Blocks - d.Options[x].Blocks })
	for at, i := range order {
		o := d.Options[i]
		opt := screentypes.RuleOptionDTO{
			Form: o.Form, ID: o.ID, Short: o.Short, Sentence: o.Sentence,
			Blocks: o.Blocks, Files: o.Files, Consequence: o.Consequence,
		}
		if d.Kind == rulesview.DecisionDisagreement {
			who := ActorFrom(o.RecordedBy)
			opt.RecordedBy = &who
		}
		out.Options = append(out.Options, opt)
		if i == d.Chosen {
			out.Chosen = at
		}
	}
	return out
}
