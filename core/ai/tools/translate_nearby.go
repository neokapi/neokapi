package tools

import (
	"bytes"
	"context"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// A request shows the blocks beside the ones it translates (ContextNeighbours),
// so that the model reads a block in its place and keeps the wording that is
// there. They come from the whole document, translated already or not, and are
// reference material: the request asks for no translation of them.

// nearText is a block of a document as a request can show it.
type nearText struct {
	source []model.Run
	// target is the translation of source, empty while there is none.
	target []model.Run
	entry  *redaction.SecretAnnotation
	block  string // its id
}

// DocumentBlock is a block of a document that a caller gives the tool as reference
// (AITranslateConfig.Document).
type DocumentBlock struct {
	Block *model.Block
	// Translated reports that the block's translation belongs to its present
	// source and nobody rejected it. A request shows no other translation.
	Translated bool
}

// nearTexts is the blocks of a document around the requests that are open. Blocks
// have consecutive numbers in the order of the document. It keeps only the blocks
// that a request can still show, so its size does not depend on the length of
// the document. The nil value has none.
type nearTexts struct {
	window int
	first  int // the number of texts[0]
	texts  []nearText
	// given has the number of each block by its id, when the caller gave the
	// document (AITranslateConfig.Document). texts is then complete.
	given map[string]int
}

// givenTexts returns the blocks of a document that the caller gave, or nil for an
// empty one.
func (t *AITranslateTool) givenTexts(document []DocumentBlock) *nearTexts {
	if len(document) == 0 {
		return nil
	}
	d := &nearTexts{window: t.contextWindow}
	given := map[string]int{}
	for _, text := range document {
		b := text.Block
		if b == nil || !b.Translatable || b.SourceHeld() || NothingToDraft(b.SourceRuns()) || t.limitOf(b).Untranslated {
			continue
		}
		given[b.ID] = d.read(b)
		if text.Translated {
			d.translated(given[b.ID], b.TargetRuns(t.targetLocale))
		}
	}
	d.given = given
	return d
}

// noNumber is the number of a block that no request shows beside another.
const noNumber = -1

// next is the number that the next text gets.
func (d *nearTexts) next() int { return d.first + len(d.texts) }

// read adds a block and returns its number. A block of a given document has its
// number already, and one that is not in it has none.
func (d *nearTexts) read(b *model.Block) int {
	if d == nil {
		return noNumber
	}
	if d.given != nil {
		if n, ok := d.given[b.ID]; ok {
			return n
		}
		return noNumber
	}
	d.texts = append(d.texts, nearText{source: b.SourceRuns(), entry: redaction.EntryOf(b), block: b.ID})
	return d.next() - 1
}

// translated records the translation of the text n.
func (d *nearTexts) translated(n int, target []model.Run) {
	if d != nil && n >= d.first {
		d.texts[n-d.first].target = target
	}
}

// surrounds reports whether the blocks that a request ending with the text n
// shows after it have been read.
func (d *nearTexts) surrounds(n int) bool { return d == nil || d.next() > n+d.window }

// keepFrom drops the blocks that no request can show any more. n is the first
// text of the earliest open request.
func (d *nearTexts) keepFrom(n int) {
	if d == nil || d.given != nil {
		return
	}
	drop := min(n, d.next()) - d.window - d.first
	if drop <= 0 {
		return
	}
	clear(d.texts[:drop])
	d.texts, d.first = d.texts[drop:], d.first+drop
}

// around returns a copy of the blocks that a request of the entries can show, by
// their numbers. The blocks of the request itself are among them, because a
// request that is split shows them.
func (d *nearTexts) around(entries []blockEntry) map[int]nearText {
	if d == nil {
		return nil
	}
	out := map[int]nearText{}
	for _, e := range entries {
		if e.number == noNumber {
			continue
		}
		for n := max(e.number-d.window, d.first); n <= e.number+d.window && n < d.next(); n++ {
			out[n] = d.texts[n-d.first]
		}
	}
	return out
}

// beside is the numbers of the blocks that a request shows before and after one
// of its blocks.
type beside struct{ before, after []int }

// besideEach returns what a request of the blocks with these numbers, in
// ascending order, shows beside each of them: up to window blocks on each side
// that the request does not translate, each of them once.
func besideEach(numbers []int, window int) []beside {
	out := make([]beside, len(numbers))
	shown := -1 // the last number that is in the request or shown beside it
	for i, n := range numbers {
		for k := max(n-window, shown+1); k < n; k++ {
			out[i].before = append(out[i].before, k)
		}
		shown = n
		for k := n + 1; k <= n+window && (i+1 == len(numbers) || k < numbers[i+1]); k++ {
			out[i].after = append(out[i].after, k)
			shown = k
		}
	}
	return out
}

type aroundKey struct{}

// withAround returns a context with the blocks that a request can show
// (nearTexts.around).
func withAround(ctx context.Context, texts map[int]nearText) context.Context {
	if len(texts) == 0 {
		return ctx
	}
	return context.WithValue(ctx, aroundKey{}, texts)
}

type nearbyKey struct{}

// withNearby returns a context with the blocks beside the one block of a request.
func withNearby(ctx context.Context, beside prompt.Context) context.Context {
	return context.WithValue(ctx, nearbyKey{}, beside)
}

// nearbyOf returns the blocks withNearby kept.
func nearbyOf(ctx context.Context) (before, after []prompt.Nearby) {
	beside, _ := ctx.Value(nearbyKey{}).(prompt.Context)
	return beside.Before, beside.After
}

// nearby returns the blocks that a request of the entries shows beside each of
// them. It takes the nearest first and leaves out what the request has no room
// for (nearbyBudget). It never cuts a block, because a part of a withheld value is
// not found by the rule that withholds it.
func (t *AITranslateTool) nearby(ctx context.Context, entries []blockEntry) []prompt.Context {
	out := make([]prompt.Context, len(entries))
	texts, _ := ctx.Value(aroundKey{}).(map[int]nearText)
	if len(texts) == 0 {
		return out
	}
	// A caller can give the blocks in another order than that of the document.
	var numbered []int // the entries with a number, in the order of the document
	for i, e := range entries {
		if e.number != noNumber {
			numbered = append(numbered, i)
		}
	}
	slices.SortStableFunc(numbered, func(a, b int) int { return entries[a].number - entries[b].number })
	numbers := make([]int, len(numbered))
	for k, i := range numbered {
		numbers[k] = entries[i].number
	}
	all := besideEach(numbers, t.contextWindow)
	left := nearbyBudget(t.provider)
	take := func(n int) (prompt.Nearby, bool) {
		text, ok := texts[n]
		if !ok {
			return prompt.Nearby{}, false
		}
		shown, ok := text.shown(ctx)
		cost := nearbyTokens(shown)
		if !ok || cost > left {
			return prompt.Nearby{}, false
		}
		left -= cost
		return shown, true
	}
	for distance := range t.contextWindow {
		for j, side := range all {
			i := numbered[j]
			if k := len(side.before) - 1 - distance; k >= 0 {
				if shown, ok := take(side.before[k]); ok {
					out[i].Before = append([]prompt.Nearby{shown}, out[i].Before...)
				}
			}
			if distance < len(side.after) {
				if shown, ok := take(side.after[distance]); ok {
					out[i].After = append(out[i].After, shown)
				}
			}
		}
	}
	return out
}

// shown returns the text as a request shows it, redacted under the policy of its
// own block (redaction.ReferenceText). ok is false when the request leaves it
// out.
func (n nearText) shown(ctx context.Context) (out prompt.Nearby, ok bool) {
	if out.Text, ok = redaction.ReferenceText(ctx, n.entry, n.source); !ok || strings.TrimSpace(out.Text) == "" {
		return prompt.Nearby{}, false
	}
	// An entity step looks for names in the source alone, so a translation can
	// hold a name that no rule knows.
	if len(n.target) > 0 && (n.entry == nil || !n.entry.Policy.Entities) {
		out.Translation, _ = redaction.ReferenceText(ctx, n.entry, n.target)
	}
	return out, true
}

// nearbyShare is the part of what a model reads that the blocks beside a request
// can take: one in nearbyShare.
const nearbyShare = 4

// nearbyBudget is how many tokens the blocks beside a request can take.
func nearbyBudget(p aiprovider.LLMProvider) int {
	if window := aiprovider.LimitsOf(p).ContextWindow; window > 0 {
		return window / nearbyShare
	}
	return aiprovider.ConservativeMaxOutputTokens / 2
}

// BlocksAround returns the ids of the document's blocks that the requests for
// these blocks show beside them, with an estimate of their tokens
// (AITranslateConfig.Document). The blocks themselves are not among them, though a
// request can show those of another request.
func (t *AITranslateTool) BlocksAround(blocks []*model.Block) (ids []string, tokens int) {
	d := t.document
	if d == nil {
		return nil, 0
	}
	counted := map[int]bool{}
	var numbers []int
	for _, b := range blocks {
		if n := d.read(b); n != noNumber {
			numbers, counted[n] = append(numbers, n), true
		}
	}
	for _, number := range numbers {
		for n := max(number-d.window, 0); n <= number+d.window && n < len(d.texts); n++ {
			if text := d.texts[n]; !counted[n] && len(text.source) > 0 {
				counted[n] = true
				ids = append(ids, text.block)
				tokens += nearbyTokens(prompt.Nearby{
					Text: model.RunsDisplayText(text.source), Translation: model.RunsDisplayText(text.target)})
			}
		}
	}
	return ids, tokens
}

// KeepAround drops the blocks of the document that no request for these blocks
// shows (AITranslateConfig.Document), and returns the ids of those that one shows
// beside them. A caller with a few blocks of a long document then keeps little of
// it in memory.
func (t *AITranslateTool) KeepAround(blocks []*model.Block) []string {
	d := t.document
	if d == nil {
		return nil
	}
	beside, _ := t.BlocksAround(blocks)
	given := make(map[string]int, len(blocks)+len(beside))
	keep := func(id string) {
		if n, ok := d.given[id]; ok {
			given[id] = n
		}
	}
	for _, b := range blocks {
		keep(b.ID)
	}
	for _, id := range beside {
		keep(id)
	}
	texts := make([]nearText, len(d.texts))
	for _, n := range given {
		texts[n] = d.texts[n]
	}
	d.given, d.texts = given, texts
	return beside
}

// LeaveOut removes blocks from the document of the tool
// (AITranslateConfig.Document). No later request shows them.
func (t *AITranslateTool) LeaveOut(ids []string) {
	if t.document == nil {
		return
	}
	for _, id := range ids {
		if n, ok := t.document.given[id]; ok {
			t.document.texts[n].source = nil
		}
	}
}

// nearbyTokens estimates what a block beside a request adds to it.
func nearbyTokens(n prompt.Nearby) int {
	tokens := NearbyOverheadTokens + estimateTokens(n.Text)
	if n.Translation != "" {
		tokens += NearbyOverheadTokens + estimateTokens(n.Translation)
	}
	return tokens
}

// leftAlone records the translation of a block that this run does not draft.
// served reports that the tool put it there from the store, where it answers the
// source. It leaves out a translation that a reviewer or a check turned down, and
// one that the store has for an earlier source of the text.
func (g *textGroups) leftAlone(ctx context.Context, n int, b *model.Block, served bool) {
	target := b.TargetRuns(g.t.targetLocale)
	if g.near == nil || n == noNumber || len(target) == 0 {
		return
	}
	if g.near.given != nil && !served {
		return // the caller has marked the translations to show
	}
	feedback := g.t.feedback.ForBlock(ctx, b.UnitKey())
	if feedback.Held || !served && (len(feedback.Rejections) > 0 || g.stored.outdated(ctx, b, target)) {
		return
	}
	g.near.translated(n, target)
}

// drafted records the translations a request made. A text that kept what it had
// got no usable draft, and what it has was to be replaced.
func (g *textGroups) drafted(entries []blockEntry) {
	for _, e := range entries {
		target := e.block.TargetRuns(g.t.targetLocale)
		if len(target) > 0 && !(len(e.had) > 0 && bytes.Equal(model.CanonicalRunsJSON(e.had), model.CanonicalRunsJSON(target))) {
			g.near.translated(e.number, target)
		}
	}
}
