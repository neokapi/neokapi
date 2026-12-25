package edit

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Two texts have the same words where only the addresses in them differ, however
// their files write them.
func TestLinkedText(t *testing.T) {
	const a, b = "https://a.example/a", "https://a.example/b"
	of := func(runs []model.Run) Linked {
		t.Helper()
		l, ok := LinkedText(runs)
		require.True(t, ok)
		return l
	}
	read := func(codes []model.Run) Linked { t.Helper(); return of(sentence("Read ", codes, " first")) }
	image := func(alt, src string) []model.Run {
		return ph("media:image", "<img>", "", map[string]string{model.AttrAlt: alt, model.AttrSrc: src})
	}

	one, other := read(markdownLink(a, "the guide")), read(markdownLink(b, "the guide"))
	assert.Equal(t, one.Words, other.Words)
	assert.Equal(t, a, one.Addresses[0].Address)
	assert.Equal(t, b, other.Addresses[0].Address)
	assert.False(t, one.Addresses[0].Picture)
	assert.Equal(t, one, read(htmlLink(a, `"`, "the guide")), "another file format writes the same link")
	assert.NotEqual(t, one.Words, read(markdownLink(a, "the map")).Words)

	bay := read(image("the bay", "bay.png"))
	assert.True(t, bay.Addresses[0].Picture)
	assert.Equal(t, bay.Words, read(image("the bay", "sea.png")).Words)
	assert.NotEqual(t, bay.Words, read(image("the sea", "bay.png")).Words, "the text beside a picture is words")

	both := of(append(markdownLink(a, "the guide"), pair("2", "link:hyperlink", "[", "]("+b+")", map[string]string{model.AttrHref: b}, model.TextR("the map"))...))
	require.Len(t, both.Addresses, 2)
	assert.Equal(t, []string{a, b}, []string{both.Addresses[0].Address, both.Addresses[1].Address})

	hello := func(variable string) []model.Run {
		return append(markdownLink(a, "the guide"), model.PhR(model.PlaceholderRun{ID: "2", Type: "code:variable", Data: variable, Equiv: variable}))
	}
	assert.NotEqual(t, of(hello("{name}")).Words, of(hello("{city}")).Words, "another variable is another text")

	xliff := func(data string) string {
		return read(pair("1", "link", data, "</a>", nil, model.TextR("the guide"))).Addresses[0].Address
	}
	assert.Equal(t, "https://a.example/a?x=1&y=2", xliff(`<a href="https://a.example/a?x=1&amp;y=2">`), "the whole address in a code with no attributes")
	assert.Equal(t, a, xliff(`<a href=\"`+a+`\">`))
	assert.Equal(t, a, xliff(`&lt;a href=&quot;`+a+`&quot;&gt;`))

	for name, runs := range map[string][]model.Run{
		"plain text":                      {model.TextR("Read the guide")},
		"formatting alone":                sentence("Read ", pair("1", "fmt:bold", "**", "**", nil, model.TextR("this")), " first"),
		"a picture written in the text":   sentence("See ", image("the bay", "data:image/png;base64,"+strings.Repeat("A", 4000)), ""),
		"an id that stands for two links": append(markdownLink(a, "the guide"), markdownLink(b, "the guide")...),
	} {
		_, ok := LinkedText(runs)
		assert.False(t, ok, name)
	}
}

// The addresses of a translation are listed by the codes of its source, wherever
// its sentence puts them.
func TestAddressesIn(t *testing.T) {
	const a, b = "https://a.example/a", "https://a.example/b"
	link := func(id, to, text string) []model.Run {
		return pair(id, "link:hyperlink", "[", "]("+to+")", map[string]string{model.AttrHref: to}, model.TextR(text))
	}
	source := append(link("1", a, "the guide"), link("2", b, "the map")...)

	own, turned, ok := AddressesIn(source, append(link("2", b, "kartet"), link("1", a, "veiledningen")...))
	require.True(t, ok)
	assert.Equal(t, own, turned)
	linked, _ := LinkedText(source)
	assert.Equal(t, linked.Addresses, own)

	_, other, ok := AddressesIn(source, append(link("1", "/nb/a", "veiledningen"), link("2", b, "kartet")...))
	require.True(t, ok)
	assert.Equal(t, "/nb/a", other[0].Address)
	assert.Equal(t, b, other[1].Address)

	pictured := append(link("1", a, "the guide"), model.PhR(model.PlaceholderRun{ID: "2", Type: "media:image", Attrs: map[string]string{model.AttrSrc: b}}))
	_, _, ok = AddressesIn(pictured, append([]model.Run{model.PhR(model.PlaceholderRun{ID: "1", Type: "media:image", Attrs: map[string]string{model.AttrSrc: b}})}, link("2", a, "veiledningen")...))
	assert.False(t, ok, "the address of a picture is no address of a link")
	named := func(variable, text string) []model.Run {
		return append(link("1", a, text), model.PhR(model.PlaceholderRun{ID: "2", Type: "code:variable", Data: variable, Equiv: variable}))
	}
	_, _, ok = AddressesIn(named("{name}", "the guide"), named("{city}", "veiledningen"))
	assert.False(t, ok, "a translation with another variable has no pairs")
	own, _, ok = AddressesIn(source, link("1", a, "veiledningen"))
	assert.Len(t, own, 2)
	assert.False(t, ok, "a translation that lost a link has no pairs")
	_, _, ok = AddressesIn(source, append(link("1", a, "veiledningen"), pair("2", "fmt:bold", "**", "**", nil, model.TextR("kartet"))...))
	assert.False(t, ok, "a translation with another code has no pairs")
}
