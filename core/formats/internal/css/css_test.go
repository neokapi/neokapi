package css

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseColor(t *testing.T) {
	for v, want := range map[string]Color{
		"red": {255, 0, 0, 1}, " Navy ": {0, 0, 128, 1}, "rebeccapurple": {102, 51, 153, 1},
		"#f00": {255, 0, 0, 1}, "#FF000080": {255, 0, 0, 128.0 / 255}, "#f008": {255, 0, 0, 136.0 / 255},
		"rgb(255, 0, 0)": {255, 0, 0, 1}, "rgb(100% 0% 0%)": {255, 0, 0, 1}, "rgba(255,0,0,.5)": {255, 0, 0, 0.5},
		"rgb(255 0 0 / 50%)": {255, 0, 0, 0.5}, "rgb(300,-5,0)": {255, 0, 0, 1}, "rgba(0,0,0,7)": {0, 0, 0, 1},
		"hsl(0, 100%, 50%)": {255, 0, 0, 1}, "hsl(-120deg 100% 25%)": {0, 0, 128, 1}, "hsla(210,50%,40%,0)": {51, 102, 153, 0},
		"transparent": {},
	} {
		got, ok := ParseColor(v)
		assert.True(t, ok, v)
		assert.Equal(t, want, got, v)
	}
	for _, v := range []string{
		"", "#", "#12", "#12345", "#ggg", "#+ff", "0xff0000", "reddish", "red;", "red;background:url(x)", "rgb()", "rgb(1,2)",
		"rgb(1,2,3,4,5)", "rgb(a,b,c)", "rgb(nan,0,0)", "rgb(inf,0,0)", "rgb(1,2,3", "rgb(calc(1),2,3)", "hsl(1e9,1%,1%)",
		"var(--x)", "color-mix(in srgb, red, blue)", "currentcolor", "url(x)", strings.Repeat("a", 1<<20),
	} {
		_, ok := ParseColor(v)
		assert.False(t, ok, "%.40s", v)
	}
}

func TestParseSize(t *testing.T) {
	for v, want := range map[string]float64{
		"12px": 12, "9pt": 12, "1in": 96, "0.5em": 10, "2rem": 32, "150%": 30, "medium": 16, "Larger": 24, "inherit": 20, "0": -1,
		"12": -1, "-1px": -1, "1e9px": -1, "nanpx": -1, "calc(1px)": -1, "px": -1, "5vw": -1, "50%%": -1,
	} {
		got, ok := ParseSize(v, 20, 16)
		assert.Equal(t, want >= 0, ok, v)
		if ok {
			assert.InDelta(t, want, got, 0.001, v)
		}
	}
	// Sizes on top of one another do not go beyond every measure.
	size := 16.0
	for range 1000 {
		size, _ = ParseSize("9999em", size, 16)
	}
	assert.LessOrEqual(t, size, 1e6)
}

func TestFontAndBackground(t *testing.T) {
	for v, want := range map[string]string{
		"italic bold 12px/1.4 Georgia, serif": "12px", "12pt Arial": "12pt", "inherit": "inherit", "caption": "", "700 1.2em x": "1.2em",
	} {
		got, _ := FontSize(v)
		assert.Equal(t, want, got, v)
	}
	for v, want := range map[string]struct {
		color   string
		picture bool
	}{
		"red": {"red", false}, "url(a b.png) no-repeat #eee": {"#eee", true}, "none": {"", false},
		"rgb(1, 2, 3) center / cover": {"rgb(1, 2, 3)", false}, "linear-gradient(red, blue), #fff": {"#fff", true}, "url(": {"", true},
	} {
		color, picture := BackgroundColor(v)
		assert.Equal(t, want.color, color, v)
		assert.Equal(t, want.picture, picture, v)
	}
}

func TestParseDeclarations(t *testing.T) {
	got := ParseDeclarations(`COLOR : Red ;; margin:0; background:url("a;b}") #EEE! important; font-size; color:; x:y; text-align : center`)
	assert.Equal(t, []Declaration{
		{"color", "Red", false}, {"background", `url("a;b}") #EEE`, true}, {"text-align", "center", false},
	}, got)

	// A picture written into the page is still a picture, and nothing else that
	// long is a value.
	long := strings.Repeat("a", 100_000)
	assert.Equal(t, []Declaration{{"background", "url()", false}, {"color", "red", false}},
		ParseDeclarations("background:url(data:"+long+"); color:"+long+"; color:red"))
	assert.Len(t, ParseDeclarations(strings.Repeat("color:red;", 100_000)), mostSaid)
	for _, broken := range []string{"", ":", ";", "}", "{", "color:red", "color:'", "color:(", `color:\`, "a{b{c", "color:red!important!"} {
		assert.NotPanics(t, func() {
			ParseDeclarations(broken)
			for _, sheet := range []string{broken, "p{" + broken + "}", broken + "{color:red}"} {
				Parse(sheet, &Budget{})
			}
		}, broken)
	}
}

func says(t *testing.T, sheet string, el Element) string {
	t.Helper()
	b := &Budget{}
	c := Cascade{Sheets: []*Sheet{Parse(sheet, b)}, Budget: b}
	var out []string
	for _, d := range c.For(&el, "") {
		out = append(out, d.Value)
	}
	return strings.Join(out, " ")
}

func TestSheet_Selectors(t *testing.T) {
	html := NewElement("html", "", "", nil)
	div := NewElement("div", "main", "box wide", &html)
	p := NewElement("p", "", "note", &div)
	for selector, want := range map[string]bool{
		"p": true, "P": true, "*": true, "p.note": true, ".note": true, ".Note": false, "p.other": false, "div p": true, "div > p": true,
		"html > p": false, "html p": true, "html > div > p": true, "html > div p": true, "#main p": true, "#main > .note": true,
		".wide.box .note": true, ".wide.tall .note": false, ":root p": true, "*.note": true, "p *": false, "div": false,
		"p:hover": false, "p::before": false, "p[class]": false, "div + p": false, "div ~ p": false, "p:not(.x)": false,
		"> p": false, "p >": false, "div > > p": false, "": false, ".": false, "p.": false, "p#": false,
	} {
		assert.Equal(t, want, says(t, selector+"{color:red}", p) != "", selector)
	}
}

func TestSheet_Rules(t *testing.T) {
	p := NewElement("p", "x", "a b", nil)
	for sheet, want := range map[string]string{
		`p{color:1} .a{color:2} #x{color:3} .a.b{color:4} p.a{color:5}`:                    "1 2 5 4 3",
		`.a{color:1} .b{color:2} .a{color:3}`:                                              "1 2 3",
		`#x{color:1} p{color:2!important}`:                                                 "1 2",
		`p,.a,#none{color:1}`:                                                              "1 1",
		`@import "a.css"; @charset "x"; p{color:1}`:                                        "1",
		`@media print{p{color:1}} @media screen{@media all{p{color:2}}}`:                   "2",
		`@supports (color:red){p{color:1}} @layer a{p{color:2}} @keyframes p{to{color:3}}`: "",
		`} p{color:1}`:            "1",
		`p{color:1`:               "1",
		`p{color:"}"} p{color:2}`: `"}" 2`,
	} {
		assert.Equal(t, want, says(t, sheet, p), sheet)
	}
}

// A page can state many rules for many elements, and every pair of them has to
// be compared to know which hold.
func TestCascade_WhatAPageCanCost(t *testing.T) {
	deep := NewElement("b", "", "", nil)
	for range 100_000 {
		up := deep
		deep = NewElement("b", "", "", &up)
	}
	many := NewElement("b", "", strings.Join(numbered("c", 5000), " "), nil)
	for name, tc := range map[string]struct {
		sheet  string
		sheets int
		el     Element
	}{
		"many rules":              {strings.Repeat("b{color:red}", mostSelectors), 1, deep},
		"a selector of many tags": {strings.Repeat(strings.Repeat("b ", mostParts)+"{color:red}", 100), 1, deep},
		"one that never matches":  {strings.Repeat("i "+strings.Repeat("b ", mostParts-1)+"{color:red}", 100), 1, deep},
		"many classes":            {"." + strings.Join(numbered("c", mostClasses-1), ".") + ".x{color:red}", 1, many},
		// Nothing matches, and every class is looked up in every sheet.
		"many sheets with no rule for them": {".other{color:red}", 100, many},
	} {
		t.Run(name, func(t *testing.T) {
			c := Cascade{Budget: &Budget{}}
			for range tc.sheets {
				c.Sheets = append(c.Sheets, Parse(tc.sheet, c.Budget))
			}
			require.Positive(t, c.Sheets[tc.sheets-1].selectors)
			c.For(&tc.el, "")
			assert.GreaterOrEqual(t, c.Budget.steps, tc.sheets*(len(tc.el.Classes)+3), "the lookups count")
			for range 10_000 {
				own := c.For(&tc.el, "color:green")
				require.NotEmpty(t, own)
				assert.Equal(t, "green", own[len(own)-1].Value)
			}
			assert.Greater(t, c.Budget.steps, mostSteps)
			assert.LessOrEqual(t, c.Budget.steps, mostSteps+hitSteps+mostSaid+2*mostClasses*mostClasses)
			assert.Len(t, c.For(&tc.el, "color:green"), 1, "no rule holds any more")
		})
	}
}

// The sheets of a book share a budget, and so do the ones of a page.
func TestParse_WhatSheetsCanCost(t *testing.T) {
	kept := func(sheet string, times int) (selectors, bytes int) {
		var b Budget
		for range times {
			selectors += Parse(sheet, &b).selectors
		}
		return selectors, b.bytes
	}
	full := strings.Repeat("b{color:red}", mostSelectors)
	for name, tc := range map[string]struct {
		sheet             string
		times, sheetsRead int
	}{
		"one full sheet":                     {full, 1, 1},
		"many full sheets":                   {full, 1000, 1},
		"many large ones":                    {strings.Repeat("b{color:red}", mostSelectors/3), 1000, 3},
		"one with more rules than are read":  {full + "b{color:red}", 1000, 0},
		"one selector list as long as that":  {strings.Repeat("b,", mostSelectors) + "b{color:red}", 1000, 0},
		"many long ones with one rule":       {"b{color:red}" + strings.Repeat(" ", mostBytes/4-12), 1000, 4},
		"one that is longer than all may be": {"b{color:red}" + strings.Repeat(" ", mostBytes), 1000, 0},
	} {
		t.Run(name, func(t *testing.T) {
			selectors, bytes := kept(tc.sheet, tc.times)
			assert.Equal(t, tc.sheetsRead*strings.Count(tc.sheet, "b{"), selectors)
			assert.LessOrEqual(t, bytes, mostBytes)
		})
	}

	long := Cascade{Budget: &Budget{}}
	assert.Empty(t, long.For(&Element{Tag: "b"}, "color:red;"+strings.Repeat(" ", longestStyle)), "a longer style than is read")
}

func numbered(name string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", name, i)
	}
	return out
}
