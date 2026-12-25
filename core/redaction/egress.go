package redaction

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/model"
)

// A request to a provider carries more than the block: term rules, the voice
// profile, the content memory's prior version, neighbouring blocks. An
// [Egress] redacts every string of one request under the policy that
// redacted the block.
//
// The redact step leaves its [Policy] in each block's [SecretAnnotation]. A
// tool's view of the block carries an Egress on its context
// ([SecretAnnotation.BindContext]); a tool that sends several blocks in one
// request binds them together ([BindBlocks]). The provider layer reads the
// Egress from the call's context and redacts the request before sending it.

// Policy is what redaction applies to a string: the detector that finds the
// spans, the placeholder options that render a token, and the locale
// detection reads the string in.
type Policy struct {
	Detector Detector
	Options  RedactOptions
	Locale   model.LocaleID
}

// Egress redacts the strings of one provider request. A value a block of the
// request already withholds is drawn as that block's token. A value met only
// in the rest of the request gets the next token in the block's sequence and
// is kept in the block's entry, so a token the model copies into its answer
// is restored with the block.
type Egress struct {
	policy  *Policy
	entries []*SecretAnnotation
	// spreads keeps a value one entry holds in every other entry, for a
	// request whose answers go back to each of its blocks (BindBlocks).
	spreads bool
}

// egressMu serializes the writes an Egress makes to the entries it holds. A
// block is read by one tool at a time, so it guards against two requests
// over one block, which no tool makes today.
var egressMu sync.Mutex

// NewEgress returns an Egress that redacts under policy and draws its tokens
// from entries, the vault entries of the blocks a request carries. With no
// entry it keeps its tokens in an entry of its own, so one value is still one
// token across the request; nothing restores them.
func NewEgress(policy *Policy, entries ...*SecretAnnotation) *Egress {
	if policy == nil {
		return nil
	}
	held := slices.DeleteFunc(slices.Clone(entries), func(a *SecretAnnotation) bool { return a == nil })
	if len(held) == 0 {
		held = []*SecretAnnotation{{}}
	}
	return &Egress{policy: policy, entries: held}
}

type egressKey struct{}

type phTagsKey struct{}

// WithPhTags returns ctx carrying how the request shows a block's placeholder
// by its source id, for a tool that renders the block's runs to the model
// with ids of its own (model.RunsModelText). Redact then draws a value the
// block withholds as the tag the model sees for it. Without it the tag is
// model.PhPlaceholderTag.
func WithPhTags(ctx context.Context, tag func(id string) (string, bool)) context.Context {
	return context.WithValue(ctx, phTagsKey{}, tag)
}

// phTagOf returns the tag ctx shows a placeholder as.
func phTagOf(ctx context.Context) func(string) string {
	if f, ok := ctx.Value(phTagsKey{}).(func(string) (string, bool)); ok && f != nil {
		return func(id string) string {
			if t, ok := f(id); ok {
				return t
			}
			return model.PhPlaceholderTag(id)
		}
	}
	return model.PhPlaceholderTag
}

// WithEgress returns ctx carrying e. A nil e clears the Egress ctx carries,
// which is how a provider wrapper marks a request it has redacted.
func WithEgress(ctx context.Context, e *Egress) context.Context {
	return context.WithValue(ctx, egressKey{}, e)
}

type finishKey struct{}

// WithFinish returns ctx with the Egress it carries cleared, and with e kept
// for the last look at the request (FinishFrom). A provider wrapper that
// redacted the parts of a request passes it to the provider, which draws the
// prompt from those parts and checks the prompt as it is sent.
func WithFinish(ctx context.Context, e *Egress) context.Context {
	return context.WithValue(WithEgress(ctx, nil), finishKey{}, e)
}

// FinishFrom returns the Egress WithFinish kept on ctx, or nil.
func FinishFrom(ctx context.Context) *Egress {
	e, _ := ctx.Value(finishKey{}).(*Egress)
	return e
}

// EgressFrom returns the Egress ctx carries, or nil.
func EgressFrom(ctx context.Context) *Egress {
	if ctx == nil {
		return nil
	}
	e, _ := ctx.Value(egressKey{}).(*Egress)
	return e
}

// BindContext returns ctx carrying an Egress over this entry, when a redact
// step left its policy on it, and ctx as it is otherwise. A tool's view of
// the block calls it, so every provider call the tool makes with the view's
// context is redacted under the policy that redacted the block.
func (a *SecretAnnotation) BindContext(ctx context.Context) context.Context {
	if a == nil || a.Policy == nil {
		return ctx
	}
	return WithEgress(ctx, NewEgress(a.Policy, a))
}

// BindBlocks returns ctx carrying an Egress over the entries of blocks, for a
// tool that sends several blocks in one request and writes each answer back
// to its block. A value one block withholds is kept in the others too, so it
// restores in whichever block's answer the model copies it into. The blocks
// a redact step read carry its policy; ctx is returned as it is when none
// does.
func BindBlocks(ctx context.Context, blocks ...*model.Block) context.Context {
	entries := make([]*SecretAnnotation, 0, len(blocks))
	for _, b := range blocks {
		entries = append(entries, EntryOf(b))
	}
	e := bindEntries(entries)
	if e == nil {
		return ctx
	}
	e.spreads = true
	return WithEgress(ctx, e)
}

// BindCorpus returns ctx carrying an Egress over entries, for a tool that
// sends the text of many blocks as one corpus and writes no answer back to
// them. ctx is returned as it is when no entry carries a policy.
func BindCorpus(ctx context.Context, entries ...*SecretAnnotation) context.Context {
	if e := bindEntries(entries); e != nil {
		return WithEgress(ctx, e)
	}
	return ctx
}

// EntryOf returns the redaction entry a redact step left on b, or nil.
func EntryOf(b *model.Block) *SecretAnnotation {
	if b == nil {
		return nil
	}
	a, ok := model.AnnoAs[*SecretAnnotation](b, SecretAnnotationKey)
	if !ok || a == nil || a.Policy == nil {
		return nil
	}
	return a
}

// bindEntries returns an Egress over the entries that carry a policy, or nil
// when none does. Entries under several policies share one request, so each
// policy's detector reads the whole of it. The first one draws the tokens.
func bindEntries(entries []*SecretAnnotation) *Egress {
	var (
		policy   *Policy
		held     []*SecretAnnotation
		policies []*Policy
	)
	for _, a := range entries {
		if a == nil || a.Policy == nil {
			continue
		}
		if policy == nil {
			policy = a.Policy
		}
		if !slices.Contains(policies, a.Policy) {
			policies = append(policies, a.Policy)
		}
		held = append(held, a)
	}
	if policy == nil {
		return nil
	}
	if len(policies) > 1 {
		var dets Detectors
		for _, p := range policies {
			if p.Detector != nil {
				dets = append(dets, p.Detector)
			}
		}
		policy = &Policy{Detector: dets, Options: policy.Options, Locale: policy.Locale}
	}
	return NewEgress(policy, held...)
}

// Redact returns texts, the strings of one request, with every span the
// policy detects, and every value the request's blocks withhold, replaced by
// a token. The second reaches what the detector cannot: a value an entity
// step found in the block. A value the blocks withhold is drawn as the token
// the request already shows for it: its placeholder tag
// (WithPhTags, else model.PhPlaceholderTag) when texts carry the block's runs
// as tags, its
// visible token (Disp) otherwise. A span inside a token the request already
// shows is left alone. A value is found with formatting inside it too
// (readingsOf).
//
// What Redact returns is checked once more. When a value is still in it, the
// texts are not returned, and the error (HeldError) names the blocks of the
// request by their file and position.
func (e *Egress) Redact(ctx context.Context, texts []string) ([]string, error) {
	if e == nil {
		return texts, nil
	}
	egressMu.Lock()
	tagOf := phTagOf(ctx)
	known := e.known(tagOf)
	egressMu.Unlock()
	found := make([][]Match, len(texts))
	hit := false
	for i, s := range texts {
		if s == "" {
			continue
		}
		ms, err := e.find(ctx, s, known)
		if err != nil {
			return nil, err
		}
		found[i] = ms
		hit = hit || len(found[i]) > 0
	}
	if !hit {
		return texts, nil
	}
	shown := strings.Join(texts, "\x00")

	egressMu.Lock()
	defer egressMu.Unlock()
	out := make([]string, len(texts))
	for i, s := range texts {
		out[i] = e.replace(s, found[i], shown, tagOf)
	}
	held, err := e.holds(ctx, out, tagOf)
	if err != nil {
		return nil, err
	}
	if held {
		return nil, &HeldError{Places: e.places()}
	}
	return out, nil
}

// known is what the entries say when a search starts: the values they withhold,
// and the tags the request shows them as.
type known struct {
	values []RedactedValue
	tags   map[string]bool
}

func (e *Egress) known(tagOf func(string) string) known {
	k := known{values: e.withheld(), tags: map[string]bool{}}
	for _, a := range e.entries {
		for tok := range a.Values {
			k.tags[tagOf(tok)] = true
		}
	}
	return k
}

// find returns the spans of s that hold a value, in every reading of s.
func (e *Egress) find(ctx context.Context, s string, k known) ([]Match, error) {
	var ms []Match
	for _, r := range readingsOf(s, k.tags) {
		found, err := e.detect(ctx, r.text, k.values)
		if err != nil {
			return nil, err
		}
		for _, m := range found {
			if m.End > m.Start {
				ms = append(ms, r.match(m))
			}
		}
	}
	return NormalizeMatches(ms), nil
}

// holds reports whether texts, as they would be sent, hold a value: a span
// find returns that is no part of a token.
func (e *Egress) holds(ctx context.Context, texts []string, tagOf func(string) string) (bool, error) {
	known := e.known(tagOf)
	for _, s := range texts {
		ms, err := e.find(ctx, s, known)
		if err != nil {
			return false, err
		}
		if len(ms) == 0 {
			continue
		}
		tokens := e.tokenSpans(s, tagOf)
		for _, m := range ms {
			if !within(tokens, m) {
				return true, nil
			}
		}
	}
	return false, nil
}

// Holds reports whether s holds a value the policy withholds, outside the
// tokens s shows. A caller that writes a file, or hands text to an engine that
// takes no Egress, asks it of what it is about to let go.
func (e *Egress) Holds(ctx context.Context, s string) (bool, error) {
	if e == nil {
		return false, nil
	}
	egressMu.Lock()
	defer egressMu.Unlock()
	return e.holds(ctx, []string{s}, phTagOf(ctx))
}

// Check returns a HeldError when s, the text of one request, holds a value the
// policy withholds outside the tokens s shows, and nil otherwise.
func (e *Egress) Check(ctx context.Context, s string) error {
	held, err := e.Holds(ctx, s)
	if err != nil {
		return err
	}
	if held {
		return &HeldError{Places: e.places()}
	}
	return nil
}

// HeldError refuses a request that still holds a value a redaction rule
// withholds. It names blocks by their place, and never the value or a block's
// name, which a reader can make from the words of a heading.
type HeldError struct {
	// Places are the blocks the request carries. Empty when no redact step
	// counted them.
	Places []Place
}

// LeftOut keeps what a tool left out of its run because the request still held
// a withheld value. Its zero value is ready to use, from several goroutines.
type LeftOut struct {
	mu   sync.Mutex
	errs []*HeldError
}

// Take keeps err when it is a HeldError, and reports whether it was.
func (l *LeftOut) Take(err error) bool {
	held, ok := errors.AsType[*HeldError](err)
	if !ok {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.errs = append(l.errs, held)
	return true
}

// All returns what was left out, in the order it was found.
func (l *LeftOut) All() []*HeldError {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.errs)
}

// maxPlacesNamed bounds how many blocks a HeldError names.
const maxPlacesNamed = 5

func (e *HeldError) Error() string {
	const why = "the request still holds a value a redaction rule withholds, so kapi did not send it"
	if len(e.Places) == 0 {
		return why
	}
	named := make([]string, 0, maxPlacesNamed+1)
	for i, p := range e.Places {
		if i == maxPlacesNamed {
			named = append(named, fmt.Sprintf("and %d more", len(e.Places)-i))
			break
		}
		named = append(named, p.String())
	}
	return strings.Join(named, ", ") + ": " + why
}

// places returns the places of the request's blocks.
func (e *Egress) places() []Place {
	var out []Place
	for _, a := range e.entries {
		if a.Place != (Place{}) {
			out = append(out, a.Place)
		}
	}
	return out
}

// detect returns the spans of s the policy's rules find and the occurrences
// of every value the entries withhold.
func (e *Egress) detect(ctx context.Context, s string, withheld []RedactedValue) ([]Match, error) {
	var ms []Match
	if e.policy.Detector != nil {
		detected, err := e.policy.Detector.Detect(ctx, s, e.policy.Locale)
		if err != nil {
			return nil, err
		}
		ms = detected
	}
	return append(ms, literalMatches(s, withheld)...), nil
}

// A reading is a string as one way of reading it shows it.
type reading struct {
	text string
	// from is the reading this one was made from, and in the span of its text
	// each byte of text stands for. Both are nil for the string itself.
	from *reading
	in   []span
	// escaped says that the string is read as the inside of a JSON string, and
	// bare that marks the string writes are left out or read as spaces.
	escaped, bare bool
}

type span struct{ from, to int }

// match returns m, a span of the reading's text, as a span of the string.
//
// Original is what the token stands for, so it holds the value as the string
// writes it, with the tags and emphasis marks inside it.
func (r *reading) match(m Match) Match {
	out := m
	out.escaped = r.escaped
	if r.bare {
		at := r.under(span{m.Start, m.End})
		if written := r.from.text[at.from:at.to]; written != m.Original {
			out.Original, out.whole = written, m.Original
		}
	}
	at := span{m.Start, m.End}
	for ; r.from != nil; r = r.from {
		at = r.under(at)
	}
	out.Start, out.End = at.from, at.to
	return out
}

// under returns the span of from's text that the span at of r's text covers.
func (r *reading) under(at span) span {
	return span{r.in[at.from].from, r.in[at.to-1].to}
}

// readingsOf returns the ways a text can show a value. tokens are the tags the
// text shows a withheld value as.
//
// A prompt that carries a JSON payload holds each string escaped: `Jane "JJ"
// Doe` reads there as `Jane \"JJ\" Doe`, which neither the rules nor the
// withheld text match, so the unescaped text is read too. So is a text without
// its character references, which HTML and XML write (`AT&amp;T`). Formatting
// inside a value splits it, as a tag (`Jane <b>Doe</b>`) or as Markdown
// emphasis (`Jane **Doe**`), so each of these is read without its formatting as
// well. A key, a path or an address joins words with marks of its own
// (`jane_doe`, `/jane-doe`), so each is also read with a space for each mark. A
// token stays: the text on its two sides belongs to no one value.
func readingsOf(s string, tokens map[string]bool) []*reading {
	out := []*reading{{text: s}}
	if strings.Contains(s, `\`) {
		plain, at := jsonUnescape(s)
		in := make([]span, len(plain))
		for i := range in {
			in[i] = span{at[i], at[i+1]}
		}
		out = append(out, &reading{text: plain, from: out[0], in: in, escaped: true})
	}
	if r, ok := out[0].without(references, html.UnescapeString); ok {
		out = append(out, r)
	}
	for _, r := range slices.Clone(out) {
		if bare, ok := r.without(formatting, func(mark string) string {
			if tokens[mark] {
				return mark
			}
			return ""
		}); ok {
			bare.bare = true
			out = append(out, bare)
		}
		if words, ok := r.without(joints, func(string) string { return " " }); ok {
			words.bare = true
			out = append(out, words)
		}
	}
	return out
}

var (
	// formatting is what readers and prompts draw inside a value: a tag, or a
	// run of Markdown emphasis or code marks.
	formatting = regexp.MustCompile("</?[A-Za-z][^<>]*>|[*_~`]+")
	joints     = regexp.MustCompile(`[-_./+]`)
	references = regexp.MustCompile(`&(?:#[0-9]+|#[xX][0-9a-fA-F]+|[A-Za-z][A-Za-z0-9]*);`)
)

// without returns r with each part marks matches read as decode reads it, and
// whether marks matches at all.
func (r *reading) without(marks *regexp.Regexp, decode func(string) string) (*reading, bool) {
	parts := marks.FindAllStringIndex(r.text, -1)
	if len(parts) == 0 {
		return nil, false
	}
	var b strings.Builder
	in := make([]span, 0, len(r.text))
	keep := func(from, to int) {
		b.WriteString(r.text[from:to])
		for i := from; i < to; i++ {
			in = append(in, span{i, i + 1})
		}
	}
	at := 0
	for _, p := range parts {
		keep(at, p[0])
		dec := decode(r.text[p[0]:p[1]])
		b.WriteString(dec)
		for range len(dec) {
			in = append(in, span{p[0], p[1]})
		}
		at = p[1]
	}
	keep(at, len(r.text))
	return &reading{text: b.String(), from: r, in: in, escaped: r.escaped}, true
}

// jsonEscapes are the single-character JSON string escapes and what each
// stands for.
var jsonEscapes = map[byte]string{'"': `"`, '\\': `\`, '/': "/", 'b': "\b", 'f': "\f", 'n': "\n", 'r': "\r", 't': "\t"}

// jsonUnescape returns s with each JSON string escape decoded, and the byte
// offset in s where each byte of the result begins (with len(s) after the
// last), so a span of the result maps back to the span of s it was read
// from. An escape it cannot decode is kept as written.
func jsonUnescape(s string) (string, []int) {
	var (
		b  strings.Builder
		at []int
	)
	emit := func(text string, from int) {
		for range len(text) {
			at = append(at, from)
		}
		b.WriteString(text)
	}
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+1 < len(s) {
			if dec, ok := jsonEscapes[s[i+1]]; ok {
				emit(dec, i)
				i += 2
				continue
			}
			if s[i+1] == 'u' && i+6 <= len(s) {
				if r, err := strconv.ParseUint(s[i+2:i+6], 16, 32); err == nil {
					emit(string(rune(r)), i)
					i += 6
					continue
				}
			}
		}
		emit(s[i:i+1], i)
		i++
	}
	return b.String(), append(at, len(s))
}

// jsonEscape returns token as it reads inside a JSON string.
func jsonEscape(token string) string {
	raw, err := json.Marshal(token)
	if err != nil || len(raw) < 2 {
		return token
	}
	return string(raw[1 : len(raw)-1])
}

// withheld returns the values the entries hold, longest original first.
func (e *Egress) withheld() []RedactedValue {
	var out []RedactedValue
	for _, a := range e.entries {
		for _, v := range a.Values {
			if strings.TrimSpace(v.Value()) != "" {
				out = append(out, v)
			}
		}
	}
	slices.SortFunc(out, func(x, y RedactedValue) int {
		if c := cmp.Compare(len(y.Value()), len(x.Value())); c != 0 {
			return c
		}
		return cmp.Compare(x.Value(), y.Value())
	})
	return slices.CompactFunc(out, func(x, y RedactedValue) bool { return x.Value() == y.Value() })
}

// literalMatches returns every occurrence of a withheld original in s.
func literalMatches(s string, withheld []RedactedValue) []Match {
	var out []Match
	for _, v := range withheld {
		value := v.Value()
		for from := 0; ; {
			i := strings.Index(s[from:], value)
			if i < 0 {
				break
			}
			start := from + i
			out = append(out, Match{Start: start, End: start + len(value), Category: v.Category, Original: value})
			from = start + len(value)
		}
	}
	return out
}

// replace rewrites s with each match drawn as its token.
func (e *Egress) replace(s string, matches []Match, shown string, tagOf func(string) string) string {
	if len(matches) == 0 {
		return s
	}
	shownTokens := e.tokenSpans(s, tagOf)
	var b strings.Builder
	at := 0
	for _, m := range matches {
		if m.Start < at || m.End > len(s) || overlaps(shownTokens, m) {
			continue
		}
		b.WriteString(s[at:m.Start])
		tok := e.tokenFor(m, shown, tagOf)
		if m.escaped {
			// The value sits escaped in a JSON string, and so does its token.
			tok = jsonEscape(tok)
		}
		b.WriteString(tok)
		at = m.End
	}
	b.WriteString(s[at:])
	return b.String()
}

// tokenSpans returns the byte spans of s that draw a token the entries hold,
// as its visible token or its placeholder tag.
func (e *Egress) tokenSpans(s string, tagOf func(string) string) [][2]int {
	var spans [][2]int
	for _, a := range e.entries {
		for _, v := range a.Values {
			disp, tag := v.Disp, tagOf(v.Token)
			for i, tok := range []string{disp, tag, jsonEscape(disp), jsonEscape(tag)} {
				if tok == "" || i == 2 && tok == disp || i == 3 && tok == tag {
					continue
				}
				for from := 0; ; {
					i := strings.Index(s[from:], tok)
					if i < 0 {
						break
					}
					spans = append(spans, [2]int{from + i, from + i + len(tok)})
					from += i + len(tok)
				}
			}
		}
	}
	return spans
}

func overlaps(spans [][2]int, m Match) bool {
	for _, sp := range spans {
		if m.Start < sp[1] && sp[0] < m.End {
			return true
		}
	}
	return false
}

// within reports whether m sits inside one of spans.
func within(spans [][2]int, m Match) bool {
	return slices.ContainsFunc(spans, func(sp [2]int) bool { return sp[0] <= m.Start && m.End <= sp[1] })
}

// tokenFor returns the token the request draws m's value as, adding the
// value to the entries when none holds it.
func (e *Egress) tokenFor(m Match, shown string, tagOf func(string) string) string {
	if v, ok := e.held(m); ok {
		// A placeholder tag names a token in one block only, so it stands for
		// the value when the request carries one block.
		if tag := tagOf(v.Token); len(e.entries) == 1 && strings.Contains(shown, tag) {
			return tag
		}
		e.spread(v)
		return v.Disp
	}
	return e.add(m, shown).Disp
}

// spread keeps v in every entry of the request that lacks it, under the next
// token in that entry's sequence, so its visible token restores in whichever
// block's answer the model copies it into. An entry that shows another value
// as the same visible token keeps its own.
func (e *Egress) spread(v RedactedValue) {
	if !e.spreads || len(e.entries) < 2 {
		return
	}
	for _, a := range e.entries {
		if slices.ContainsFunc(slices.Collect(maps.Values(a.Values)), func(h RedactedValue) bool { return h.Disp == v.Disp }) {
			continue
		}
		kept := v
		kept.Token = e.nextToken(a)
		if a.Values == nil {
			a.Values = map[string]RedactedValue{}
		}
		a.Values[kept.Token] = kept
	}
}

// nextToken returns the token after the highest the given entries hold, or
// every entry of the request when none is given.
func (e *Egress) nextToken(only ...*SecretAnnotation) string {
	prefix := e.policy.Options.tokenPrefix()
	scan := e.entries
	if len(only) > 0 {
		scan = only
	}
	n := 0
	for _, a := range scan {
		for tok := range a.Values {
			if rest, ok := strings.CutPrefix(tok, prefix); ok {
				if k, err := strconv.Atoi(rest); err == nil && k > n {
					n = k
				}
			}
		}
	}
	return prefix + strconv.Itoa(n+1)
}

// held returns the value an entry holds for m: the first entry's first, a
// source value before a translation's, the lowest token first.
func (e *Egress) held(m Match) (RedactedValue, bool) {
	for _, a := range e.entries {
		var cands []RedactedValue
		for _, v := range a.Values {
			if v.Original == m.Original && v.Whole == m.whole && v.Disp != "" {
				cands = append(cands, v)
			}
		}
		if len(cands) == 0 {
			continue
		}
		slices.SortFunc(cands, func(x, y RedactedValue) int {
			if c := cmp.Compare(rank(x, e.policy.Locale), rank(y, e.policy.Locale)); c != 0 {
				return c
			}
			if c := cmp.Compare(len(x.Token), len(y.Token)); c != 0 {
				return c
			}
			return cmp.Compare(x.Token, y.Token)
		})
		return cands[0], true
	}
	return RedactedValue{}, false
}

func rank(v RedactedValue, source model.LocaleID) int {
	if v.Locale.IsEmpty() || v.Locale == source {
		return 0
	}
	return 1
}

// add keeps a value the request's blocks do not withhold under the next token
// in their sequence and a visible token none of them uses for another value:
// in every entry of a request whose answers go back to each block, and in
// the first entry otherwise.
func (e *Egress) add(m Match, shown string) RedactedValue {
	token := e.nextToken()
	n, _ := strconv.Atoi(strings.TrimPrefix(token, e.policy.Options.tokenPrefix()))
	v := RedactedValue{
		Token:    token,
		Category: m.Category,
		Disp:     e.freeDisp(m.Category, n, shown),
		Original: m.Original,
		Whole:    m.whole,
		Locale:   e.policy.Locale,
	}
	keep := e.entries
	if !e.spreads {
		keep = e.entries[:1]
	}
	for _, a := range keep {
		if a.Values == nil {
			a.Values = map[string]RedactedValue{}
		}
		a.Values[v.Token] = v
	}
	return v
}

// freeDisp renders the visible token for the nth value of category, adding
// a number when another value already shows as it, or when shown, the text of
// the request, already holds it. A token that matched text the person wrote
// would put the value back in place of that text when unredact restores it.
func (e *Egress) freeDisp(category string, n int, shown string) string {
	tmpl := e.policy.Options.placeholder()
	base := renderPlaceholder(tmpl, category, n)
	if !e.dispTaken(base, shown) {
		return base
	}
	for k := 1; ; k++ {
		if d := base + "#" + strconv.Itoa(k); !e.dispTaken(d, shown) {
			return d
		}
	}
}

func (e *Egress) dispTaken(disp, shown string) bool {
	if strings.Contains(shown, disp) {
		return true
	}
	for _, a := range e.entries {
		for _, v := range a.Values {
			if v.Disp == disp {
				return true
			}
		}
	}
	return false
}
