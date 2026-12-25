package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The other forms of a word to avoid are avoided with it. A save that changes
// them is answered as one that changes the rule, and a change-set carries it: it
// takes effect once somebody else approved it. The forms of a word in use are an
// ordinary edit.
func TestConceptSave_TheFormsOfARuleTakeAReview(t *testing.T) {
	env, f := writerEnv(t)
	create := func(id, text string, status model.TermStatus, kept bool) map[string]any {
		return map[string]any{"op": knowledge.OpConceptCreate, "payload": knowledge.ConceptCreatePayload{Concept: termtypes.Concept{
			ID: id, ProjectID: f.A, DoNotTranslate: kept, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: status, Forms: []string{text + "s"}}},
		}}}
	}
	env.mergeOps(t, pAdmin, pOwner, f,
		create("c-avoid", "mx klaxon", model.TermForbidden, false),
		create("c-kept", "mx Horn", model.TermApproved, true),
		create("c-write", "mx siren", model.TermPreferred, false),
		create("c-use", "mx bell", model.TermApproved, false),
	)
	for _, tt := range []struct {
		name, id string
		waits    bool
	}{
		{"a word to avoid", "c-avoid", true},
		{"a name that is kept", "c-kept", true},
		{"a word to write", "c-write", false},
		{"a word in use", "c-use", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			was := env.storedConcept(t, tt.id)
			next := was.Terms[0]
			next.Forms = []string{next.Forms[0], next.Text + "ed"}
			var held venue.ConceptInfo
			env.ask(t, pAdmin, f, http.MethodGet, "/concepts/"+tt.id, nil, &held)
			save := json.RawMessage(conceptSave(t, conceptOf(held), func(c *termtypes.Concept) { c.Terms = []termtypes.Term{next} }))
			status, raw := env.send(t, pAdmin, f, http.MethodPatch, "/api/v1/test/concepts/"+tt.id, save)
			if !tt.waits {
				require.Equal(t, http.StatusOK, status, "%s", raw)
				assert.Equal(t, next.Forms, env.storedConcept(t, tt.id).Terms[0].Forms)
				return
			}
			assert.Equal(t, http.StatusConflict, status, "%s", raw)
			assert.Contains(t, string(raw), "other forms")
			assert.Equal(t, was.Terms, env.storedConcept(t, tt.id).Terms, "the rule stays as it is")

			env.mergeOps(t, pAdmin, pOwner, f, map[string]any{"op": knowledge.OpTermUpdate, "payload": knowledge.TermUpdatePayload{
				ConceptID: tt.id, Locale: next.Locale, Text: next.Text, Term: next,
			}})
			assert.Equal(t, next.Forms, env.storedConcept(t, tt.id).Terms[0].Forms)
		})
	}
}
