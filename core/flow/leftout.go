package flow

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/tool"
)

// LeftOut keeps the parts the steps of a run leave out (tool.LeftParts) and
// gives them to the writer in their place, as the step received them.
//
// A run that writes a file over the layout of its input uses one. A run that
// converts to another format uses none, and the file it writes is without the
// parts. A nil LeftOut keeps nothing.
//
// A text whose withheld values are the business of a later step is not given
// to the writer: a redact step has yet to read it, or an unredact step has yet
// to put its values back. Neither is one that a nested pipeline left out, or a
// step before one (tool.Nested). Err then returns an error, and the run fails.
type LeftOut struct {
	mu sync.Mutex
	// before holds the parts by the part they come before.
	before map[any][]leftPart
	// order lists the keys of before in the order they were added.
	order []any
	// withholds and restores are the positions of the last redact step and the
	// last unredact step, counted from 1, and 0 when the run has none.
	withholds, restores int

	// number counts the texts of the document, as they go to the writer.
	number int
	texts  []LeftOutTexts
	held   []LeftOutTexts
}

type leftPart struct {
	part *model.Part
	step int
	name string
}

// LeftOutTexts are the texts one step left out of a run, by their numbers
// among the texts of the document, counted from 1. A message says where a text
// is by its number, since the name of a block can hold the words of its
// document.
type LeftOutTexts struct {
	Step  string
	Texts []int
}

// Numbers lists the blocks for a message: "block 2", "blocks 2, 5 and 9". It lists
// at most limit of them.
func (t LeftOutTexts) Numbers(limit int) string {
	if len(t.Texts) == 1 {
		return "block " + strconv.Itoa(t.Texts[0])
	}
	var out []string
	for _, n := range t.Texts[:min(len(t.Texts), limit)] {
		out = append(out, strconv.Itoa(n))
	}
	last := strconv.Itoa(len(t.Texts)-len(out)) + " more"
	if len(out) == len(t.Texts) {
		last, out = out[len(out)-1], out[:len(out)-1]
	}
	return "blocks " + strings.Join(out, ", ") + " and " + last
}

// maxNumbersInError bounds the texts Err lists for each step.
const maxNumbersInError = 10

// Texts lists the texts the file kept, by step. It is complete once the writer
// has received the last part.
func (l *LeftOut) Texts() []LeftOutTexts {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.texts
}

// Err returns an error when a step left out a text that the file cannot keep,
// because of the redact or unredact step that comes later. It is complete once
// the writer has received the last part.
func (l *LeftOut) Err() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	var errs []error
	for _, t := range l.held {
		errs = append(errs, fmt.Errorf("%s leaves out %s, and a later step can redact blocks or restore redacted values, so the file cannot keep what was left out. Let %[1]s pass on each block, or move it after that step",
			termtext.Plain(t.Step, 60), t.Numbers(maxNumbersInError)))
	}
	return errors.Join(errs...)
}

// Context returns ctx for the steps of the run.
func (l *LeftOut) Context(ctx context.Context) context.Context {
	if l == nil {
		return ctx
	}
	return tool.WithKeeper(ctx, leftOutKeeper{l})
}

// leftOutKeeper is the side of a LeftOut that the steps see.
type leftOutKeeper struct{ *LeftOut }

var _ tool.Keeper = leftOutKeeper{}

func (l leftOutKeeper) Withholds(step int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.withholds = max(l.withholds, step+1)
}

func (l leftOutKeeper) Restores(step int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.restores = max(l.restores, step+1)
}

func (l leftOutKeeper) Keep(step int, name string, parts []*model.Part, before *model.Part) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.before == nil {
		l.before = map[any][]leftPart{}
	}
	key := leftOutKey(before)
	if _, ok := l.before[key]; !ok {
		l.order = append(l.order, key)
	}
	for _, p := range parts {
		l.before[key] = append(l.before[key], leftPart{part: p, step: step, name: name})
	}
}

// leftOutKey identifies p between the step that passes it on and the writer: a
// block by its id, and any other part by itself. It is nil for the end of the
// document.
func leftOutKey(p *model.Part) any {
	if p == nil {
		return nil
	}
	if b := blockOf(p); b != nil {
		return b.ID
	}
	return p
}

func blockOf(p *model.Part) *model.Block {
	b, _ := p.Resource.(*model.Block)
	return b
}

// take removes and returns the parts that come before the part with key, each
// after the parts an earlier step left out before it.
func (l *LeftOut) take(key any) []leftPart {
	parts, ok := l.before[key]
	if !ok {
		return nil
	}
	delete(l.before, key)
	l.order = slices.DeleteFunc(l.order, func(k any) bool { return k == key })
	var out []leftPart
	for _, p := range parts {
		out = append(out, l.take(leftOutKey(p.part))...)
		out = append(out, p)
	}
	return out
}

// restore returns the parts the writer receives of kept, and counts the texts
// in it. A part arrives at the writer after every step has started, so the
// redact and unredact steps behind the one that left a text out are known.
func (l *LeftOut) restore(kept []leftPart) []*model.Part {
	var out []*model.Part
	for _, k := range kept {
		b := blockOf(k.part)
		if b == nil {
			out = append(out, k.part)
			continue
		}
		l.number++
		at := k.step + 1
		if l.withholds > at || (l.restores > at && holdsStandIns(b)) {
			l.held = addText(l.held, k.name, l.number)
			continue
		}
		l.texts = addText(l.texts, k.name, l.number)
		out = append(out, k.part)
	}
	return out
}

// holdsStandIns reports whether a redact step has taken values out of b.
func holdsStandIns(b *model.Block) bool {
	ann, ok := model.AnnoAs[*redaction.SecretAnnotation](b, redaction.SecretAnnotationKey)
	return ok && ann != nil && len(ann.Values) > 0
}

func addText(texts []LeftOutTexts, step string, number int) []LeftOutTexts {
	i := slices.IndexFunc(texts, func(t LeftOutTexts) bool { return t.Step == step })
	if i < 0 {
		return append(texts, LeftOutTexts{Step: step, Texts: []int{number}})
	}
	texts[i].Texts = append(texts[i].Texts, number)
	return texts
}

// Restored yields parts, the parts that leave the last step, with those that a
// step left out in their place.
func (l *LeftOut) Restored(parts iter.Seq[*model.Part]) iter.Seq[*model.Part] {
	if l == nil {
		return parts
	}
	return func(yield func(*model.Part) bool) {
		for p := range parts {
			l.mu.Lock()
			kept := l.restore(l.take(leftOutKey(p)))
			if blockOf(p) != nil {
				l.number++
			}
			l.mu.Unlock()
			for _, k := range append(kept, p) {
				if !yield(k) {
					return
				}
			}
		}
		l.mu.Lock()
		var rest []*model.Part
		for len(l.order) > 0 {
			rest = append(rest, l.restore(l.take(l.order[0]))...)
		}
		l.mu.Unlock()
		for _, k := range rest {
			if !yield(k) {
				return
			}
		}
	}
}

// received yields the parts a channel delivers.
func received(parts <-chan *model.Part) iter.Seq[*model.Part] {
	return func(yield func(*model.Part) bool) {
		for p := range parts {
			if !yield(p) {
				return
			}
		}
	}
}
