package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A rule written for the source language says nothing about words the
// reader marked as written in another language: the German "Kind" in a
// quotation is not the English "kind" the voice forbids. The analyzer's
// record says what it left out.
func TestCheck_SourceRulesSkipWordsInAnotherLanguage(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("KAPI_NO_PROJECT", "1")
	voice := filepath.Join(dir, "voice.yaml")
	require.NoError(t, os.WriteFile(voice, []byte(`name: Plain
style:
  prohibited_patterns:
    - regex: '(?i)\bkind\b'
      description: say what sort, not kind
`), 0o644))
	page := filepath.Join(dir, "page.html")
	require.NoError(t, os.WriteFile(page, []byte(`<html><body><p>A kind offer: <q lang="de">Das Kind spielt</q>.</p></body></html>`), 0o644))

	a := &App{SourceLang: "en"}
	cmd := NewCheckCmd(a)
	require.NoError(t, cmd.Flags().Set("profile-file", voice))
	report, err := a.ComputeCheck(cmd, []string{page})
	require.NoError(t, err)

	var texts []string
	for _, d := range report.Findings {
		if d.Check == "voice" {
			texts = append(texts, d.Location.Snippet)
		}
	}
	assert.Equal(t, []string{"kind"}, texts, "only the English word is reported")

	require.NotNil(t, report.Execution)
	var reason string
	for _, r := range report.Execution.Analyzers {
		if r.ID == "voice.rules" {
			reason = r.Reason
		}
	}
	assert.Contains(t, reason, "1 finding inside words in another language (de)")
}

// Words a reader marked as French are held to the terms store's French
// terms: a forbidden French word inside the quotation is reported, naming
// the language, and the same letters outside it are not.
func TestCheck_WordsInAnotherLanguageMeetThatLanguagesTerms(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("KAPI_NO_PROJECT", "1")
	store := filepath.Join(dir, "terms.db")
	tb, err := terms.NewSQLiteStore(store)
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
		ID: "c1",
		Terms: []termtypes.Term{
			{Text: "courriel", Locale: model.LocaleFrench, Status: model.TermForbidden},
			{Text: "e-mail", Locale: model.LocaleFrench, Status: model.TermPreferred},
		},
	}))
	require.NoError(t, tb.Close())
	page := filepath.Join(dir, "page.html")
	require.NoError(t, os.WriteFile(page, []byte(
		`<html><body><p>Our courriel field: <q lang="fr">Envoyez un courriel</q>.</p></body></html>`), 0o644))

	a := &App{SourceLang: "en"}
	cmd := NewCheckCmd(a)
	require.NoError(t, cmd.Flags().Set("termstore", store))
	report, err := a.ComputeCheck(cmd, []string{page})
	require.NoError(t, err)

	var found []string
	for _, d := range report.Findings {
		if d.Check == "terms" {
			found = append(found, d.Location.Snippet+" | "+d.Metadata["language"])
		}
	}
	assert.Equal(t, []string{"courriel | fr"}, found, "only the French word inside the quotation")

	// The store holds no English term, so only the French lookup's canary
	// shows the analyzer can catch anything; its record says it ran.
	require.NotNil(t, report.Execution)
	var status check.AnalyzerStatus
	for _, r := range report.Execution.Analyzers {
		if r.ID == "terms" {
			status = r.Status
		}
	}
	assert.Equal(t, check.AnalyzerFindings, status)
}
