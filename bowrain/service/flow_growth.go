package service

import (
	"context"
	"sync"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
)

// growthRoom is how much a pass may add to its content besides eight times the
// content's own size. A translation, a pseudo-translation or a replacement
// stays far below it.
const growthRoom = 64 << 20

// limitGrowth puts a guard behind each tool of a pass. The guards stop the pass
// once the tools have written far more than they were given, so one flow cannot
// use up the memory of the server it shares with every other workspace.
func limitGrowth(tools []tool.Tool, blocks []*model.Block) []tool.Tool {
	g := &growth{weights: make(map[*model.Block]int64, len(blocks))}
	for _, b := range blocks {
		w := blockWeight(b)
		g.weights[b] = w
		g.total += w
	}
	g.most = growthRoom + 9*g.total
	out := make([]tool.Tool, 0, 2*len(tools))
	for _, t := range tools {
		out = append(out, t, &growthGuard{Tool: t, growth: g})
	}
	return out
}

// growth is the size of a pass's content as its tools leave it.
type growth struct {
	mu      sync.Mutex
	weights map[*model.Block]int64
	total   int64
	most    int64
}

func (g *growth) add(b *model.Block) error {
	w := blockWeight(b)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.total += w - g.weights[b]
	g.weights[b] = w
	if g.total > g.most {
		return refusal.New("the flow makes the content too large for the server")
	}
	return nil
}

// blockWeight estimates the memory a block's texts take, in every language,
// with their inline codes.
func blockWeight(b *model.Block) int64 {
	var n int64
	for _, e := range b.EachEdition {
		n += runsWeight(e.Runs)
	}
	return n
}

// runWeight is what a run takes besides its texts: a tool can cut a text into a
// code for each character.
const runWeight = 128

func runsWeight(runs []model.Run) int64 {
	n := int64(len(runs)) * runWeight
	for _, r := range runs {
		switch {
		case r.Text != nil:
			n += int64(len(r.Text.Text))
		case r.Ph != nil:
			n += int64(len(r.Ph.Data) + len(r.Ph.Equiv) + len(r.Ph.Disp))
		case r.PcOpen != nil:
			n += int64(len(r.PcOpen.Data) + len(r.PcOpen.Equiv) + len(r.PcOpen.Disp))
		case r.PcClose != nil:
			n += int64(len(r.PcClose.Data) + len(r.PcClose.Equiv))
		case r.Sub != nil:
			n += int64(len(r.Sub.Equiv))
		case r.Plural != nil:
			for _, form := range r.Plural.Forms {
				n += runsWeight(form)
			}
		case r.Select != nil:
			for _, c := range r.Select.Cases {
				n += runsWeight(c)
			}
		}
	}
	return n
}

// growthGuard passes the content of the tool before it on, and weighs it. It
// takes that tool's name, so a failure is reported for the tool.
type growthGuard struct {
	tool.Tool
	growth *growth
}

// Process implements tool.Tool.
func (t *growthGuard) Process(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case p, ok := <-in:
			if !ok {
				return nil
			}
			if b, isBlock := p.Resource.(*model.Block); isBlock && p.Type == model.PartBlock {
				if err := t.growth.add(b); err != nil {
					return err
				}
			}
			select {
			case out <- p:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}
