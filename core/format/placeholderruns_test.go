package format_test

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

var printfRe = regexp.MustCompile(`%%|%(\d+\$)?[-+ #0]*\d*(\.\d+)?[@dDiuUxXoOfeEgGaAcCsSp]`)

func TestPlaceholderRuns(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  []model.Run
	}{
		{"an empty value reads as one empty text run", "", []model.Run{{Text: &model.TextRun{Text: ""}}}},
		{"text with no placeholder is one text run", "Hello", []model.Run{{Text: &model.TextRun{Text: "Hello"}}}},
		{"placeholders are numbered and keep their bytes", "Hi %@, you have %1$d new", []model.Run{
			{Text: &model.TextRun{Text: "Hi "}},
			{Ph: &model.PlaceholderRun{ID: "p1", Type: "placeholder", Data: "%@", Equiv: "%@"}},
			{Text: &model.TextRun{Text: ", you have "}},
			{Ph: &model.PlaceholderRun{ID: "p2", Type: "placeholder", Data: "%1$d", Equiv: "%1$d"}},
			{Text: &model.TextRun{Text: " new"}},
		}},
		{"a value that is one placeholder has no text run", "%%", []model.Run{
			{Ph: &model.PlaceholderRun{ID: "p1", Type: "placeholder", Data: "%%", Equiv: "%%"}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := format.PlaceholderRuns(tt.value, printfRe)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.value, model.RenderRunsWithData(got), "rendering each placeholder's data restores the value")
		})
	}
}

func TestAppendPlaceholderRuns_AppendsWithTheCallersIDs(t *testing.T) {
	prior := []model.Run{{Text: &model.TextRun{Text: "a"}}}
	got := format.AppendPlaceholderRuns(prior, "%s!", printfRe, func() string { return "x" })
	assert.Equal(t, []model.Run{
		{Text: &model.TextRun{Text: "a"}},
		{Ph: &model.PlaceholderRun{ID: "x", Type: "placeholder", Data: "%s", Equiv: "%s"}},
		{Text: &model.TextRun{Text: "!"}},
	}, got)
	assert.Equal(t, prior, format.AppendPlaceholderRuns(prior, "", printfRe, func() string { return "x" }), "empty text appends nothing")
}
