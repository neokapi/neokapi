package format_test

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

func text(s string) model.Run { return model.Run{Text: &model.TextRun{Text: s}} }

func code(id, data string) model.Run {
	return model.Run{Ph: &model.PlaceholderRun{ID: id, Type: "code", Data: data}}
}

var braces = []*regexp.Regexp{regexp.MustCompile(`\{[^}]*\}`)}

func TestFindCodesKeepsTheCodesABlockHolds(t *testing.T) {
	open := model.Run{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "**"}}
	closing := model.Run{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "**"}}
	got := format.FindCodes([]model.Run{text("Run "), open, text("this"), closing, text(" with {name} now.")}, braces)
	assert.Equal(t, []model.Run{text("Run "), open, text("this"), closing, text(" with "), code("c1", "{name}"), text(" now.")}, got)
}

func TestFindCodesNeverSpansACode(t *testing.T) {
	ph := model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "x"}}
	in := []model.Run{text("a {x"), ph, text("y} b")}
	assert.Equal(t, in, format.FindCodes(in, braces))

	// A line anchor matches at the start of a line, not after a code.
	words := []*regexp.Regexp{regexp.MustCompile(`(?m)^\w+`)}
	assert.Equal(t, []model.Run{code("c1", "a"), ph, text("b")}, format.FindCodes([]model.Run{text("a"), ph, text("b")}, words))
}

func TestFindCodesSearchesEachFormAndSkipsIDsInUse(t *testing.T) {
	plural := model.Run{Plural: &model.PluralRun{Pivot: "n", Forms: map[model.PluralForm][]model.Run{
		model.PluralOne:   {text("{n} file in {dir}")},
		model.PluralOther: {text("{n} files")},
	}}}
	got := format.FindCodes([]model.Run{code("c1", "%s"), text(": "), plural}, braces)
	forms := got[2].Plural.Forms
	assert.Equal(t, []model.Run{code("c2", "{n}"), text(" file in "), code("c3", "{dir}")}, forms[model.PluralOne])
	assert.Equal(t, []model.Run{code("c4", "{n}"), text(" files")}, forms[model.PluralOther])
	assert.Equal(t, code("c1", "%s"), got[0], "the id already in use is not given again")
}

func TestFindCodesTakesTheLongerOfOverlappingMatches(t *testing.T) {
	patterns := []*regexp.Regexp{regexp.MustCompile(`\{\w+\}`), regexp.MustCompile(`\{\w+\} files`)}
	assert.Equal(t, []model.Run{code("c1", "{n} files"), text(" left")},
		format.FindCodes([]model.Run{text("{n} files left")}, patterns))
}

func TestFindCodesCarriesTheTextRunsFields(t *testing.T) {
	in := []model.Run{{Text: &model.TextRun{Text: "run {cmd} now", NoTranslate: true}}}
	got := format.FindCodes(in, braces)
	assert.Equal(t, []model.Run{
		{Text: &model.TextRun{Text: "run ", NoTranslate: true}},
		code("c1", "{cmd}"),
		{Text: &model.TextRun{Text: " now", NoTranslate: true}},
	}, got)
}
