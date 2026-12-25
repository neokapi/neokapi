package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPicture_ThroughAStream(t *testing.T) {
	for name, p := range map[string]Picture{
		"in a text": {Part: "word/media/a.png", At: PictureInText, Code: "c1", Text: "A pier", Captioned: true, Width: 300, Height: 200,
			Crop: Crop{Left: 0.1, Bottom: 0.25}},
		"in a cell":  {Part: "xl/media/a.png", At: PictureBelow, Row: 3, Column: 2},
		"on a slide": {Part: "ppt/media/a.png", At: PictureBelow, Slide: 4},
		"linked":     {Address: "https://example.com/a.png", At: PictureAbove, Text: "A pier"},
		"never held": {At: PictureBelow},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := NewPictureMedia("picture1", p).Picture()
			assert.True(t, ok)
			assert.Equal(t, p, got)
		})
	}
}

// TestPicture_LoadsNothing: whoever loads or shows media finds none here, wherever
// the document says the picture is.
func TestPicture_LoadsNothing(t *testing.T) {
	m := NewPictureMedia("picture1", Picture{Part: "word/media/a.png", Address: "file:///etc/a.png", At: PictureBelow})
	assert.False(t, m.HasContent())
	assert.Empty(t, m.URI+m.Filename+m.MimeType+m.BlobKey)
}

// TestPicture_Claims: a size no picture has, and a crop that leaves nothing, are
// none.
func TestPicture_Claims(t *testing.T) {
	m := NewPictureMedia("picture1", Picture{Part: "a.png", At: PictureBelow, Width: MostPicturePixels + 1, Height: -1,
		Crop: Crop{Left: 0.6, Right: 0.6}})
	got, _ := m.Picture()
	assert.Equal(t, Picture{Part: "a.png", At: PictureBelow}, got)

	m.Properties["picture.width"], m.Properties["picture.row"] = "99999999", "-2"
	m.Properties["picture.crop"] = "NaN 0 0 0"
	got, _ = m.Picture()
	assert.Equal(t, Picture{Part: "a.png", At: PictureBelow}, got)
}

// TestPicture_OtherMedia: the bytes of a picture, or a picture somebody else wrote
// down, say nothing of a place.
func TestPicture_OtherMedia(t *testing.T) {
	for _, m := range []*Media{nil, {}, {ID: "a", MimeType: "image/png"}, {Properties: map[string]string{"picture.at": "nowhere"}}} {
		_, ok := m.Picture()
		assert.False(t, ok)
	}
}
