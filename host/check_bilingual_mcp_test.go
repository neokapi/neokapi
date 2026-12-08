//go:build !js

package host

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCheckFileMCPChecksAnXLIFF2File holds check_file to what `kapi check`
// reports for the same XLIFF 2 file.
func TestCheckFileMCPChecksAnXLIFF2File(t *testing.T) {
	isolateCheckExecution(t)
	src := writeCheckInput(t, t.TempDir(), "app.xlf", xliff2Fixture)
	_, report, err := (&App{SourceLang: "en"}).checkFileMCP(t.Context(), checkFileInput{File: src})
	require.NoError(t, err)
	assert.Equal(t, 5, report.Target.Blocks)
	at := findingsAt(report)
	assert.Equal(t, []string{"f1/limit", "f1/limit"}, at["length.max-chars-exceeded"])
	assert.Equal(t, []string{"f1/ph"}, at["placeholder.placeholder"])
	assert.Equal(t, []string{"f1/same"}, at["qa.target-same-as-source"])
}
