package screens

import (
	"slices"
	"time"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/passage"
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
		Uncounted:   d.Uncounted,
		Consequence: d.Consequence,
		Reported:    ReportedFrom(d.Reported),
		SeenLost:    string(d.SeenLost),
		Applies:     d.Applies,
		RecordedBy:  ActorFrom(d.RecordedBy),
		Times:       d.Times,
		Voice:       VoiceQuestionFrom(d.Voice),
	}
	if !d.LastAt.IsZero() {
		out.LastAt = d.LastAt.UTC().Format(time.RFC3339)
	}
	if e := d.Seen; e != nil {
		out.Seen = &screentypes.ContextEvidenceDTO{Path: e.Path, Unit: e.Unit, Quote: e.Quote}
	}
	if d.SeenAt != nil {
		at := placeFrom(*d.SeenAt)
		out.SeenAt = &at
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
			Reported: ReportedFrom(o.Reported),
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

// ReportedFrom shapes what a check reports once a rule is kept.
func ReportedFrom(r rulesview.Reported) screentypes.ReportedDTO {
	out := screentypes.ReportedDTO{Blocks: r.Blocks, Places: make([]screentypes.PlaceDTO, 0, len(r.Places))}
	for _, at := range r.Places {
		out.Places = append(out.Places, placeFrom(at))
	}
	return out
}

func placeFrom(at passage.Address) screentypes.PlaceDTO {
	return screentypes.PlaceDTO{Doc: at.Doc, Block: at.Block, Words: at.Words, Occurrence: at.Occurrence}
}
