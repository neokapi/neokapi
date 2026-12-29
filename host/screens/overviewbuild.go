package screens

import (
	"sort"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/rulesview"
)

// DigestItemFrom shapes one digest item for a screen. The two shapes hold
// the same fields.
func DigestItemFrom(it rulesview.Item) screentypes.DigestItem {
	return screentypes.DigestItem{
		ID:            it.ID,
		Short:         it.Short,
		Status:        it.Status,
		Theme:         it.Theme,
		Sentence:      it.Sentence,
		Subject:       it.Subject,
		Also:          it.Also,
		Quote:         it.Quote,
		Collection:    it.Collection,
		Standing:      it.Standing,
		Usage:         (*screentypes.DigestUsage)(it.Usage),
		RecordedBy:    it.RecordedBy,
		At:            it.At,
		Others:        it.Others,
		LastAt:        it.LastAt,
		Voice:         VoiceQuestionFrom(it.Voice),
		New:           it.New,
		Scope:         it.Scope,
		Keepable:      it.Keepable,
		Droppable:     it.Droppable,
		Widenable:     it.Widenable,
		WidenTo:       it.WidenTo,
		EstablishedAt: it.EstablishedAt,
		How:           it.How,
	}
}

// VoiceQuestionFrom shapes what accepting a suggested edit of a voice does.
func VoiceQuestionFrom(q *rulesview.VoiceQuestion) *screentypes.VoiceQuestionDTO {
	if q == nil {
		return nil
	}
	out := &screentypes.VoiceQuestionDTO{
		Name: q.Name, Creates: q.Creates, Removes: q.Removes, Missing: q.Missing,
		Changes: make([]screentypes.VoiceChangeDTO, len(q.Changes)), Omitted: q.Omitted, Refused: q.Refused, Revision: q.Revision,
	}
	for i, c := range q.Changes {
		out.Changes[i] = screentypes.VoiceChangeDTO(c)
	}
	return out
}

// DigestItemsFrom shapes a list of digest items, keeping a nil list nil and
// an empty one empty.
func DigestItemsFrom(items []rulesview.Item) []screentypes.DigestItem {
	if items == nil {
		return nil
	}
	out := make([]screentypes.DigestItem, len(items))
	for i, it := range items {
		out[i] = DigestItemFrom(it)
	}
	return out
}

// DigestConflictFrom shapes one disagreement for a screen.
func DigestConflictFrom(c rulesview.Conflict) screentypes.DigestConflict {
	return screentypes.DigestConflict{Sides: DigestItemsFrom(c.Sides), ByEvidence: c.ByEvidence, Reason: c.Reason}
}

// MapSuggestions are the rows the Overview lists as awaiting a decision, with
// their counts.
type MapSuggestions struct {
	Rows      []screentypes.MapSuggestionDTO
	Conflicts int
	Suggested int
}

// MapSuggestionRows lists the items awaiting a decision: each disagreement
// under its first side, then each suggestion, in the order given. evidence
// holds each operation's evidence by its id, which the rows count blocks and
// files from.
func MapSuggestionRows(conflicts []screentypes.DigestConflict, suggested []screentypes.DigestItem, evidence map[string][]optypes.Evidence) MapSuggestions {
	out := MapSuggestions{Rows: []screentypes.MapSuggestionDTO{}}
	row := func(group string, item screentypes.DigestItem, conflict *screentypes.DigestConflict) screentypes.MapSuggestionDTO {
		blocks, files := EvidenceCounts(evidence[item.ID])
		return screentypes.MapSuggestionDTO{Group: group, Item: item, Conflict: conflict, Blocks: blocks, Files: files}
	}
	for i := range conflicts {
		c := conflicts[i]
		if len(c.Sides) == 0 {
			continue
		}
		out.Rows = append(out.Rows, row("conflict", c.Sides[0], &c))
		out.Conflicts++
	}
	for _, item := range suggested {
		out.Rows = append(out.Rows, row("suggested", item, nil))
		out.Suggested++
	}
	return out
}

// DigestSuggestedItems are the suggestions of a digest's themes, in the order
// the digest lists them.
func DigestSuggestedItems(themes []rulesview.Theme) []screentypes.DigestItem {
	var out []screentypes.DigestItem
	for _, theme := range themes {
		for _, g := range theme.Groups {
			for _, item := range g.Items {
				out = append(out, DigestItemFrom(item))
			}
		}
	}
	return out
}

// EvidenceCounts counts the distinct blocks and files a list of evidence
// names. A block is a file's unit, or its quote where no unit is recorded; a
// web page counts as neither.
func EvidenceCounts(ev []optypes.Evidence) (blocks, files int) {
	seenFile := map[string]bool{}
	seenBlock := map[[2]string]bool{}
	for _, e := range ev {
		if e.Path == "" {
			continue
		}
		if !seenFile[e.Path] {
			seenFile[e.Path] = true
			files++
		}
		at := e.Unit
		if at == "" {
			at = "quote:" + e.Quote
		}
		if key := [2]string{e.Path, at}; !seenBlock[key] && (e.Unit != "" || e.Quote != "") {
			seenBlock[key] = true
			blocks++
		}
	}
	return blocks, files
}

// SortOverviewFiles orders the Overview's file rows the most findings first, then by
// path.
func SortOverviewFiles(rows []screentypes.OverviewFileDTO) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Findings != rows[j].Findings {
			return rows[i].Findings > rows[j].Findings
		}
		return rows[i].Relative < rows[j].Relative
	})
}
