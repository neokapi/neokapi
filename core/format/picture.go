package format

import (
	"io"

	"github.com/neokapi/neokapi/core/model"
)

// PictureOpener is a reader whose documents hold their pictures, as an Office file
// does. Its stream says where each one stands (model.Picture).
type PictureOpener interface {
	// OpenPicture opens the picture of doc that model.Picture.Part names. The
	// caller closes it, and keeps doc open until then. What it gives is what the
	// document holds, of any kind and size: picture.Read decides whether a surface
	// draws it. The error is fs.ErrNotExist for a part the document does not hold.
	OpenPicture(doc *model.RawDocument, part string) (io.ReadCloser, error)
}
