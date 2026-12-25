package model

import (
	"slices"
	"strconv"
	"strings"
)

// PicturePlace is where a picture stands to a block of its document.
type PicturePlace string

const (
	// PictureInText is a picture among the words of the block. An inline code of
	// the block stands for it.
	PictureInText PicturePlace = "in_text"
	// PictureAbove is a picture right above the block, which describes it.
	PictureAbove PicturePlace = "above"
	// PictureBelow is a picture between the block and the next one. One in a table
	// says in which cell.
	PictureBelow PicturePlace = "below"
)

// PicturePlaces lists the places, in the order they are documented.
var PicturePlaces = []PicturePlace{PictureInText, PictureAbove, PictureBelow}

// Picture is how a document shows a picture in one place. It never holds the
// picture itself, and it is no part of a text: no key and no hash of a block
// depends on it.
//
// A reader sends it on a PartMedia of its own (NewPictureMedia), right after the
// block At is about. A picture before the first block of a document comes before
// that block.
type Picture struct {
	// Part names what holds the picture: the entry of a package, such as
	// word/media/image1.png. Two places that show the same picture name the same
	// part. It is empty for a picture the document only links to.
	Part string
	// Address is where a picture the document links to is, and nobody loads it on
	// the document's word.
	Address string
	// Text is the alternative text, and Captioned says that a block of the
	// document holds it, so that a reader meets it there.
	Text      string
	Captioned bool
	At        PicturePlace
	// Code is the id of the inline code, for a picture in a text.
	Code string
	// Row and Column are the cell of its table the picture begins in, from 1, and
	// 0 for a picture in no table.
	Row, Column int
	// Slide is the number of the slide the picture is on, from 1, where that slide
	// has no text. Any other picture is 0, and stands on the slide of its block.
	Slide int
	// Width and Height are the size the document shows it at, in pixels of 1/96
	// inch, and 0 where the document does not say.
	Width, Height int
	// Crop is how much of the picture the document leaves out.
	Crop Crop
}

// Crop is the share of a picture left out on each side, from 0 to 1.
type Crop struct {
	Left   float64 `json:"left,omitempty"`
	Top    float64 `json:"top,omitempty"`
	Right  float64 `json:"right,omitempty"`
	Bottom float64 `json:"bottom,omitempty"`
}

// checked is c, or no crop where it leaves nothing of the picture.
func (c Crop) checked() Crop {
	in := func(v float64) bool { return v >= 0 && v < 1 }
	if !in(c.Left) || !in(c.Top) || !in(c.Right) || !in(c.Bottom) || !in(c.Left+c.Right) || !in(c.Top+c.Bottom) {
		return Crop{}
	}
	return c
}

// MostPicturePixels is the most a side of a picture measures. A larger number in a
// document is no size.
const MostPicturePixels = 20_000

// checkedPixels is n, or 0 where it is no size.
func checkedPixels(n int) int {
	if n < 0 || n > MostPicturePixels {
		return 0
	}
	return n
}

// The properties of a Media that stands for a picture in its place.
const (
	propPictureAt        = "picture.at"
	propPictureCode      = "picture.code"
	propPictureAddress   = "picture.address"
	propPictureCaptioned = "picture.captioned"
	propPictureRow       = "picture.row"
	propPictureColumn    = "picture.column"
	propPictureSlide     = "picture.slide"
	propPictureWidth     = "picture.width"
	propPictureHeight    = "picture.height"
	propPictureCrop      = "picture.crop"
	propPicturePart      = "picture.part"
)

// NewPictureMedia returns the Media that carries p through a stream of parts. id
// tells it from the other media of the document. It has no content, and neither a
// URI nor a file name: whoever loads media by those must not take it for one.
func NewPictureMedia(id string, p Picture) *Media {
	m := &Media{ID: id, AltText: p.Text, Properties: map[string]string{propPictureAt: string(p.At)}}
	for name, v := range map[string]string{propPicturePart: p.Part, propPictureAddress: p.Address, propPictureCode: p.Code} {
		if v != "" {
			m.Properties[name] = v
		}
	}
	if p.Captioned {
		m.Properties[propPictureCaptioned] = "true"
	}
	for name, n := range map[string]int{
		propPictureRow: p.Row, propPictureColumn: p.Column, propPictureSlide: p.Slide,
		propPictureWidth: checkedPixels(p.Width), propPictureHeight: checkedPixels(p.Height),
	} {
		if n > 0 {
			m.Properties[name] = strconv.Itoa(n)
		}
	}
	if c := p.Crop.checked(); c != (Crop{}) {
		sides := make([]string, 0, 4)
		for _, v := range []float64{c.Left, c.Top, c.Right, c.Bottom} {
			sides = append(sides, strconv.FormatFloat(v, 'g', 6, 64))
		}
		m.Properties[propPictureCrop] = strings.Join(sides, " ")
	}
	return m
}

// Picture returns the picture m stands for, and false for any other media, such
// as the bytes of one.
func (m *Media) Picture() (Picture, bool) {
	if m == nil {
		return Picture{}, false
	}
	at := PicturePlace(m.Properties[propPictureAt])
	if !slices.Contains(PicturePlaces, at) {
		return Picture{}, false
	}
	num := func(name string) int {
		n, err := strconv.Atoi(m.Properties[name])
		if err != nil || n < 0 {
			return 0
		}
		return n
	}
	p := Picture{
		Part: m.Properties[propPicturePart], Address: m.Properties[propPictureAddress],
		Text: m.AltText, Captioned: m.Properties[propPictureCaptioned] == "true",
		At: at, Code: m.Properties[propPictureCode],
		Row: num(propPictureRow), Column: num(propPictureColumn), Slide: num(propPictureSlide),
		Width: checkedPixels(num(propPictureWidth)), Height: checkedPixels(num(propPictureHeight)),
	}
	if sides := strings.Fields(m.Properties[propPictureCrop]); len(sides) == 4 {
		var v [4]float64
		for i, s := range sides {
			v[i], _ = strconv.ParseFloat(s, 64)
		}
		p.Crop = Crop{Left: v[0], Top: v[1], Right: v[2], Bottom: v[3]}.checked()
	}
	return p, true
}
