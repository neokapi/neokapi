package connector

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestWriteFirstAssets: a person reads which kinds of media went, whichever they were.
func TestWriteFirstAssets(t *testing.T) {
	for want, kinds := range map[string][]string{
		"pictures":                               {"picture"},
		"video":                                  {"video"},
		"sound":                                  {"sound"},
		"other media":                            {""},
		"pictures and video":                     {"video", "picture"},
		"pictures, video and sound":              {"sound", "video", "picture"},
		"pictures, video, sound and other media": {"", "sound", "video", "picture"},
	} {
		var out strings.Builder
		WriteFirstAssets(&out, kinds)
		assert.Equal(t, "This is the first push from this checkout that sends the "+want+" inside your Word and PowerPoint files.\n"+
			"To keep them out, set `assets: {enabled: false}` in kapi.yaml.\n", out.String())
	}
	var out strings.Builder
	WriteFirstAssets(&out, nil)
	assert.Empty(t, out.String())
}

func TestWriteAssetsTooLarge(t *testing.T) {
	var out strings.Builder
	WriteAssetsTooLarge(&out, nil)
	assert.Empty(t, out.String())
	WriteAssetsTooLarge(&out, []string{"a.pptx: intro.mp4 (120.0 MB)", "b.pptx: a\x1b[31m.mp4 (90.0 MB)", "c", "d", "e", "f", "g"})
	assert.Contains(t, out.String(), "Left out 7 media file(s) over the size limit in kapi.yaml:\n  a.pptx: intro.mp4 (120.0 MB)\n")
	assert.Contains(t, out.String(), "  and 2 more\n")
	assert.NotContains(t, out.String(), "\x1b")
}
