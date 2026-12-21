package cuetext

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shape writes runs as a compact string: text as is, a paired code as
// [id ... /id], a placeholder as {id:data}.
func shape(runs []model.Run) string {
	var b strings.Builder
	for _, r := range runs {
		switch r.Kind() {
		case model.RunKindText:
			b.WriteString(r.Text.Text)
		case model.RunKindPcOpen:
			b.WriteString("[" + r.PcOpen.ID + " " + r.PcOpen.Data + "]")
		case model.RunKindPcClose:
			b.WriteString("[/" + r.PcClose.ID + " " + r.PcClose.Data + "]")
		case model.RunKindPh:
			b.WriteString("{" + r.Ph.ID + ":" + r.Ph.Data + "}")
		case model.RunKindSub, model.RunKindPlural, model.RunKindSelect:
			b.WriteString("?" + string(r.Kind())) // no cue makes one; shown so a test sees it
		}
	}
	return b.String()
}

func TestParseWebVTT(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"plain", "Hello there", "Hello there"},
		{"italic", "The <i>finest</i> bread.", "The [1 <i>]finest[/1 </i>] bread."},
		{"class", "<c.loud.red>Hey</c>", "[1 <c.loud.red>]Hey[/1 </c>]"},
		{"voice closed", "<v Chef Anna>Taste</v>", "[1 <v Chef Anna>]Taste[/1 </v>]"},
		{"voice open", "<v Chef>Taste this", "{1:<v Chef>}Taste this"},
		{"lang", "<lang fr>pain</lang>", "[1 <lang fr>]pain[/1 </lang>]"},
		{"ruby", "<ruby>漢<rt>kan</rt></ruby>", "[1 <ruby>]漢[2 <rt>]kan[/2 </rt>][/1 </ruby>]"},
		{"ruby implicit rt close", "<ruby>漢<rt>kan</ruby>", "{1:<ruby>}漢{2:<rt>}kan{3:</ruby>}"},
		{"timestamps", "One <00:00:01.500>two <01:00:02.000>three", "One {1:<00:00:01.500>}two {2:<01:00:02.000>}three"},
		{"references", "Tom &amp; Jerry &lt;3 &nbsp;", "Tom {1:&amp;} Jerry {2:&lt;}3 {3:&nbsp;}"},
		{"bare ampersand and angle", "a & b < c > d", "a & b < c > d"},
		{"unknown tag", "<span>x</span> <B>y</B> <v0>z</v>", "{1:<span>}x{2:</span>} {3:<B>}y{4:</B>} {5:<v0>}z{6:</v>}"},
		{"not a tag", "a <> b <3 c", "a <> b <3 c"},
		{"crossed", "<b><i>x</b></i>", "{1:<b>}[2 <i>]x{3:</b>}[/2 </i>]"},
		{"line break", "<i>one\ntwo</i>", "[1 <i>]one\ntwo[/1 </i>]"},
		{"tag across lines is text", "<v Bob\n>x", "<v Bob\n>x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runs := Parse(tc.in, WebVTT)
			assert.Equal(t, tc.want, shape(runs))
			assert.Equal(t, tc.in, model.RenderRunsWithData(runs), "the codes hold the bytes the text held")
		})
	}
}

func TestParseSRT(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"tags", "<b>Bold</b> and <u>underline</u>", "[1 <b>]Bold[/1 </b>] and [2 <u>]underline[/2 </u>]"},
		{"upper case", "<I>Loud</I>", "[1 <I>]Loud[/1 </I>]"},
		{"font", `<font color="#ff0000">red</font>`, `[1 <font color="#ff0000">]red[/1 </font>]`},
		{"braces", "{i}tilted{/i}", "[1 {i}]tilted[/1 {/i}]"},
		{"override", `{\an8}On top`, `{1:{\an8}}On top`},
		{"brace and tag do not pair", "{b}x</b>", "{1:{b}}x{2:</b>}"},
		{"no references", "Tom &amp; Jerry", "Tom &amp; Jerry"},
		{"vtt-only tags are text", "<v Bob>x</v>", "<v Bob>x</v>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runs := Parse(tc.in, SRT)
			assert.Equal(t, tc.want, shape(runs))
			assert.Equal(t, tc.in, model.RenderRunsWithData(runs))
		})
	}
}

func TestParseTypesTheSharedElements(t *testing.T) {
	t.Parallel()
	runs := Parse("<b>a</b><i>b</i><u>c</u><c>d</c>", WebVTT)
	var types []string
	for _, r := range runs {
		if r.PcOpen != nil {
			types = append(types, r.PcOpen.Type+"/"+r.PcOpen.SubType)
		}
	}
	assert.Equal(t, []string{"fmt:bold/vtt:b", "fmt:italic/vtt:i", "fmt:underline/vtt:u", "code:markup/vtt:c"}, types)
	ref := Parse("&amp;", WebVTT)[0].Ph
	require.NotNil(t, ref)
	got, ok := model.CharacterReference(ref)
	assert.True(t, ok)
	assert.Equal(t, "&", got)
}

func TestRender(t *testing.T) {
	t.Parallel()
	source := Parse("The <i>finest</i> bread &amp; a < b.", WebVTT)

	text, asRead, err := Render(source, source, WebVTT)
	require.NoError(t, err)
	assert.True(t, asRead)
	assert.Equal(t, "The <i>finest</i> bread &amp; a < b.", text)

	// A translation keeps the source's codes; its own text is escaped.
	target := []model.Run{
		model.TextR("Le "), source[1], model.TextR("meilleur"), source[3], model.TextR(" pain & <b>x</b> -> y"),
	}
	text, asRead, err = Render(target, source, WebVTT)
	require.NoError(t, err)
	assert.False(t, asRead)
	assert.Equal(t, "Le <i>meilleur</i> pain &amp; &lt;b&gt;x&lt;/b&gt; -&gt; y", text)
	assert.Equal(t, "Le [1 <i>]meilleur[/1 </i>] pain {2:&amp;} {3:&lt;}b{4:&gt;}x{5:&lt;}/b{6:&gt;} -{7:&gt;} y", shape(Parse(text, WebVTT)),
		"the escaped text reads back as text")

	srtSource := Parse("The <i>finest</i> bread.", SRT)
	_, _, err = Render([]model.Run{model.TextR("Le <b>pain</b>")}, srtSource, SRT)
	var markup *MarkupInTextError
	require.ErrorAs(t, err, &markup)
	text, _, err = Render([]model.Run{model.TextR("Le "), srtSource[1], model.TextR("pain & a < b"), srtSource[3]}, srtSource, SRT)
	require.NoError(t, err)
	assert.Equal(t, "Le <i>pain & a < b</i>", text)
}

// FuzzParse checks that cue text reads into runs that render back to it, and
// that escaped text reads back as the same text.
func FuzzParse(f *testing.F) {
	for _, s := range []string{"<v Bob><i>x</i></v> &amp; <00:01.000>", "{b}x{/b} <font color=\"r\">y</font>", "a < b & c >", "<ruby>a<rt>b</ruby>"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, d := range []Dialect{WebVTT, SRT} {
			runs := Parse(s, d)
			if got := model.RenderRunsWithData(runs); got != s {
				t.Fatalf("dialect %d: %q renders as %q", d, s, got)
			}
			text, asRead, err := Render(runs, runs, d)
			if err != nil || !asRead || text != s {
				t.Fatalf("dialect %d: unedited %q rendered %q %v %v", d, s, text, asRead, err)
			}
		}
		escaped, _, err := Render([]model.Run{model.TextR(s + "!")}, nil, WebVTT)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range Parse(escaped, WebVTT) {
			if r.PcOpen != nil || r.PcClose != nil || r.Ph != nil && r.Ph.Type != "code:entity" {
				t.Fatalf("escaped text %q reads markup %+v", escaped, r)
			}
		}
	})
}
