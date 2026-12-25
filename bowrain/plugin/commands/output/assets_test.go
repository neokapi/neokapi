package output

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPushOutput_TellsWhatMediaWent: the text and the JSON of a push both say which
// kinds of media it sent for the first time, and what stayed out for its size.
func TestPushOutput_TellsWhatMediaWent(t *testing.T) {
	out := PushOutput{AssetsPushed: 2, AssetsFirst: []string{"picture", "video"}, AssetsTooLarge: []string{"deck.pptx: intro.mp4 (90.0 MB)"}}
	var text strings.Builder
	out.formatAssets(&text)
	assert.Equal(t, `Uploaded 2 media asset(s)
This is the first push from this checkout that sends the pictures and video inside your Word and PowerPoint files.
To keep them out, set `+"`assets: {enabled: false}`"+` in kapi.yaml.
Left out 1 media file(s) over the size limit in kapi.yaml:
  deck.pptx: intro.mp4 (90.0 MB)
`, text.String())

	data, err := json.Marshal(out)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"assets_first":["picture","video"]`)
	assert.Contains(t, string(data), `"assets_too_large":["deck.pptx: intro.mp4 (90.0 MB)"]`)

	text.Reset()
	PushOutput{AssetsTooLarge: out.AssetsTooLarge}.formatAssets(&text)
	assert.Contains(t, text.String(), "intro.mp4", "also when nothing else went")
}
