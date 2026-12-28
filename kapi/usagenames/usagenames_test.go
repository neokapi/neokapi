package usagenames

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const repoRoot = "../.."

// Usage data contains only names in names.json, so a command, option, format,
// flow or MCP tool that is missing there would be reported as "other" and look
// unused.
func TestNamesMatchTheProgram(t *testing.T) {
	want, err := JSON(repoRoot)
	require.NoError(t, err)
	got, err := os.ReadFile(filepath.Join(repoRoot, File))
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got), "run: make telemetry-names")
}
