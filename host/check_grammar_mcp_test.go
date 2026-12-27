//go:build !js

package host

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/check"
)

func TestGrammarCheckOverMCP(t *testing.T) {
	f := useFakeGrammar(t)
	root := wordingProject(t, "en", grammarOn, "The rule reads the text and decides.\n")
	report := checkFileOverMCP(t, root, "docs/guide.md")
	assert.Len(t, familyFindings(report, check.FamilyGrammar), 1)
	assert.Equal(t, f.started, f.stopped)

	report = checkFileOverMCP(t, wordingProject(t, "en", "", "The rule reads the text and decides.\n"), "docs/guide.md")
	assert.Empty(t, familyFindings(report, check.FamilyGrammar))
}
