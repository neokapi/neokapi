package format

import (
	"regexp"
	"strconv"

	"github.com/neokapi/neokapi/core/model"
)

// AppendPlaceholderRuns appends text to runs as text runs, with every match of
// re lifted into a placeholder run whose Data and Equiv are the matched bytes,
// so a writer that renders each placeholder's Data restores the text byte for
// byte. nextID names each placeholder. Empty text appends nothing.
func AppendPlaceholderRuns(runs []model.Run, text string, re *regexp.Regexp, nextID func() string) []model.Run {
	if text == "" {
		return runs
	}
	last := 0
	for _, loc := range re.FindAllStringIndex(text, -1) {
		if loc[0] > last {
			runs = append(runs, model.Run{Text: &model.TextRun{Text: text[last:loc[0]]}})
		}
		spec := text[loc[0]:loc[1]]
		runs = append(runs, model.Run{Ph: &model.PlaceholderRun{
			ID:    nextID(),
			Type:  "placeholder",
			Data:  spec,
			Equiv: spec,
		}})
		last = loc[1]
	}
	if last < len(text) {
		runs = append(runs, model.Run{Text: &model.TextRun{Text: text[last:]}})
	}
	return runs
}

// PlaceholderRuns reads one value into runs with AppendPlaceholderRuns,
// numbering its placeholders p1, p2, and so on. An empty value reads as one
// empty text run, so a block read from it still has a source.
func PlaceholderRuns(value string, re *regexp.Regexp) []model.Run {
	n := 0
	runs := AppendPlaceholderRuns(nil, value, re, func() string {
		n++
		return "p" + strconv.Itoa(n)
	})
	if len(runs) == 0 {
		return []model.Run{{Text: &model.TextRun{Text: value}}}
	}
	return runs
}
