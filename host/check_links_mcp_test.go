//go:build !js

package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
)

// A check of one page knows the other pages from the project's store. It reads
// none of them, and says nothing where the store holds nothing.
func TestCheckOfOneFileTakesTheOtherTextsFromTheStore(t *testing.T) {
	a, recipe := linkedPages(t, boatsAndKayaks())
	root := filepath.Dir(recipe)

	report := checkTranslationOf(t, a, recipe, "kayaks")
	assert.Empty(t, linkFindings(report.Findings), "no store holds the other page")

	extractNow(t, a, recipe)
	report = checkTranslationOf(t, a, recipe, "kayaks")
	assert.Equal(t, kayaksWithTheLinksOfBoats, linkFindings(report.Findings))
	assert.NotEqual(t, check.VerdictFailed, report.Verdict)
	assert.Empty(t, linkFindings(checkTranslationOf(t, a, recipe, "boats").Findings))

	_, mcpReport, err := a.checkFileMCP(t.Context(), checkFileInput{
		File: filepath.Join(root, "docs", "kayaks.md"), Target: filepath.Join(root, "out", "nb", "kayaks.md"), TargetLang: "nb", Project: recipe,
	})
	require.NoError(t, err)
	assert.Equal(t, kayaksWithTheLinksOfBoats, linkFindings(mcpReport.Findings))

	// What the store still holds of a page that is gone explains nothing.
	require.NoError(t, os.Remove(filepath.Join(root, "docs", "boats.md")))
	assert.Empty(t, linkFindings(checkTranslationOf(t, a, recipe, "kayaks").Findings))
}
