package tool

import (
	"context"
	"math"

	"github.com/neokapi/neokapi/core/model"
)

// A Keeper keeps the parts that the steps of a run leave out. A run that
// writes a file over the layout of its input sets one: the layout has a place
// for each text, and the writer leaves the place empty when the text does not
// arrive. Steps run at the same time, so a Keeper is safe for concurrent use.
//
// step is the position of a step in the run, counted from 0, and -1 when it is
// not known, as inside a nested pipeline.
type Keeper interface {
	// Keep receives the parts that a step leaves out between two that it
	// passes on, before it passes on the second. before is that second part,
	// and nil at the end of the document.
	Keep(step int, name string, parts []*model.Part, before *model.Part)
	// Withholds marks a step that takes values out of the texts it reads, or
	// may do so. A step calls it before it reads its first part.
	Withholds(step int)
	// Restores marks a step that puts such values back, in the same way.
	Restores(step int)
}

type (
	keeperCtxKey struct{}
	stepCtxKey   struct{}
	nestedCtxKey struct{}
)

// WithKeeper returns the context of a run whose left-out parts go to k.
func WithKeeper(ctx context.Context, k Keeper) context.Context {
	return context.WithValue(ctx, keeperCtxKey{}, k)
}

// AtStep returns the context of the step at position i of a run.
func AtStep(ctx context.Context, i int) context.Context {
	return context.WithValue(ctx, stepCtxKey{}, i)
}

// Nested returns the context of a pipeline that runs inside the step ctx
// belongs to, over the parts that come before end. The step calls Withholds
// when it starts, since the pipeline can hold a redact step that runs late or
// never. A text that the pipeline leaves out then counts as one that a redact
// step has yet to read.
func Nested(ctx context.Context, end *model.Part) context.Context {
	return context.WithValue(ctx, nestedCtxKey{}, end)
}

// Withholds tells the run that the step ctx belongs to takes values out of the
// texts it reads, so a text that an earlier step left out still holds them.
func Withholds(ctx context.Context) {
	if k, ok := ctx.Value(keeperCtxKey{}).(Keeper); ok {
		k.Withholds(laterStep(ctx))
	}
}

// Restores tells the run that the step ctx belongs to puts withheld values
// back, so a text that an earlier step left out is still without them.
func Restores(ctx context.Context) {
	if k, ok := ctx.Value(keeperCtxKey{}).(Keeper); ok {
		k.Restores(laterStep(ctx))
	}
}

// laterStep is the position of the step ctx belongs to. A step whose position
// is not known counts as the last one, so no text passes it unnoticed.
func laterStep(ctx context.Context) int {
	if i, ok := ctx.Value(stepCtxKey{}).(int); ok {
		return i
	}
	return math.MaxInt32
}

// LeftParts holds the parts a step has left out since the last one it passed
// on. BaseTool uses it for a handler that drops a part. A tool with a Process
// of its own uses it itself.
type LeftParts struct {
	keeper Keeper
	step   int
	name   string
	end    *model.Part // comes after the last part, nil at the end of the document
	parts  []*model.Part
}

// LeavingOut returns the LeftParts of the step ctx belongs to. It holds nothing
// in a run without a Keeper.
func LeavingOut(ctx context.Context, name string) *LeftParts {
	l := &LeftParts{name: name, step: -1}
	l.keeper, _ = ctx.Value(keeperCtxKey{}).(Keeper)
	if end, ok := ctx.Value(nestedCtxKey{}).(*model.Part); ok {
		l.end = end
	} else if i, ok := ctx.Value(stepCtxKey{}).(int); ok {
		l.step = i
	}
	return l
}

// Add leaves p out of the run.
func (l *LeftParts) Add(p *model.Part) {
	if l.keeper != nil {
		l.parts = append(l.parts, p)
	}
}

// Before hands over what was added since the last call. The step calls it
// before it passes on next, and with nil at the end of its input.
func (l *LeftParts) Before(next *model.Part) {
	if next == nil {
		next = l.end
	}
	if len(l.parts) > 0 {
		l.keeper.Keep(l.step, l.name, l.parts, next)
		l.parts = nil
	}
}
