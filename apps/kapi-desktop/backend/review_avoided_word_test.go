package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms/ktb"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Review reports a word that the translation's own language avoids and a term
// that the translation does not render, on the translation, until it is
// corrected. The queue marks the row, so "Approve all that pass" leaves it out.
func TestReview_TheTermsOfATranslation(t *testing.T) {
	root := t.TempDir()
	french := filepath.Join(root, "locales", "fr.json")
	write := func(path, body string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}
	write(filepath.Join(root, "locales", "en.json"), `{"empty":"Your cart is empty","look":"Have a look around"}`)
	write(french, `{"empty":"Votre panier d'achat est vide","look":"Faites un tour"}`)
	data, err := ktb.Marshal(ktb.FromConcepts([]termtypes.Concept{{ID: "cart", Terms: []termtypes.Term{
		{Text: "cart", Locale: "en", Status: model.TermPreferred},
		{Text: "panier", Locale: "fr", Status: model.TermPreferred},
		{Text: "panier d'achat", Locale: "fr", Status: model.TermForbidden},
	}}}))
	require.NoError(t, err)
	write(filepath.Join(root, project.RelStatePath(ktb.ConventionalName)), string(data))
	recipe := filepath.Join(root, project.RecipeFileName)
	require.NoError(t, project.Save(recipe, &project.KapiProject{
		Version:  project.CurrentVersion,
		Name:     "Store",
		Defaults: project.Defaults{SourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}},
		Collections: []project.Collection{{
			Name:    "App",
			Content: []project.ContentItem{{Path: "locales/en.json", Target: "locales/{lang}.json"}},
		}},
	}))
	readProjectContext(t, root)

	app := newTestApp(t)
	tab, err := app.OpenProject(recipe)
	require.NoError(t, err)
	t.Cleanup(func() { app.CloseProject(tab.ID) })
	// marked is, by key, whether the queue marks the row as having findings.
	marked := func() map[string]bool {
		t.Helper()
		queue, err := app.ReviewQueue(tab.ID, ProjectFilter{})
		require.NoError(t, err)
		out := map[string]bool{}
		for _, it := range queue.Pending {
			require.NotNil(t, it.HasFindings)
			out[it.Key] = *it.HasFindings
		}
		return out
	}

	for _, tt := range []struct{ text, message, suggestion string }{
		{"Votre panier d'achat est vide", `Forbidden term "panier d'achat" found (fr)`, `Use "panier" instead`},
		{"Votre chariot est vide", `term "cart" found in source but required translation "panier" missing in target (concept cart, no forms declared in fr)`, ""},
		{"Votre panier est vide", "", ""},
	} {
		write(french, `{"empty":"`+tt.text+`","look":"Faites un tour"}`)
		d, err := app.GetReviewUnit(tab.ID, "fr", filepath.Join("locales", "fr.json"), "empty")
		require.NoError(t, err)
		assert.Equal(t, map[string]bool{"empty": tt.message != "", "look": false}, marked(), tt.text)
		if tt.message == "" {
			assert.Empty(t, d.Findings, tt.text)
			continue
		}
		require.Len(t, d.Findings, 1, tt.text)
		f := d.Findings[0]
		assert.Equal(t, tt.message, f.Message)
		assert.Equal(t, tt.suggestion, f.Suggestion)
		assert.True(t, f.Fails, tt.text)
		assert.Equal(t, "target", f.Field, tt.text)
		assert.Equal(t, "fr", f.Locale, tt.text)
	}
}
