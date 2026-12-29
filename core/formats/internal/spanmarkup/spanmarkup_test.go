package spanmarkup

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
)

func TestReadTag(t *testing.T) {
	for _, tt := range []struct {
		raw  string
		want Tag
		ok   bool
	}{
		{`<span lang="fr">`, Tag{Name: "span", Language: "fr"}, true},
		{`<i lang='la' class="x">`, Tag{Name: "i", Language: "la"}, true},
		{`<span xml:lang="de-CH">`, Tag{Name: "span", Language: "de-CH"}, true},
		{`<span lang="en" xml:lang="de-CH">`, Tag{Name: "span", Language: "de-CH"}, true},
		{`<SPAN LANG=nb>`, Tag{Name: "span", Language: "nb"}, true},
		{`<a hreflang="fr" href="/x">`, Tag{Name: "a"}, true},
		{`<span data-lang="fr">`, Tag{Name: "span"}, true},
		{`</Q>`, Tag{Name: "q", End: true}, true},
		{`<q/>`, Tag{Name: "q", SelfClosing: true}, true},
		{`text`, Tag{}, false},
		{``, Tag{}, false},
		// Characters whose lower case has another byte length.
		{`<span title="İİİİİİİİ" lang="tr">`, Tag{Name: "span", Language: "tr"}, true},
		{`<span İİİİİİİİİİİİ lang="tr">`, Tag{Name: "span", Language: "tr"}, true},
		{`<span ẞẞẞẞ="x" lang="de">`, Tag{Name: "span", Language: "de"}, true},
		{`<span lang="İ`, Tag{}, false},
		{`<İİİİ lang="x">`, Tag{}, false}, // a tag name begins with an ASCII letter
	} {
		assert.NotPanics(t, func() {
			got, ok := ReadTag(tt.raw)
			assert.Equal(t, tt.ok, ok, tt.raw)
			assert.Equal(t, tt.want, got, tt.raw)
		}, tt.raw)
	}
	assert.Equal(t, model.SpanRoleCitation, Tag{Name: "cite"}.Role())
	assert.Empty(t, Tag{Name: "span"}.Role())
}

func FuzzReadTag(f *testing.F) {
	for _, seed := range []string{`<span lang="fr">`, `<span İ lang="tr">`, `<b ẞ=1 xml:lang=de>`, `<q lang='`, `</cite>`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		_, _ = ReadTag(raw)
	})
}

func text(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }

// splitTag is one inline HTML tag as Markdown carries it: a paired code with
// nothing between its halves.
func splitTag(id, raw string) []model.Run {
	return []model.Run{
		{PcOpen: &model.PcOpenRun{ID: id, SubType: "md:html-inline", Data: raw}},
		{PcClose: &model.PcCloseRun{ID: id, SubType: "md:html-inline"}},
	}
}

func facts(b *model.Block) map[string]string {
	out := map[string]string{}
	runs := b.SourceRuns()
	for _, f := range b.SpanFacts() {
		v := f.Language
		if v == "" {
			v = string(f.Role)
		}
		out[f.Text(runs)+"/"+v] = v
	}
	return out
}

func TestMarkSplit(t *testing.T) {
	var runs []model.Run
	runs = append(runs, text("Read "))
	runs = append(runs, splitTag("1", `<span lang="fr">`)...)
	runs = append(runs, text("je ne "))
	runs = append(runs, splitTag("2", `<q>`)...)
	runs = append(runs, text("sais"))
	runs = append(runs, splitTag("3", `</q>`)...)
	runs = append(runs, text(" quoi"))
	runs = append(runs, splitTag("4", `</span>`)...)
	runs = append(runs, text(" and "))
	runs = append(runs, splitTag("5", `<cite>`)...) // never closed
	runs = append(runs, text("Moby"))
	runs = append(runs, splitTag("6", `<q/>`)...)
	b := model.NewRunsBlock("b", runs)
	MarkSplit(b, func(r model.Run) (string, bool) {
		if r.PcOpen != nil && r.PcOpen.SubType == "md:html-inline" {
			return r.PcOpen.Data, true
		}
		return "", false
	})
	assert.Equal(t, map[string]string{"je ne sais quoi/fr": "fr", "sais/quotation": "quotation"}, facts(b))
}

func TestMarkWrapping(t *testing.T) {
	b := model.NewRunsBlock("b", []model.Run{
		text("See "),
		{PcOpen: &model.PcOpenRun{ID: "1", SubType: "html:cite", Data: `<cite lang="en-GB">`}},
		text("The Book"),
		{PcClose: &model.PcCloseRun{ID: "1", SubType: "html:cite", Data: `</cite>`}},
		{PcOpen: &model.PcOpenRun{ID: "2", SubType: "html:b", Data: `<b>`}},
		text("bold"),
		{PcClose: &model.PcCloseRun{ID: "2", SubType: "html:b", Data: `</b>`}},
	})
	MarkWrapping(b, func(*model.PcOpenRun) bool { return true })
	assert.Equal(t, map[string]string{"The Book/en-GB": "en-GB", "The Book/citation": "citation"}, facts(b))
	assert.True(t, Recorded(b))
}

func TestLanguage(t *testing.T) {
	for _, tag := range []string{"fr", "pt-BR", "zh-Hant-TW", "en_US", "x-pirate", "de-1996"} {
		assert.Equal(t, tag, Language(" "+tag+"\n"), tag)
	}
	for _, value := range []string{"", " ", "{{ page.lang }}", "{locale}", "$lang", "fr,en", "fr-", "<fr>"} {
		assert.Empty(t, Language(value), value)
	}
	tag, ok := ReadTag(`<span lang="{{ page.lang }}">`)
	assert.True(t, ok)
	assert.Empty(t, tag.Language, "a template's variable is not a language")
}

func TestMarkStretches(t *testing.T) {
	b := model.NewRunsBlock("b", []model.Run{
		text("Ça "),
		{PcOpen: &model.PcOpenRun{ID: "1"}},
		text("là"),
		{PcClose: &model.PcCloseRun{ID: "1"}},
		text(" is ad hoc"),
	})
	MarkStretches(b, []Stretch{
		{Start: 0, End: 3, Language: "fr"},
		{Start: 3, End: 5, Language: "fr"},
		{Start: 5, End: 9, Language: "en-GB"},
		{Start: 9, End: 9, Language: "de"},
		{Start: 9, End: 11, Language: "la"},
		{Start: 11, End: 12, Language: ""},
		{Start: 12, End: 15, Language: "la"},
	}, "en")
	assert.Equal(t, map[string]string{"Ça là/fr": "fr", "ad/la": "la", "hoc/la": "la"}, facts(b))
}
