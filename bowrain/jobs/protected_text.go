package jobs

import (
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// ChangedProtectedText reports whether the block's target in the locale is a
// draft a model or a machine translation engine wrote that does not keep the
// text its source keeps as written: the inside of a code span, a task
// checkbox (model.MissingProtectedText). The translate tool restores that
// text on every draft, so such a target is owed a new draft, whatever the
// decision ledger says of its source. A translation a person or the content
// memory wrote is left for a person: the failing check reports it.
func ChangedProtectedText(b *model.Block, locale model.LocaleID) bool {
	if b == nil || !b.Translatable || !modelDrafted(b, locale) {
		return false
	}
	e, ok := b.TargetEdition(locale)
	if !ok || len(e.Runs) == 0 {
		return false
	}
	return len(model.MissingProtectedText(b.SourceRuns(), e.Runs)) > 0
}

// onlyRedrafts returns the blocks of stored whose ids redrafts names.
func onlyRedrafts(stored []*venue.StoredBlock, redrafts map[string]bool) []*venue.StoredBlock {
	var out []*venue.StoredBlock
	for _, sb := range stored {
		if sb != nil && sb.Block != nil && redrafts[sb.Block.ID] {
			out = append(out, sb)
		}
	}
	return out
}
