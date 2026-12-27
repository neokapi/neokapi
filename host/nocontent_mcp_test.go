//go:build !js

package host

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
)

// check_file gives an assistant the answer kapi check gives a person: a Word
// file with a title and no text was not checked, and the report says why.
func TestCheckFileMCP_AFileWithNoContentDidNotRun(t *testing.T) {
	contentFiles(t)
	app := &App{SourceLang: "en"}

	_, report, err := app.checkFileMCP(t.Context(), checkFileInput{File: "pictures.docx"})
	require.NoError(t, err)
	assert.Equal(t, check.VerdictDidNotRun, report.Verdict)
	assert.Equal(t, check.CauseNothingToCheck, report.DidNotRunCause)
	assert.Equal(t, []check.NoContentFile{{Path: "pictures.docx", Properties: true}}, report.Target.NoContent)
	assert.Equal(t, []string{"pictures.docx contains no text kapi can read, only properties such as its title"}, report.DidNotRun)

	_, report, err = app.checkFileMCP(t.Context(), checkFileInput{File: "a.txt"})
	require.NoError(t, err)
	assert.Equal(t, check.VerdictPassed, report.Verdict)
	assert.Empty(t, report.Target.NoContent)
}
