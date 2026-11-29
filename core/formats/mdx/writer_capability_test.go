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

// The MDX writer declares what Markdown keeps of a block of prose. A JSX
// text child holds no white space at its ends either: the reader leaves the
// white space beside a tag in the skeleton (#3880). An attribute value holds
// what its quotes hold.
func TestWriterKeepsAJSXAttributeValueWhole(t *testing.T) {
	w := NewWriter()
	padded := []model.Run{model.TextR(" Click ")}
	kept := func(b *model.Block) string {
		return model.RunsEditText(w.KeptRuns(b, padded))
	}
	attr := &model.Block{Type: "jsx-text", Properties: map[string]string{BlockPropAttr: "label"}}
	assert.Equal(t, "Click", kept(&model.Block{}), "a paragraph holds no white space at its ends")
	assert.Equal(t, "Click", kept(&model.Block{Type: "jsx-text"}), "a text child holds no white space at its ends")
	assert.Equal(t, " Click ", kept(attr))
}
