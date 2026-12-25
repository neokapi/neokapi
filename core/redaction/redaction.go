// Package redaction replaces sensitive spans in content with protected
// placeholders before processing, and restores the originals afterwards.
//
// The defining property is locality: the original of a withheld value is held in
// a [Vault], an in-process map for a single-run flow or an ignored sidecar file
// for the round trip to an external translator. It is never part of the content
// handed to a tool, a prompt or an external service. Detection runs offline
// (literal terms and regular expressions, the default) or through an injected
// provider. The replacement rewrites the runs into protected
// model.PlaceholderRun tokens whose Type carries only a coarse category
// ("redaction:person"). An [Egress] applies the same policy to everything a
// request carries beside the content, and refuses a request that still holds a
// value.
//
// The package is framework-native and has no dependency on AI providers.
// Provider-backed detection is supplied from outside as a [Detector].
package redaction

import (
	"cmp"
	"context"
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// CategoryPrefix namespaces redaction placeholder types, mirroring the
// "entity:" convention in core/model/entity.go. A redacted person becomes a
// model.PlaceholderRun with Type "redaction:person".
const CategoryPrefix = "redaction:"

// Recommended categories. Categories are free-form strings: these are the set
// surfaced in defaults and documentation, not a closed enum.
const (
	CategoryPerson      = "person"
	CategoryRole        = "role"
	CategoryProduct     = "product"
	CategoryOrg         = "org"
	CategoryLocation    = "location"
	CategoryDate        = "date"
	CategoryTime        = "time"
	CategoryCurrency    = "currency"
	CategoryMeasurement = "measurement"
	CategoryOther       = "other"
	CategoryCustom      = "custom"
)

// EntityCategories are the entity-derived categories the redact tool's
// "entities" detector can target: the bare categories a named-entity annotator
// (entity-extract) produces, after the model "entity:" prefix is stripped and
// "organization" is folded to org. They double as the friendly option names a
// user picks ("redact dates" = category "date"). Categories are free-form
// strings overall, and these are the recognized, validated names.
var EntityCategories = []string{
	CategoryPerson, CategoryOrg, CategoryProduct, CategoryLocation,
	CategoryDate, CategoryTime, CategoryCurrency, CategoryMeasurement,
	CategoryRole, CategoryOther,
}

// NormalizeEntityCategory maps a user-supplied or NER-derived category name to
// its canonical redaction category, tolerating the model "entity:" prefix,
// the "organization"/"org" split, and common plurals/synonyms (people, places,
// money, …). It returns the canonical category and whether the name is
// recognized; an unrecognized name lets callers reject the config with a
// helpful error rather than silently redacting nothing.
func NormalizeEntityCategory(name string) (string, bool) {
	c := strings.ToLower(strings.TrimSpace(name))
	c = strings.TrimPrefix(c, model.EntityPrefix) // tolerate "entity:person"
	switch c {
	case "person", "people", "persons", "name", "names":
		return CategoryPerson, true
	case "org", "organization", "organisation", "organizations", "company", "companies":
		return CategoryOrg, true
	case "product", "products":
		return CategoryProduct, true
	case "location", "locations", "place", "places", "geo":
		return CategoryLocation, true
	case "date", "dates":
		return CategoryDate, true
	case "time", "times":
		return CategoryTime, true
	case "currency", "currencies", "money":
		return CategoryCurrency, true
	case "measurement", "measurements", "measure":
		return CategoryMeasurement, true
	case "role", "roles":
		return CategoryRole, true
	case "other":
		return CategoryOther, true
	default:
		return "", false
	}
}

// PlaceholderType returns the model.PlaceholderRun Type for a category,
// e.g. "person" → "redaction:person".
func PlaceholderType(category string) string { return CategoryPrefix + category }

// CategoryOf returns the bare category for a redaction placeholder Type and
// whether the Type belongs to redaction at all. "redaction:person" →
// ("person", true); "fmt:bold" → ("", false).
func CategoryOf(phType string) (string, bool) {
	if rest, ok := strings.CutPrefix(phType, CategoryPrefix); ok {
		return rest, true
	}
	return "", false
}

// Match is a detected sensitive span in a text string. Start and End are
// byte offsets into the scanned text, half-open [Start, End).
type Match struct {
	Start    int
	End      int
	Category string
	Original string // the matched text; equals text[Start:End]
	// whole is the value as a rule names it, when Original is a piece of it
	// (splitAtCodes) or writes it with formatting inside (reading), and
	// escaped counts how many times over the span sits in a JSON string.
	whole   string
	escaped int
}

// Detector finds sensitive spans in text. Implementations must be safe for
// concurrent use. Detect returns matches with byte offsets into text. The slice
// need not be sorted, and matches can overlap: callers normalize via
// [NormalizeMatches].
type Detector interface {
	Detect(ctx context.Context, text string, locale model.LocaleID) ([]Match, error)
	// Name identifies the detector for diagnostics, e.g. "rules" or "ai".
	Name() string
}

// Detectors runs several detectors over the same text and merges their
// results into one normalized, non-overlapping match list.
type Detectors []Detector

// Name reports the composite detector names joined with "+".
func (ds Detectors) Name() string {
	names := make([]string, 0, len(ds))
	for _, d := range ds {
		names = append(names, d.Name())
	}
	return strings.Join(names, "+")
}

// Detect runs every detector and returns the normalized union of matches.
// A failure in any detector aborts and returns the error.
func (ds Detectors) Detect(ctx context.Context, text string, locale model.LocaleID) ([]Match, error) {
	all, err := detectIn(ctx, ds, fold(&reading{text: text}), locale)
	return NormalizeMatches(all), err
}

// foldingDetector is a detector that compares what a reader sees of a text, so
// several of them over one text share its folding.
type foldingDetector interface {
	detectIn(text *folded) []Match
}

// detectIn returns what d finds in text, in no order. A nil d finds nothing.
func detectIn(ctx context.Context, d Detector, text *folded, locale model.LocaleID) ([]Match, error) {
	switch d := d.(type) {
	case nil:
		return nil, nil
	case Detectors:
		var all []Match
		for _, one := range d {
			ms, err := detectIn(ctx, one, text, locale)
			if err != nil {
				return nil, err
			}
			all = append(all, ms...)
		}
		return all, nil
	case foldingDetector:
		return d.detectIn(text), nil
	default:
		return d.Detect(ctx, text.text.text, locale)
	}
}

// DetectRuns returns the spans of runs that hold a value d finds, in the
// coordinates of [TextOf]. It reads the text in each way a request can write a
// value, so a redact step replaces what an [Egress] would refuse.
func DetectRuns(ctx context.Context, d Detector, runs []model.Run, locale model.LocaleID) ([]Match, error) {
	if d == nil {
		return nil, nil
	}
	texts := runsReadings(runs)
	if texts[0].text == "" {
		return nil, nil
	}
	var out []Match
	for _, r := range readingsOf(texts, nil) {
		ms, err := detectIn(ctx, d, fold(r), locale)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			if m.End > m.Start {
				out = append(out, r.match(m).asWritten(texts[0].text))
			}
		}
	}
	return NormalizeMatches(out), nil
}

// asWritten returns m with its original as text writes it.
func (m Match) asWritten(text string) Match {
	written := text[m.Start:m.End]
	if m.whole == "" && m.Original != written {
		m.whole = m.Original
	}
	m.Original, m.escaped = written, 0
	return m
}

// Locate returns the first place where runs write value, in the coordinates of
// [TextOf], and whether they write it at all. It reads the text in the ways
// [DetectRuns] does. A place where value stands as a word of its own comes first,
// and one that writes it in another case last.
func Locate(runs []model.Run, value string) (start, end int, ok bool) {
	part := wordingOf(value)
	if part.text == "" {
		return 0, 0, false
	}
	word := part
	word.apart = true
	var texts []*folded
	for _, r := range readingsOf(runsReadings(runs), nil) {
		texts = append(texts, fold(r))
	}
	for _, w := range []wording{word, part, word.inAnyCase(), part.inAnyCase()} {
		for _, text := range texts {
			if found := text.find(w, ""); len(found) > 0 {
				m := text.text.match(found[0])
				return m.Start, m.End, true
			}
		}
	}
	return 0, 0, false
}

// LocateNear is [Locate] for a value an extractor reports from start to end. That
// span is the place when it writes the value exactly, counted in bytes or in
// characters.
func LocateNear(runs []model.Run, value string, start, end int) (int, int, bool) {
	text := TextOf(runs)
	if start >= 0 && start < end {
		if end <= len(text) && text[start:end] == value {
			return start, end, true
		}
		if chars := []rune(text); end <= len(chars) && string(chars[start:end]) == value {
			from := len(string(chars[:start]))
			return from, from + len(value), true
		}
	}
	return Locate(runs, value)
}

// ValuesAt returns the value runs write from start to end, in the coordinates of
// [TextOf]: as the text runs write it, and with a space at each inline code
// inside it, since a code can be a line break between two words.
func ValuesAt(runs []model.Run, start, end int) []string {
	text := TextOf(runs)[start:end]
	pieces := splitAtCodes(runs, []Match{{Start: start, End: end, Original: text}})
	if len(pieces) < 2 {
		return []string{text}
	}
	words := make([]string, len(pieces))
	for i, p := range pieces {
		words[i] = p.Original
	}
	return []string{text, strings.Join(words, " ")}
}

// NormalizeMatches sorts matches by start offset and joins overlaps: one match
// covers both, so no part of either value stays in the text. It has the category
// of the one that starts earlier, or of the longer one on an equal start.
// Zero-width matches are discarded.
func NormalizeMatches(matches []Match) []Match {
	if len(matches) == 0 {
		return nil
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].Start != matches[j].Start {
			return matches[i].Start < matches[j].Start
		}
		// Longer span first so it wins the overlap check below.
		return matches[i].End > matches[j].End
	})
	out := make([]Match, 0, len(matches))
	for _, m := range matches {
		if m.End <= m.Start {
			continue
		}
		if len(out) > 0 && m.Start < out[len(out)-1].End {
			out[len(out)-1].extend(m)
			continue
		}
		out = append(out, m)
	}
	return out
}

// extend makes m cover o as well, which starts inside it.
func (m *Match) extend(o Match) {
	if o.End <= m.End {
		return
	}
	if m.whole != "" || o.whole != "" {
		m.whole = joinValues(cmp.Or(m.whole, m.Original), cmp.Or(o.whole, o.Original))
	}
	if shared := m.End - o.Start; shared <= len(o.Original) {
		m.Original += o.Original[shared:]
	}
	m.End = o.End
	m.escaped = max(m.escaped, o.escaped)
}

// joinValues writes first and then second, with what the end of first and the
// beginning of second share written once.
func joinValues(first, second string) string {
	for at := range first {
		if rest, ok := strings.CutPrefix(second, first[at:]); ok {
			return first + rest
		}
	}
	return first + second
}
