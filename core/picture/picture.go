// Package picture decides which pictures of a document a surface may draw.
//
// A document names its pictures and says what they are, and either can be wrong.
// So the kind and the size of a picture come from its first bytes, before anything
// decodes it.
package picture

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/webp"
)

// MaxBytes and MaxPixels are the largest picture anybody draws. MaxBytes counts
// the picture itself, and not what it takes up in a package that compresses it.
const (
	MaxBytes  = 10 << 20
	MaxPixels = 40_000_000
)

var (
	// ErrKind is a picture of a kind that is not drawn, or none at all.
	ErrKind = errors.New("picture: not a kind that is drawn")
	// ErrTooLarge is a picture over MaxBytes or MaxPixels.
	ErrTooLarge = errors.New("picture: too large to draw")
)

// Image is a picture that may be drawn.
type Image struct {
	// Type is its media type, as its bytes say.
	Type          string
	Width, Height int
	Data          []byte
}

// kinds are the kinds that are drawn: each has pixels alone, and nothing in it
// runs or loads anything.
var kinds = []struct {
	mime, magic string
	// at is where the magic stands.
	at     int
	config func(io.Reader) (image.Config, error)
}{
	{"image/png", "\x89PNG\r\n\x1a\n", 0, png.DecodeConfig},
	{"image/jpeg", "\xff\xd8\xff", 0, jpeg.DecodeConfig},
	{"image/gif", "GIF8", 0, gif.DecodeConfig},
	{"image/webp", "WEBP", 8, webp.DecodeConfig},
}

// Read reads a picture from r, or says with ErrKind or ErrTooLarge why it is not
// drawn. It reads no further than MaxBytes.
func Read(r io.Reader) (*Image, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read picture: %w", err)
	}
	if len(data) > MaxBytes {
		return nil, ErrTooLarge
	}
	for _, k := range kinds {
		if len(data) < k.at+len(k.magic) || string(data[k.at:k.at+len(k.magic)]) != k.magic {
			continue
		}
		c, err := k.config(bytes.NewReader(data))
		if err != nil || c.Width <= 0 || c.Height <= 0 {
			return nil, ErrKind
		}
		if c.Width > MaxPixels/c.Height {
			return nil, ErrTooLarge
		}
		return &Image{Type: k.mime, Width: c.Width, Height: c.Height, Data: data}, nil
	}
	return nil, ErrKind
}
