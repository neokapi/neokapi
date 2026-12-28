package screens

import (
	"slices"
	"time"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/profile"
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
		Also:        OfferFrom(d.Also),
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
			Reported: ReportedFrom(o.Reported), Also: OfferFrom(o.Also),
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

// OfferFrom shapes the other forms offered with a rule.
func OfferFrom(o *rulesview.Offer) *screentypes.OfferDTO {
	if o == nil {
		return nil
	}
	out := &screentypes.OfferDTO{Consequence: o.Consequence, Reported: ReportedFrom(o.Reported)}
	for _, f := range o.Forms {
		out.Forms = append(out.Forms, screentypes.FormOfferDTO(f))
	}
	return out
}

// ConsequenceFrom shapes what a keep does.
func ConsequenceFrom(k rulesview.Kept) *screentypes.RuleConsequenceDTO {
	return &screentypes.RuleConsequenceDTO{Consequence: k.Consequence, Reported: ReportedFrom(k.Reported), Also: OfferFrom(k.Also)}
}

// AcceptedForms reads the forms a screen sends back. It is nil for none sent,
// and empty for a person who left out each of them.
func AcceptedForms(forms []screentypes.FormOfferDTO) []profile.FormOffer {
	if forms == nil {
		return nil
	}
	out := make([]profile.FormOffer, len(forms))
	for i, f := range forms {
		out[i] = profile.FormOffer(f)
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
