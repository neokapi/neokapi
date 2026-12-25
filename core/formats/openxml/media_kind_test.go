package openxml

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
)

// TestDetectMediaMIME_Kind: what Word and PowerPoint keep in their media folder is a
// picture, video or sound by its name, and anything else is of no kind.
func TestDetectMediaMIME_Kind(t *testing.T) {
	for kind, names := range map[model.MediaKind][]string{
		model.KindPicture: {"a.png", "a.JPG", "a.jfif", "a.emf", "a.wmf", "a.svg", "a.tif", "a.wdp", "a.webp"},
		model.KindVideo:   {"a.mp4", "a.M4V", "a.mov", "a.wmv", "a.avi", "a.mpg", "a.webm"},
		model.KindSound:   {"a.mp3", "a.m4a", "a.WAV", "a.wma", "a.aif", "a.mid"},
		"":                {"a.glb", "a.bin", "a"},
	} {
		for _, name := range names {
			assert.Equal(t, kind, model.MediaKindOf(detectMediaMIME("word/media/"+name)), name)
		}
	}
}
