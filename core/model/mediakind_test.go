package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMediaKindOf(t *testing.T) {
	for mime, want := range map[string]MediaKind{
		"image/png": KindPicture, "image/x-emf": KindPicture, " Video/MP4": KindVideo, "audio/wav; rate=8000": KindSound,
		"application/octet-stream": "", "": "", "imagery": "",
	} {
		assert.Equal(t, want, MediaKindOf(mime), mime)
	}
}
