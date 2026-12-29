package connector

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
)

// The text of a pull request names the files of its own repository, and gives
// the number of the others.
func TestLeftOutNote(t *testing.T) {
	assert.Empty(t, leftOutNote(nil))
	assert.Equal(t, `

### Not in this delivery

- `+"`a.fr.md`"+`: the source file no longer contains the translated blocks
- `+"`b ' @team.fr.md`"+`: the source file is not in this repository
- `+"`fr/app.json`"+`: 1 block left as it is. The file has no entry for it, or its translation may be for an earlier text
- 2 files of the project with no source file in this repository`,
		leftOutNote([]platconn.LeftOut{
			{Path: "a.fr.md", Reason: platconn.LeftOutOtherText},
			{Path: "b\n` @team.fr.md", Reason: platconn.LeftOutNeedsDocument},
			{Path: "elsewhere/x.fr.md", Reason: platconn.LeftOutNotHere},
			{Path: "elsewhere/y.fr.md", Reason: platconn.LeftOutNotHere},
			{Path: "fr/app.json", Reason: platconn.LeftOutPartly, Texts: 1},
		}))

	var many []platconn.LeftOut
	for i := range maxNamedLeftOut + 5 {
		many = append(many, platconn.LeftOut{Path: fmt.Sprintf("%02d.fr.md", i), Reason: platconn.LeftOutUnreadable})
	}
	note := leftOutNote(many)
	assert.Equal(t, maxNamedLeftOut, strings.Count(note, ".fr.md"))
	assert.True(t, strings.HasSuffix(note, "\n- and 5 files more"), note)
}

// Every reason says something to whoever reads the pull request.
func TestLeftOutWhyAnswersEveryReason(t *testing.T) {
	for _, r := range []platconn.LeftOutReason{
		platconn.LeftOutNeedsDocument, platconn.LeftOutOtherText, platconn.LeftOutOtherLanguage, platconn.LeftOutUnreadable,
		platconn.LeftOutLink,
	} {
		assert.NotEmpty(t, leftOutWhy[r], r)
	}
}
