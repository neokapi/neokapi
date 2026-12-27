package tools

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
)

// ReplacePair defines a single search-and-replace operation.
type ReplacePair struct {
	Search  string // The text or regex pattern to search for
	Replace string // The replacement text
	IsRegex bool   // If true, Search is treated as a regular expression
}

// SearchReplaceConfig holds configuration for the search-and-replace tool.
type SearchReplaceConfig struct {
	Pairs        []ReplacePair  `json:"pairs,omitempty"        schema:"-"`
	TargetLocale model.LocaleID `json:"target_locale,omitempty" schema:"-"`

	// Schema-visible properties matching the bridge schema.
	RegEx      bool `json:"regex,omitempty"           schema:"title=Use Regular Expressions,description=Enable regular expression mode for all search patterns"`
	DotAll     bool `json:"dot_all,omitempty"          schema:"title=Dot Also Matches Line-Feed,description=Make the period character match every character including line-feed"`
	IgnoreCase bool `json:"ignore_case,omitempty"      schema:"title=Ignore Case Differences,description=Ignore case when matching search patterns"`
	MultiLine  bool `json:"multi_line,omitempty"       schema:"title=Multiline Mode,description=Make ^ and $ match at the beginning and end of each line"`
	Target     bool `json:"target,omitempty"          schema:"title=Replace in Target Content,description=Perform search and replace on target content,default=true"`
	Source     bool `json:"source,omitempty"          schema:"title=Replace in Source Content,description=Perform search and replace on source content"`
	ReplaceAll bool `json:"replace_all,omitempty"      schema:"title=Replace All Instances,description=Replace all matches instead of only the first,default=true"`
}

// ToolName returns the tool name this config applies to.
func (c *SearchReplaceConfig) ToolName() string { return "search-replace" }

// Reset restores default values.
func (c *SearchReplaceConfig) Reset() {
	c.Pairs = nil
	c.TargetLocale = ""
	c.RegEx = false
	c.DotAll = false
	c.IgnoreCase = false
	c.MultiLine = false
	c.Target = true
	c.Source = false
	c.ReplaceAll = true
}

// Validate checks configuration validity.
func (c *SearchReplaceConfig) Validate() error {
	for i, pair := range c.Pairs {
		if pair.Search == "" {
			return fmt.Errorf("search-replace: pair %d has empty search string", i)
		}
		if pair.IsRegex {
			if _, err := regexp.Compile(pair.Search); err != nil {
				return fmt.Errorf("search-replace: pair %d has invalid regex %q: %w", i, pair.Search, err)
			}
		}
	}
	return nil
}

// NewSearchReplaceFromConfig creates a search-replace tool from a config map.
func NewSearchReplaceFromConfig(config map[string]any, targetLang string) (tool.Tool, error) {
	cfg := &SearchReplaceConfig{}
	cfg.Reset()
	if err := schema.ApplyConfig(config, cfg); err != nil {
		return nil, fmt.Errorf("search-replace config: %w", err)
	}
	if targetLang != "" {
		cfg.TargetLocale = model.LocaleID(targetLang)
	}
	return NewSearchReplaceTool(cfg), nil
}

// NewSearchReplaceTool creates a new search-and-replace tool.
// It performs search and replace operations on Block source and target text.
func NewSearchReplaceTool(cfg *SearchReplaceConfig) *tool.BaseTool {
	t := &tool.BaseTool{
		ToolName:        "search-replace",
		ToolDescription: "Performs search and replace on block text",
		Cfg:             cfg,
	}
	// The patterns are compiled once, not for each block. An error in one is
	// returned on first use.
	compiled, compileErr := compilePairs(buildEffectivePairs(cfg))

	// Transform producer: returns the replacements as an edit plan; the
	// framework applier rewrites the block (AD-006).
	t.Transform = func(v tool.BlockView) (tool.EditPlan, error) {
		if !v.Translatable() {
			return tool.EditPlan{}, nil
		}
		if compileErr != nil {
			return tool.EditPlan{}, fmt.Errorf("search-replace: %w", compileErr)
		}
		if len(compiled) == 0 {
			return tool.EditPlan{}, nil
		}

		conf := t.Cfg.(*SearchReplaceConfig)

		// replaceAll defaults to true for backward compat when not set via schema.
		replaceAll := conf.ReplaceAll
		if !conf.Source && !conf.Target {
			// Legacy mode: neither scope flag set, replace all by default.
			replaceAll = true
		}

		// Determine scope: if neither Source nor Target is explicitly set,
		// apply to both for backward compatibility with programmatic usage.
		applySource := conf.Source
		applyTarget := conf.Target
		if !applySource && !applyTarget {
			applySource = true
			applyTarget = true
		}

		var targets []model.LocaleID
		if applyTarget && !conf.TargetLocale.IsEmpty() {
			targets = []model.LocaleID{conf.TargetLocale}
		}
		room := replacementRoom(v, targets)
		passes := make([]textPass, len(compiled))
		for i, pair := range compiled {
			passes[i] = pair.pass(replaceAll, &room)
		}
		plan, skipped := textPlan(v, applySource, targets, passes...)
		if room < 0 {
			return tool.EditPlan{}, errors.New("search-replace: the replacements make the text of one block too long")
		}
		reportSkipped(v, "search-replace", skipped)
		return plan, nil
	}
	return t
}

// replacementRoom is the number of bytes the pairs may use for a block: far
// more than any real replacement needs, and little enough to hold in memory. A
// pattern can match between any two characters, and a replacement can repeat
// what it matched, so a few pairs could otherwise write without end.
func replacementRoom(v tool.BlockView, targets []model.LocaleID) int {
	room := 16 << 20
	room += 64 * len(model.RunsText(v.SourceRuns()))
	for _, loc := range targets {
		if v.HasTarget(loc) {
			room += 64 * len(model.RunsText(v.TargetRuns(loc)))
		}
	}
	return room
}

// compiledPair is a search/replace pair with its regex compiled once.
// re is nil for literal (non-regex) pairs.
type compiledPair struct {
	re      *regexp.Regexp
	search  string
	replace string
}

// compilePairs compiles the regex pairs and returns an error for the first
// invalid pattern.
func compilePairs(pairs []ReplacePair) ([]compiledPair, error) {
	out := make([]compiledPair, len(pairs))
	for i, p := range pairs {
		out[i] = compiledPair{search: p.Search, replace: p.Replace}
		if p.IsRegex {
			re, err := regexp.Compile(p.Search)
			if err != nil {
				return nil, fmt.Errorf("invalid regex %q: %w", p.Search, err)
			}
			out[i].re = re
		}
	}
	return out, nil
}

// buildEffectivePairs creates effective pairs from config, applying the config-level
// regex, case-insensitive, dot_all, and multiLine flags to each pair.
func buildEffectivePairs(conf *SearchReplaceConfig) []ReplacePair {
	pairs := make([]ReplacePair, len(conf.Pairs))
	for i, p := range conf.Pairs {
		pairs[i] = ReplacePair{
			Search:  p.Search,
			Replace: p.Replace,
			IsRegex: p.IsRegex || conf.RegEx,
		}
		// If config-level regex mode is on, apply regex flags.
		if pairs[i].IsRegex {
			var prefix string
			if conf.IgnoreCase {
				prefix += "(?i)"
			}
			if conf.DotAll {
				prefix += "(?s)"
			}
			if conf.MultiLine {
				prefix += "(?m)"
			}
			if prefix != "" {
				pairs[i].Search = prefix + pairs[i].Search
			}
		}
	}
	return pairs
}

// pass is the pair's pass: it replaces every match in an edition when all is
// set, and otherwise the first in reading order. Matches do not overlap, and a
// regular expression's replacement expands its groups ($1, ${name}) as
// regexp.Expand does. The bytes it writes are taken from room.
func (p compiledPair) pass(all bool, room *int) textPass {
	return textPass{first: !all, matches: func(ts textSeq) []textMatch {
		return replaceMatches(ts, p.re, p.search, p.replace, room)
	}}
}

// replaceMatches turns every match of re, or of the literal search when re is
// nil, in a sequence's own text into the edits that replace it.
//
// A match that runs across a plural or select would delete it, so it is
// skipped and reported. The words a match and its replacement both start or
// end with stay as they are (model.NarrowTextEdit), and a paired code follows
// the text it wraps (model.ApplyTextEdits). A standalone code among the words
// that change (a placeholder, a line break) is kept behind the replacement: the
// match is cut where the code sits, the replacement goes in the first piece and
// the other pieces are deleted. A match whose replacement only adds words is one
// edit, because the whole match says which codes they go into.
//
// The bytes of each match and each replacement are taken from room, and nothing
// is replaced once it is used up: room is negative then, and the caller reports
// it.
func replaceMatches(ts textSeq, re *regexp.Regexp, search, replace string, room *int) []textMatch {
	if *room < 0 {
		return nil
	}
	text := string(ts.text)
	var matches [][]int
	groups := 0
	if re != nil {
		groups = strings.Count(replace, "$")
		// A match takes room as well: the place of each group.
		perMatch := 16*(re.NumSubexp()+1) + 24
		most := *room / perMatch
		if found := re.FindAllStringSubmatchIndex(text, most+1); len(found) <= most {
			matches = found
			*room -= len(found) * perMatch
		} else {
			*room = -1
			return nil
		}
	} else {
		matches = literalMatches(text, search, true)
	}
	if len(matches) == 0 {
		return nil
	}
	out := make([]textMatch, 0, len(matches))
	// The matches are byte offsets; a text edit counts code points.
	byteAt, runeAt := 0, 0
	toRunes := func(b int) int {
		runeAt += utf8.RuneCountInString(text[byteAt:b])
		byteAt = b
		return runeAt
	}
	ci := 0
	for _, m := range matches {
		// A group holds at most the whole match.
		if *room -= len(replace) + groups*(m[1]-m[0]); *room < 0 {
			return nil
		}
		replacement := replace
		if re != nil {
			replacement = string(re.ExpandString(nil, replace, text, m))
		}
		start := toRunes(m[0])
		end := toRunes(m[1])
		if ts.structureInside(start, end) {
			out = append(out, textMatch{start: start, end: end,
				skip: "the match runs across a plural or select; edit its branches"})
			continue
		}
		whole := model.TextEdit{Start: start, End: end, Replacement: replacement}
		narrow := model.NarrowTextEdit(ts.text, whole)
		if narrow.Start == narrow.End {
			out = append(out, textMatch{start: start, end: end, edits: []model.TextEdit{whole}})
			continue
		}
		for ci < len(ts.codes) && ts.codes[ci].at <= narrow.Start {
			ci++
		}
		edits := []model.TextEdit{narrow}
		for ; ci < len(ts.codes) && ts.codes[ci].at < narrow.End; ci++ {
			at := ts.codes[ci].at
			last := &edits[len(edits)-1]
			if ts.codes[ci].kind != standaloneCode || at == last.Start {
				continue
			}
			last.End = at
			edits = append(edits, model.TextEdit{Start: at, End: narrow.End})
		}
		out = append(out, textMatch{start: start, end: end, edits: edits})
	}
	return out
}

// literalMatches returns the byte ranges of search in text, left to right and
// not overlapping: every one when all is set, the first otherwise. An empty
// search matches at the start and after each character, as strings.Replace
// treats it.
func literalMatches(text, search string, all bool) [][]int {
	var out [][]int
	for from := 0; from <= len(text); {
		i := strings.Index(text[from:], search)
		if i < 0 {
			break
		}
		start := from + i
		out = append(out, []int{start, start + len(search)})
		if !all {
			break
		}
		from = start + len(search)
		if search == "" {
			if from == len(text) {
				break
			}
			_, size := utf8.DecodeRuneInString(text[from:])
			from += size
		}
	}
	return out
}
