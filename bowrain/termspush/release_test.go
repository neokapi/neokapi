package termspush

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/bowrain/knowledge"
)

// What a reviewer was not shown is what the release changes now and did not list,
// and for a release from before each term was listed also what its list could not
// say.
func TestChangedSince(t *testing.T) {
	type change = knowledge.LogReleaseChange
	const (
		forbidden = `[{"where":{"projects":["p"]},"text":"quay","locale":"en","status":"forbidden"}]`
		noted     = `[{"where":{"projects":["p"]},"text":"quay","locale":"en","status":"forbidden","note":"use: dock"}]`
		approved  = `[{"where":{"projects":["p"]},"text":"quay","locale":"en","status":"approved"}]`
		retired   = `[{"where":{"projects":["p"]},"text":"quay","locale":"en","status":"deprecated"}]`
	)
	rule := change{Kind: "ledger", ID: "r", Text: `not "quay"`, After: `{"subject":{"kind":"term"},"scope":{"level":"project"}}`}
	term := func(before, after string) change {
		return change{Kind: "term", ID: "c", Locale: "en", Text: "quay", Before: before, After: after}
	}
	stated := func(c change) change { c.Stated = true; return c }
	for _, tt := range []struct {
		name        string
		terms       bool
		listed, now []change
		fresh, gone []change
	}{
		{name: "the same", terms: true, listed: []change{rule, stated(term("", noted))}, now: []change{rule, stated(term("", noted))}},
		{name: "retired since", terms: true, listed: []change{rule}, now: []change{rule, term(retired, approved)}, fresh: []change{term(retired, approved)}},
		{name: "another status until now", terms: true, listed: []change{term(approved, forbidden)}, now: []change{term(retired, forbidden)}, fresh: []change{term(retired, forbidden)}, gone: []change{term(approved, forbidden)}},
		{name: "a stated term that was not listed", terms: true, listed: []change{rule}, now: []change{rule, stated(term("", noted))}, fresh: []change{stated(term("", noted))}},
		{name: "from before, a term that the rule states", listed: []change{rule}, now: []change{rule, stated(term("", noted))}},
		{name: "from before, a term that the rule does not state", listed: []change{rule}, now: []change{rule, term("", noted)}, fresh: []change{term("", noted)}},
		{name: "from before, a stated term whose rule was not listed", now: []change{rule, stated(term("", noted))}, fresh: []change{rule}},
		{name: "from before, a listed term with a note", listed: []change{rule, term("", forbidden)}, now: []change{rule, term("", noted)}},
		{name: "from before, a listed term that was approved", listed: []change{rule, term("", forbidden)}, now: []change{rule, term(approved, noted)}},
		{name: "from before, an ordinary change", listed: []change{rule}, now: []change{rule, term(retired, approved)}, fresh: []change{term(retired, approved)}},
		{name: "from before, a listed term that is forbidden already", listed: []change{rule, term("", forbidden)}, now: []change{rule}, gone: []change{term("", forbidden)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fresh, gone := ChangedSince(knowledge.LogReleasePayload{Changes: tt.listed, Terms: tt.terms}, knowledge.LogReleasePayload{Changes: tt.now, Terms: true})
			assert.Equal(t, tt.fresh, fresh)
			assert.Equal(t, tt.gone, gone)
		})
	}
}
