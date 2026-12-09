package cli

import (
	"os"
	"path/filepath"
	"testing"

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
