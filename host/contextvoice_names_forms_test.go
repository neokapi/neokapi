package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
)

// A name marked do_not_translate in a voice file stays marked and gets no other
// forms: kapi offers none for its own term, and none with a suggestion that
// writes the name in place of another word or avoids it. A suggestion about
// ordinary words in the same project gets its offer.
func TestImport_ANameToKeepGetsNoOtherForms(t *testing.T) {
	app, _ := contextOpsApp(t)
	app.InitRegistries()
	root, _ := clientProject(t, app, "nameforms")
	voice := layoutVoicePath(t, root)
	require.NoError(t, os.MkdirAll(filepath.Dir(voice), 0o700))
	require.NoError(t, os.WriteFile(voice, []byte(`name: Names
terms:
  - term: kapi
    do_not_translate: true
  - term: gadget
    forms: [gadgetry]
    exact: true
    do_not_translate: true
  - term: chamber
    replacement: room
`), 0o600))
	importNames(t, app, recipeOf(root))

	stored := func() {
		t.Helper()
		for name, forms := range map[string][]string{"kapi": nil, "gadget": {"gadgetry"}} {
			c, term := heldName(t, app, root, name)
			assert.True(t, c.DoNotTranslate, name)
			assert.Equal(t, model.TermPreferred, term.Status, name)
			assert.Equal(t, forms, term.Forms, name)
			assert.Equal(t, name == "gadget", term.Exact, name)
		}
	}
	stored()
	unlisted := map[string][]string{}
	for _, u := range terms.UnlistedEnglishForms(namedConcepts(t, app, root)) {
		unlisted[u.Term] = u.Forms
	}
	assert.Equal(t, map[string][]string{"chamber": {"chambers"}, "room": {"rooms"}}, unlisted)

	ordinary := suggestRule(t, app, root, "trip", "voyage")
	writes := suggestRule(t, app, root, "kapi", "kapitool")
	avoids := suggestRule(t, app, root, "tool", "gadget")
	view, err := app.DecideRules(t.Context(), RulesRequest{Project: recipeOf(root)})
	require.NoError(t, err)
	d := decisionFor(t, view, ordinary.ID)
	require.NotNil(t, d.Also)
	assert.Equal(t, []profile.FormOffer{{Word: "voyage", Form: "voyages", Replacement: "trips"}}, d.Also.Forms)
	assert.Nil(t, view.Consequence(d, -1, "kapi", nil).Also, "the person writes the name instead")
	for _, op := range []ContextOperation{writes, avoids} {
		assert.Nil(t, decisionFor(t, view, op.ID).Also, op.Subject.Term.Term)
		assert.Empty(t, app.WithAskedForms(t.Context(), recipeOf(root), op).AlsoAsked, op.Subject.Term.Term)
	}

	_, err = app.DecideContextReview(t.Context(), ContextReviewRequest{Actor: person, Project: recipeOf(root), Keep: []string{writes.ID}, WithForms: true})
	require.NoError(t, err)
	_, avoided := heldName(t, app, root, "kapitool")
	assert.Equal(t, model.TermForbidden, avoided.Status)
	assert.Empty(t, avoided.Forms)
	stored()
	importNames(t, app, recipeOf(root))
	stored()
}
