package picture

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// claiming is a PNG whose first bytes say it is w by h, and that holds nothing.
func claiming(w, h uint32) []byte {
	head := []byte("IHDR")
	head = binary.BigEndian.AppendUint32(head, w)
	head = binary.BigEndian.AppendUint32(head, h)
	head = append(head, 8, 2, 0, 0, 0)
	out := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13)
	out = append(out, head...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(head))
}

func TestRead(t *testing.T) {
	small := image.NewPaletted(image.Rect(0, 0, 3, 2), color.Palette{color.Black, color.White})
	encode := func(write func(io.Writer) error) []byte {
		var b bytes.Buffer
		require.NoError(t, write(&b))
		return b.Bytes()
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRiQAAABXRUJQVlA4IBgAAAAwAQCdASoBAAEAAwA0JaQAA3AA/vuUAAA=")
	require.NoError(t, err)
	for name, tt := range map[string]struct {
		data []byte
		mime string
		w, h int
		err  error
	}{
		"png":  {encode(func(w io.Writer) error { return png.Encode(w, small) }), "image/png", 3, 2, nil},
		"jpeg": {encode(func(w io.Writer) error { return jpeg.Encode(w, small, nil) }), "image/jpeg", 3, 2, nil},
		"gif":  {encode(func(w io.Writer) error { return gif.Encode(w, small, nil) }), "image/gif", 3, 2, nil},
		"webp": {webp, "image/webp", 1, 1, nil},

		"nothing":                 {nil, "", 0, 0, ErrKind},
		"a page":                  {[]byte("<!doctype html><script>alert(1)</script>"), "", 0, 0, ErrKind},
		"an SVG":                  {[]byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`), "", 0, 0, ErrKind},
		"a Windows metafile":      {[]byte("\x01\x00\x00\x00\x6c\x00\x00\x00 EMF"), "", 0, 0, ErrKind},
		"a PNG cut off":           {[]byte("\x89PNG\r\n\x1a\n"), "", 0, 0, ErrKind},
		"40 megapixels":           {claiming(8000, 5000), "image/png", 8000, 5000, nil},
		"one row more":            {claiming(8000, 5001), "", 0, 0, ErrTooLarge},
		"far too large":           {claiming(1<<20, 1<<20), "", 0, 0, ErrTooLarge},
		"no width":                {claiming(0, 10), "", 0, 0, ErrKind},
		"more bytes than allowed": {append(claiming(1, 1), make([]byte, MaxBytes)...), "", 0, 0, ErrTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Read(bytes.NewReader(tt.data))
			require.ErrorIs(t, err, tt.err)
			if tt.err != nil {
				assert.Nil(t, got)
				return
			}
			assert.Equal(t, []any{tt.mime, tt.w, tt.h}, []any{got.Type, got.Width, got.Height})
			assert.Equal(t, tt.data, got.Data)
		})
	}
}

// TestRead_StopsAtTheLimit: a picture that never ends is read no further than the
// largest one there is.
func TestRead_StopsAtTheLimit(t *testing.T) {
	read := &counted{r: io.MultiReader(bytes.NewReader(claiming(1, 1)), endless{})}
	_, err := Read(read)
	require.ErrorIs(t, err, ErrTooLarge)
	assert.LessOrEqual(t, read.n, MaxBytes+1)
}

func TestRead_Failure(t *testing.T) {
	_, err := Read(io.MultiReader(strings.NewReader("\x89PNG"), failing{}))
	require.ErrorIs(t, err, io.ErrClosedPipe)
}

type endless struct{}

func (endless) Read(p []byte) (int, error) { return len(p), nil }

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, io.ErrClosedPipe }

type counted struct {
	r io.Reader
	n int
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}
