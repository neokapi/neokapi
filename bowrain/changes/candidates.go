package changes

import (
	"bytes"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// candidateChange is what a pass did to the translation candidates a block
// holds under one annotation key. The candidates of every language share the
// one collection, so a row takes them one by one: two passes that draft two
// languages of a block each leave the other's in place.
type candidateChange struct {
	added, dropped []*model.AltTranslation
}

// diffCandidates returns how a pass that read was made now of it. A candidate
// the pass added takes the place of the one its producer left in that language
// before, so a block drafted again holds the candidate of its last draft. A
// candidate read from the document stays.
func diffCandidates(was, now []*model.AltTranslation) candidateChange {
	var c candidateChange
	left := slices.Clone(was)
	var stayed []*model.AltTranslation
	for _, a := range now {
		if i := indexCandidate(left, a); i >= 0 {
			stayed = append(stayed, left[i])
			left = slices.Delete(left, i, i+1)
			continue
		}
		c.added = append(c.added, a)
	}
	c.dropped = left
	for _, old := range stayed {
		if slices.ContainsFunc(c.added, func(a *model.AltTranslation) bool { return replacesCandidate(a, old) }) {
			c.dropped = append(c.dropped, old)
		}
	}
	return c
}

// replacesCandidate reports whether a is the later word of the producer that
// made old: a candidate of the same kind of producer in the same language.
func replacesCandidate(a, old *model.AltTranslation) bool {
	producer := func(c *model.AltTranslation) string {
		kind, _, _ := strings.Cut(c.Origin, ":")
		return kind
	}
	return !old.FromOriginal && producer(a) == producer(old) &&
		model.NormalizeLocale(a.Locale) == model.NormalizeLocale(old.Locale)
}

func indexCandidate(in []*model.AltTranslation, a *model.AltTranslation) int {
	want := payloadJSON(a)
	return slices.IndexFunc(in, func(b *model.AltTranslation) bool { return bytes.Equal(payloadJSON(b), want) })
}

// apply makes the change to the candidates b holds under key now.
func (c candidateChange) apply(b *model.Block, key string) {
	var items []*model.AltTranslation
	if held, ok := model.AnnoAs[*model.AltTranslations](b, key); ok && held != nil {
		items = slices.Clone(held.Items)
	}
	for _, a := range c.dropped {
		if i := indexCandidate(items, a); i >= 0 {
			items = slices.Delete(items, i, i+1)
		}
	}
	items = append(items, c.added...)
	if len(items) == 0 {
		b.DelAnno(key)
		return
	}
	b.SetAnno(key, &model.AltTranslations{Items: items})
}

// languages are the languages the change is about.
func (c candidateChange) languages() []model.LocaleID {
	var out []model.LocaleID
	for _, a := range slices.Concat(c.added, c.dropped) {
		if a.Locale != "" {
			out = append(out, a.Locale)
		}
	}
	return out
}
