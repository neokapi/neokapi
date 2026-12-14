package backend

// The rules in force that a person or kapi put in force, with who did it and
// when: the lines `kapi rules list` reads from the operation log, each
// carrying its keeper. A rule held only in the terms store or the voice
// profile names no keeper and is not listed.

import (
	"context"
	"strings"
	"time"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/host"
)

// KeptRules lists the rules in force in the project a tab holds that the
// operation log records a keeper for, in the order `kapi rules list` prints
// them. A folder without a kapi.yaml has none.
func (a *App) KeptRules(tabID string) ([]screentypes.KeptRuleDTO, error) {
	op, err := a.decideTab(tabID)
	if err != nil {
		return nil, err
	}
	out := []screentypes.KeptRuleDTO{}
	if op.unsaved.Load() {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), contextFeedTimeout)
	defer cancel()
	listing, err := a.hostEngine().ListRules(ctx, host.RulesRequest{Project: op.Path})
	if err != nil {
		return nil, err
	}
	for _, g := range listing.Groups {
		for _, l := range g.Rules {
			if dto, ok := keptRuleDTO(l); ok {
				out = append(out, dto)
			}
		}
	}
	return out, nil
}

// keptRuleDTO shapes one line that names its keeper.
func keptRuleDTO(l host.RuleLine) (screentypes.KeptRuleDTO, bool) {
	who, at, ok := l.Kept()
	if !ok || l.Group == host.RulesGroupSuggested {
		return screentypes.KeptRuleDTO{}, false
	}
	// The keeper's phrase is the last of From; the rest say where the rule is held.
	from := l.From
	if len(from) > 0 {
		from = from[:len(from)-1]
	}
	return screentypes.KeptRuleDTO{
		Kind:    keptRuleKind(l),
		Rule:    l.Sentence,
		From:    strings.Join(from, ", "),
		Applies: l.Applies,
		KeptBy:  actorDTO(who),
		KeptAt:  at.UTC().Format(time.RFC3339),
	}, true
}

// keptRuleKind names a line's kind the way the screens mark it.
func keptRuleKind(l host.RuleLine) string {
	if l.SubjectKind() == optypes.SubjectNote {
		return "note"
	}
	switch l.Group {
	case host.RulesGroupNames:
		return "name"
	case host.RulesGroupTone:
		return "tone"
	}
	return "word"
}
