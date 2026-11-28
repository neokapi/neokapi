package mdx

import (
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
)

// The MDX writer replays its own file's skeleton and cannot write ESM, JSX or
// expressions from the content model, so it declares itself skeleton-bound:
// not a conversion target. A document headed for MDX converts to Markdown.
func TestWriterIsSkeletonBound(t *testing.T) {
	w := NewWriter()
	assert.Equal(t, "mdx", w.Name())
	assert.False(t, w.Generative(), "mdx must not be offered as a kconv target")
	var _ format.SkeletonStoreConsumer = w
}

// The MDX writer declares what Markdown keeps of a block of prose. It declares
// nothing for the text child of a JSX element: a space at its end is written
// beside the tag, where JSX renders it, so the format does not drop it.
func TestWriterKeepsAJSXTextChildWhole(t *testing.T) {
	w := NewWriter()
	padded := []model.Run{model.TextR(" Click ")}
	kept := func(typ string) string {
		return model.RunsEditText(w.KeptRuns(&model.Block{Type: typ}, padded))
	}
	assert.Equal(t, "Click", kept(""), "a paragraph holds no white space at its ends")
	assert.Equal(t, " Click ", kept("jsx-text"))
}
