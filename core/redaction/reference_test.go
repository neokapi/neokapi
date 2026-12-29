package redaction

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

// A text beside another block shows a blank where a value is withheld, and the
// entry of its block stays as it is.
func TestReferenceText(t *testing.T) {
	p := egressPolicy(t, Rule{Term: "Ada Lovelace", Category: CategoryPerson})
	redacted, entry := entryFor(t, p, "Write to Ada Lovelace today.")
	count := model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "code:variable", Data: "{{count}}", Equiv: "count"}}
	held := func(hold HoldReason) *SecretAnnotation {
		return &SecretAnnotation{Policy: &Policy{Detector: &FoundValues{}, Locale: "en", Entities: true}, Hold: hold}
	}
	cases := map[string]struct {
		entry *SecretAnnotation
		runs  []model.Run
		want  string
		left  bool
	}{
		"no policy":           {nil, []model.Run{model.TextR("Write to Ada Lovelace.")}, "Write to Ada Lovelace.", false},
		"another placeholder": {nil, []model.Run{model.TextR("You have "), count, model.TextR(" files")}, "You have {count} files", false},
		"a withheld value":    {entry, redacted, "Write to […] today.", false},
		"a withheld value whose entry is elsewhere":  {nil, redacted, "Write to […] today.", false},
		"a value that no step has withheld":          {entry, []model.Run{model.TextR("Skriv til Ada Lovelace i dag.")}, "Skriv til […] i dag.", false},
		"a token written as text":                    {entry, []model.Run{model.TextR("Skriv til [REDACTED:Person] i dag.")}, "Skriv til […] i dag.", false},
		"a text that no entity step has looked at":   {held(HoldUnread), []model.Run{model.TextR("Write to Ada Lovelace.")}, "", true},
		"a text with a name that has no place in it": {held(HoldUnplaced), []model.Run{model.TextR("Write to Ada Lovelace.")}, "", true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			before := 0
			if c.entry != nil {
				before = len(c.entry.Values)
			}
			got, ok := ReferenceText(t.Context(), c.entry, c.runs)
			assert.Equal(t, !c.left, ok)
			assert.Equal(t, c.want, got)
			if c.entry != nil {
				assert.Len(t, c.entry.Values, before)
			}
		})
	}
}
