package host

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/terms"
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

// spanLanguageFindings holds the words of b that a reader marked as written in
// another language to the terms store's terms in that language: a forbidden
// French term inside a French quotation in an English page is reported, and
// the same word outside the quotation is not. Each finding names the language
// in its metadata ("language") and its message.
func spanLanguageFindings(ctx context.Context, store terms.Terminology, b *model.Block, source model.LocaleID) ([]check.Finding, error) {
	if store == nil || b == nil {
		return nil, nil
	}
	langs := otherSpanLanguages(b, source, nil)
	if len(langs) == 0 {
		return nil, nil
	}
	text, runs := b.SourceText(), b.SourceRuns()
	var out []check.Finding
	for _, lang := range langs {
		found, err := coretools.StoreFindingsIn(ctx, store, text, runs, model.LocaleID(lang))
		if err != nil {
			return nil, err
		}
		for _, f := range found {
			if in, ok := profile.InOtherLanguage(b, f.Position, source); !ok || in != lang {
				continue
			}
			if f.Metadata == nil {
				f.Metadata = map[string]string{}
			}
			f.Metadata["language"] = lang
			f.Message = fmt.Sprintf("%s (%s)", f.Message, lang)
			out = append(out, f)
		}
	}
	return out, nil
}

// otherSpanLanguages adds to seen each language a span of b is marked as that
// is not the source's, once.
func otherSpanLanguages(b *model.Block, source model.LocaleID, seen []string) []string {
	for _, f := range b.SpanFacts() {
		if lang, ok := profile.InOtherLanguage(b, f.Range, source); ok && !slices.Contains(seen, lang) {
			seen = append(seen, lang)
		}
	}
	return seen
}

// probeSpanLanguages gives the lookup spanLanguageFindings makes its
// canaries: the store's forbidden, retired and competitor terms in each
// language, each of which the lookup in that language must flag. With no
// language, or no such term, the outcome is impossible and merges away
// beside the source language's.
func probeSpanLanguages(ctx context.Context, store terms.Terminology, langs []string) (check.CanaryOutcome, error) {
	out := check.CanaryOutcome{Status: check.CanaryImpossible}
	if store == nil {
		return out, nil
	}
	for i, lang := range langs {
		loc := model.LocaleID(lang)
		canaries, uncheckable, err := coretools.NewVoiceVocabCheckTool(nil, store).InSourceLocale(loc).Canaries(ctx)
		if err != nil {
			return check.CanaryOutcome{}, err
		}
		got, err := check.Probe(canaries, uncheckable, func(b *model.Block) ([]check.Finding, error) {
			return coretools.StoreFindingsIn(ctx, store, b.SourceText(), b.SourceRuns(), loc)
		})
		if err != nil {
			return check.CanaryOutcome{}, err
		}
		if i == 0 {
			out = got
		} else {
			out = out.Merge(got)
		}
	}
	return out, nil
}
