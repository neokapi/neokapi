package project

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A person copies these commands into a shell, and the names in them come from
// the folder kapi runs in. Each is one line and one argument there.
func TestCopiedCommandsQuoteTheNamesInThem(t *testing.T) {
	const root = "/src/a b\x1b[2K$(id)\nc"
	const quoted = `$'/src/a b\x1b[2K$(id)\x0ac'`

	assert.Equal(t, "kapi store import "+quoted, importCommandFor(root+"/voice.yaml"))
	assert.Equal(t, "kapi store import context", importCommandFor("context/voice.yaml"))
	assert.Equal(t, "kapi store import", importCommandFor(".kapi/voice.yaml"))
	assert.Contains(t, earlierAtPathMessage(Layout{Root: root}), "`kapi state relink --from "+quoted+"`")
}
