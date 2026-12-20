package tool_test

import (
	"context"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fanOutTool emits factor output parts for every input part. With factor > 1 it
// produces more parts than it consumes, which deadlocks any RunOnParts that
// drains the output channel only after Process returns (the output buffer is
// sized to len(input)).
type fanOutTool struct {
	tool.BaseTool
	factor int
}

func (f *fanOutTool) Process(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error {
	for p := range in {
		for range f.factor {
			select {
			case out <- p:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return nil
}

func TestRunOnParts_FanOutDoesNotDeadlock(t *testing.T) {
	const inputParts, factor = 4, 8 // 32 outputs > 4-slot buffer

	parts := make([]*model.Part, 0, inputParts)
	for range inputParts {
		parts = append(parts, &model.Part{Type: model.PartBlock})
	}

	ft := &fanOutTool{factor: factor}
	ft.ToolName = "fan-out"

	done := make(chan struct{})
	var (
		result []*model.Part
		err    error
	)
	go func() {
		result, err = tool.RunOnParts(context.Background(), ft, parts)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunOnParts deadlocked on a fan-out tool")
	}

	require.NoError(t, err)
	require.Len(t, result, inputParts*factor)
}

func TestRunOnParts_EmptyInput(t *testing.T) {
	ft := &fanOutTool{factor: 1}
	ft.ToolName = "noop"
	result, err := tool.RunOnParts(context.Background(), ft, nil)
	require.NoError(t, err)
	assert.Empty(t, result)
}

func TestReadAll(t *testing.T) {
	parts := []*model.Part{makeBlock("a", "one"), makeData("d"), makeBlock("b", "two")}
	in := make(chan *model.Part, len(parts))
	for _, p := range parts {
		in <- p
	}
	close(in)
	got, err := tool.ReadAll(t.Context(), in)
	require.NoError(t, err)
	assert.Equal(t, parts, got)
}

func TestReadAll_CancelIdleInput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got, err := tool.ReadAll(ctx, make(chan *model.Part))
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, got)
}

type panickingTool struct{ tool.BaseTool }

func (*panickingTool) Process(context.Context, <-chan *model.Part, chan<- *model.Part) error {
	panic("bad block")
}

// A tool that panics raises on the caller's goroutine, where it can recover.
func TestRunOnParts_RaisesAPanicOnTheCaller(t *testing.T) {
	assert.Panics(t, func() {
		_, _ = tool.RunOnParts(t.Context(), &panickingTool{}, []*model.Part{{Type: model.PartBlock}})
	})
}
