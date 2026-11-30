package markdown_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParagraphOfWhitespaceAndInlineHTMLEmitsNoBlock covers a quote whose
// paragraph is a vertical tab and, on a marked second line, an inline tag:
// ">" and a vertical tab over "><A>". The tag is markup with no text and the
// rebuild drops it, so the block's only content was the continuation marker
// baked into its text, and rebuilt as a quote of a vertical tab it read back
// as no block. A paragraph of whitespace and inline HTML emits no block, as
// one of whitespace alone does; its bytes replay from the skeleton.
func TestParagraphOfWhitespaceAndInlineHTMLEmitsNoBlock(t *testing.T) {
	t.Parallel()
	for _, in := range []string{">\v\n><A>", "\v<A>", "<A> \n<B>"} {
		require.Equal(t, in, roundtripWithSkeleton(t, in), "skeleton path is not byte-exact")
		assert.Empty(t, readBlockTexts(t, in), "input %q", in)
	}
	// Text beside the tag is content.
	assert.Equal(t, []string{"a"}, readBlockTexts(t, "<A>a"))
}

// TestParagraphOfLinkedImageKeepsItsAltText covers #3965, the shape of
// Okapi's img_w_alt_attr_original.md and multiple-segments.md: an "<a>" that
// wraps an "<img>" on a line of its own. The line is a paragraph of inline
// HTML rather than an HTML block, and the image's alt attribute is text the
// reader extracts, as Okapi's HTML subfilter does. The paragraph is content,
// not whitespace and markup, so it emits a block of the alt text.
func TestParagraphOfLinkedImageKeepsItsAltText(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{
			"img_w_alt_attr_original.md",
			"We want the alt attribute in img tag translatable.\n\n" +
				"An img tag in a HTML_BLOCK:\n\n" +
				"<div><img src=\"foo.jpg\" alt=\"alt text in img tag within a div\"></div>\n\n" +
				"An img tag in a HTML_INLINE:\n\n" +
				"<img src=\"foo.jpg\" alt=\"alt text in a single line HTML element\">\n\n" +
				"An hyperlinked img tag:\n\n" +
				"<a href=\"bar.html\"><img src=\"foo.jpg\" alt=\"alt text in an img tag that is hyperlinked.\"></a>\n\n\n",
			[]string{
				"We want the alt attribute in img tag translatable.",
				"An img tag in a HTML_BLOCK:",
				"alt text in img tag within a div",
				"An img tag in a HTML_INLINE:",
				"alt text in a single line HTML element",
				"An hyperlinked img tag:",
				"alt text in an img tag that is hyperlinked.",
			},
		},
		{
			"multiple-segments.md",
			"Let's throw in a <b>tag Translatable</b> to see what happen Translatable\n\n" +
				"<a href=\"http://www.youtube.com/watch?feature=player_embedded&v=YOUTUBE_VIDEO_ID_HERE\" target=\"_blank\">" +
				"<img src=\"http://img.youtube.com/vi/YOUTUBE_VIDEO_ID_HERE/0.jpg\" alt=\"IMAGE ALT TEXT HERE\" width=\"240\" height=\"180\" border=\"10\" /></a>\n",
			[]string{
				"Let's throw in a tag Translatable to see what happen Translatable",
				"IMAGE ALT TEXT HERE",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.input, roundtripWithSkeleton(t, tc.input), "skeleton path is not byte-exact")
			assert.Equal(t, tc.want, readBlockTexts(t, tc.input))
			assertRebuildKeepsItsBlocks(t, tc.input)
		})
	}
	// A tag whose translatable attribute holds whitespace alone has no text.
	assert.Empty(t, readBlockTexts(t, "<a href=\"x\"><img src=\"y\" alt=\" \"></a>\n"))
}
