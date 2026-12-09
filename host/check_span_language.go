package host

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
)

// otherLanguageSkips counts the source findings one analyzer left out
// because they fall inside words written in another language: an English
// word rule or voice pattern does not apply to a French quotation the reader
// marked (profile.InOtherLanguage). The count goes on the analyzer's record,
// so a left-out finding is visible rather than gone.
type otherLanguageSkips struct {
	count     int
	languages []string
}

// keep returns the findings of found that apply to the source language,
// counting the ones it leaves out.
func (s *otherLanguageSkips) keep(found []check.Finding, b *model.Block, source model.LocaleID) []check.Finding {
	out := found[:0:0]
	for _, f := range found {
		if lang, ok := profile.InOtherLanguage(b, f.Position, source); ok {
			s.count++
			if !slices.Contains(s.languages, lang) {
				s.languages = append(s.languages, lang)
			}
			continue
		}
		out = append(out, f)
	}
	return out
}

// reason is the note the analyzer's record carries, or "" when nothing was
// left out.
func (s *otherLanguageSkips) reason() string {
	switch s.count {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("1 finding inside words in another language (%s) was not reported: the rules are written for the source language.", strings.Join(s.languages, ", "))
	default:
		return fmt.Sprintf("%d findings inside words in another language (%s) were not reported: the rules are written for the source language.", s.count, strings.Join(s.languages, ", "))
	}
}
