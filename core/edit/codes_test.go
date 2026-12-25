package edit

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pair(id, typ, data, closing string, attrs map[string]string, inside ...model.Run) []model.Run {
	out := []model.Run{model.PcOpenR(model.PcOpenRun{ID: id, Type: typ, Data: data, Attrs: attrs})}
	out = append(out, inside...)
	return append(out, model.Run{PcClose: &model.PcCloseRun{ID: id, Type: typ, Data: closing}})
}

func sentence(before string, codes []model.Run, after string) []model.Run {
	out := append([]model.Run{model.TextR(before)}, codes...)
	return append(out, model.TextR(after))
}

// markdownLink writes its address in the code, and wordLink names it by a
// number.
func markdownLink(address, text string) []model.Run {
	return pair("1", "link:hyperlink", "[", "]("+address+")", map[string]string{model.AttrHref: address}, model.TextR(text))
}

func wordLink(number, address, text string) []model.Run {
	return pair("1", "link:hyperlink", `<w:hyperlink r:id="`+number+`">`, "</w:hyperlink>", map[string]string{model.AttrHref: address}, model.TextR(text))
}

func htmlLink(address, quote, text string) []model.Run {
	return pair("1", "link:hyperlink", "<a href="+quote+address+quote+">", "</a>", map[string]string{model.AttrHref: address}, model.TextR(text))
}

func ph(typ, data, equiv string, attrs map[string]string) []model.Run {
	return []model.Run{model.PhR(model.PlaceholderRun{ID: "1", Type: typ, Data: data, Equiv: equiv, Attrs: attrs})}
}

func TestWithCodesOf(t *testing.T) {
	read := func(codes []model.Run) []model.Run { return sentence("Read ", codes, " first") }
	lies := func(codes []model.Run) []model.Run { return sentence("Les ", codes, " først") }
	alt := func(alt, src, data string) []model.Run {
		return ph("media:image", data, "", map[string]string{model.AttrAlt: alt, model.AttrSrc: src})
	}
	const a, b, na = "https://a.example/a", "https://a.example/b", "https://a.example/nb/a"

	for _, tc := range []struct {
		name                     string
		source, original, answer []model.Run
		// want is nil when the answer cannot be written for the text.
		want    []model.Run
		recoded bool
	}{
		{
			name:   "no codes",
			source: []model.Run{model.TextR("Read")}, original: []model.Run{model.TextR("Read")}, answer: []model.Run{model.TextR("Les")},
			want: []model.Run{model.TextR("Les")},
		},
		{
			name:   "the same link",
			source: read(markdownLink(a, "it")), original: read(markdownLink(a, "it")), answer: lies(markdownLink(a, "den")),
			want: lies(markdownLink(a, "den")),
		},
		{
			name:   "another link",
			source: read(markdownLink(b, "it")), original: read(markdownLink(a, "it")), answer: lies(markdownLink(a, "den")),
			want: lies(markdownLink(b, "den")), recoded: true,
		},
		{
			name:   "an address changed for the language stays with the same link",
			source: read(markdownLink(a, "it")), original: read(markdownLink(a, "it")), answer: lies(markdownLink(na, "den")),
			want: lies(markdownLink(na, "den")),
		},
		{
			name:   "an address changed for the language does not reach another link",
			source: read(markdownLink(b, "it")), original: read(markdownLink(a, "it")), answer: lies(markdownLink(na, "den")),
			want: lies(markdownLink(b, "den")), recoded: true,
		},
		{
			name:   "a changed address goes from Markdown into HTML",
			source: read(htmlLink(a, `"`, "it")), original: read(markdownLink(a, "it")), answer: lies(markdownLink(na, "den")),
			want: lies(htmlLink(na, `"`, "den")),
		},
		{
			name:   "one with a quote does not",
			source: read(htmlLink(a, `"`, "it")), original: read(markdownLink(a, "it")), answer: lies(markdownLink(na+`"title="x`, "den")),
			want: lies(htmlLink(a, `"`, "den")), recoded: true,
		},
		{
			name:   "one with a bracket does not",
			source: read(markdownLink(a, "it")), original: read(htmlLink(a, `"`, "it")), answer: lies(htmlLink(na+"(1)", `"`, "den")),
			want: lies(markdownLink(a, "den")), recoded: true,
		},
		{
			name:   "one with an ampersand is written with an escape in some formats",
			source: read(htmlLink(a, `"`, "it")), original: read(markdownLink(a, "it")), answer: lies(markdownLink(na+"?x=1&y=2", "den")),
			want: lies(htmlLink(a, `"`, "den")), recoded: true,
		},
		{
			name:   "a changed address goes from single into double quotes",
			source: read(htmlLink(a, `"`, "it")), original: read(htmlLink(a, "'", "it")), answer: lies(htmlLink(na, "'", "den")),
			want: lies(htmlLink(na, `"`, "den")),
		},
		{
			name:   "one with a double quote does not",
			source: read(htmlLink(a, `"`, "it")), original: read(htmlLink(a, "'", "it")), answer: lies(htmlLink(na+`"x`, "'", "den")),
			want: lies(htmlLink(a, `"`, "den")), recoded: true,
		},
		{
			name:   "an address no edit may write is not carried",
			source: read(markdownLink(a, "it")), original: read(markdownLink(a, "it")), answer: lies(markdownLink("javascript:x", "den")),
			want: lies(markdownLink(a, "den")), recoded: true,
		},
		{
			name:   "nor beside a translated description",
			source: read(alt("chart", a, `<img src="`+a+`" alt="chart">`)), original: read(alt("chart", a, `<img src="`+a+`" alt="chart">`)), answer: lies(alt("diagram", "javascript:x", `<img src="javascript:x" alt="diagram">`)),
		},
		{
			name:   "a letter of another alphabet stays in an address",
			source: read(markdownLink(a, "it")), original: read(markdownLink(a, "it")), answer: lies(markdownLink("https://a.example/nb/språk", "den")),
			want: lies(markdownLink("https://a.example/nb/språk", "den")),
		},
		{
			name:   "a number means something in its own file only",
			source: read(wordLink("rId4", a, "it")), original: read(wordLink("rId9", a, "it")), answer: lies(wordLink("rId9", a, "den")),
			want: lies(wordLink("rId4", a, "den")),
		},
		{
			name:   "one number, two addresses",
			source: read(wordLink("rId9", b, "it")), original: read(wordLink("rId9", a, "it")), answer: lies(wordLink("rId9", a, "den")),
			want: lies(wordLink("rId9", b, "den")), recoded: true,
		},
		{
			name:   "an address changed behind a number is not carried",
			source: read(wordLink("rId4", a, "it")), original: read(wordLink("rId4", a, "it")), answer: lies(wordLink("rId7", na, "den")),
			want: lies(wordLink("rId4", a, "den")), recoded: true,
		},
		{
			name:   "an address in the bytes of a code without attributes",
			source: read(ph("", `<a href="`+a+`"/>`, "", nil)), original: read(ph("", `<a href="`+a+`"/>`, "", nil)), answer: lies(ph("", `<a href="`+na+`"/>`, "", nil)),
			want: lies(ph("", `<a href="`+na+`"/>`, "", nil)),
		},
		{
			name:   "a footnote with another number",
			source: read(ph("struct:footnote", `<w:footnoteReference w:id="3"/>`, "", nil)), original: read(ph("struct:footnote", `<w:footnoteReference w:id="2"/>`, "", nil)), answer: lies(ph("struct:footnote", `<w:footnoteReference w:id="2"/>`, "", nil)),
			want: lies(ph("struct:footnote", `<w:footnoteReference w:id="3"/>`, "", nil)), recoded: true,
		},
		{
			name:   "formatting is written as the text's own file writes it",
			source: read(pair("1", "fmt:bold", "**", "**", nil)), original: read(pair("1", "fmt:bold", "<b>", "</b>", nil)), answer: lies(pair("1", "fmt:bold", "<b>", "</b>", nil)),
			want: lies(pair("1", "fmt:bold", "**", "**", nil)),
		},
		{
			name:   "another image, whose description was translated",
			source: read(alt("chart", b, `<img src="`+b+`" alt="chart">`)), original: read(alt("chart", a, `<img src="`+a+`" alt="chart">`)), answer: lies(alt("diagram", a, `<img src="`+a+`" alt="diagram">`)),
		},
		{
			name:   "the same image, whose description was translated",
			source: read(alt("chart", a, `<img src="`+a+`" alt="chart">`)), original: read(alt("chart", a, `<img src="`+a+`" alt="chart">`)), answer: lies(alt("diagram", a, `<img src="`+a+`" alt="diagram">`)),
			want: lies(alt("diagram", a, `<img src="`+a+`" alt="diagram">`)),
		},
		{
			name:   "a description and an address changed for the language",
			source: read(alt("chart", a, `<img src="`+a+`" alt="chart">`)), original: read(alt("chart", a, `<img src="`+a+`" alt="chart">`)), answer: lies(alt("l'image", na, `<img src="`+na+`" alt="l'image">`)),
			want: lies(alt("l'image", na, `<img src="`+na+`" alt="l'image">`)),
		},
		{
			name:   "a description that ends its attribute",
			source: read(alt("chart", a, `<img src="`+a+`" alt="chart">`)), original: read(alt("chart", a, `<img src="`+a+`" alt="chart">`)), answer: lies(alt(`x" id="y`, a, `<img src="`+a+`" alt="x" id="y">`)),
		},
		{
			name:   "a translated description in a code with another number",
			source: read(alt("chart", "media/1.png", `<pic r:embed="rId4" descr="chart"/>`)), original: read(alt("chart", "media/1.png", `<pic r:embed="rId9" descr="chart"/>`)), answer: lies(alt("diagram", "media/1.png", `<pic r:embed="rId9" descr="diagram"/>`)),
		},
		{
			name:   "a link in the place of bold",
			source: read(markdownLink(a, "it")), original: read(pair("1", "fmt:bold", "**", "**", nil, model.TextR("it"))), answer: lies(pair("1", "fmt:bold", "**", "**", nil, model.TextR("den"))),
		},
		{
			name:   "a code the translation lost",
			source: read(markdownLink(a, "it")), original: read(markdownLink(a, "it")), answer: []model.Run{model.TextR("Les den først")},
		},
		{
			name:   "another variable",
			source: read(ph("code", "{{file}}", "", nil)), original: read(ph("code", "{{name}}", "", nil)), answer: lies(ph("code", "{{name}}", "", nil)),
		},
		{
			name:   "another variable in a code without a type",
			source: read(ph("", "{file}", "", nil)), original: read(ph("", "{name}", "", nil)), answer: lies(ph("", "{name}", "", nil)),
		},
		{
			name:   "links in the forms of a plural",
			source: plural("n", read(markdownLink(b, "it")), read(markdownLink(b, "them"))), original: plural("n", read(markdownLink(a, "it")), read(markdownLink(a, "them"))), answer: plural("n", lies(markdownLink(a, "den")), lies(markdownLink(a, "dem"))),
			want: plural("n", lies(markdownLink(b, "den")), lies(markdownLink(b, "dem"))), recoded: true,
		},
		{
			name:   "a plural on another variable",
			source: plural("n", read(nil), read(nil)), original: plural("count", read(nil), read(nil)), answer: plural("count", lies(nil), lies(nil)),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := model.CloneRuns(tc.answer)
			got, recoded, ok := WithCodesOf(tc.source, tc.original, tc.answer, "nb")
			assert.Equal(t, before, tc.answer, "the stored answer is not changed")
			if tc.want == nil {
				assert.False(t, ok, "%v", got)
				return
			}
			require.True(t, ok)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.recoded, recoded)
		})
	}
}

func plural(pivot string, one, other []model.Run) []model.Run {
	return []model.Run{{Plural: &model.PluralRun{Pivot: pivot, Forms: map[model.PluralForm][]model.Run{model.PluralOne: one, model.PluralOther: other}}}}
}

// Two texts have one key where their codes hold the same, however their files
// write them.
func TestCodesKey(t *testing.T) {
	const a, b = "https://a.example/a", "https://a.example/b"
	in := func(codes []model.Run) string { return CodesKey(sentence("Read ", codes, " first")) }
	image := func(alt, src string) []model.Run {
		return ph("media:image", "<img>", "", map[string]string{model.AttrAlt: alt, model.AttrSrc: src})
	}

	assert.Empty(t, CodesKey([]model.Run{model.TextR("Read")}))
	assert.Empty(t, in(pair("1", "fmt:bold", "**", "**", nil, model.TextR("this"))), "formatting holds nothing")

	assert.Equal(t, in(wordLink("rId1", a, "the guide")), in(wordLink("rId7", a, "the guide")))
	assert.Equal(t, in(htmlLink(a, `"`, "the guide")), in(htmlLink(a, "'", "the guide")))
	assert.Equal(t, in(markdownLink(a, "the guide")), CodesKey(sentence("Les ", markdownLink(a, "guiden"), " først")), "the words are no part of it")

	assert.NotEqual(t, in(markdownLink(a, "the guide")), in(markdownLink(b, "the guide")))
	assert.NotEqual(t, in(image("A cat", a)), in(image("A dog", a)))
	assert.NotEqual(t, in(image("A cat", a)), in(image("A cat", b)))
	assert.NotEqual(t, in(ph("code:variable", "{{name}}", "name", nil)), in(ph("code:variable", "{{count}}", "count", nil)))
	assert.NotEqual(t, in(markdownLink(a, "the guide")), CodesKey(nil))
}
