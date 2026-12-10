package server

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreobserve "github.com/neokapi/neokapi/core/observe"
)

// spanRecorder is a tracer that records each span with the span it nests in.
type spanRecorder struct {
	mu    sync.Mutex
	spans []*recordedSpan
}

type recordedSpan struct {
	op, name, parent string
	attrs            map[string]string
	ended            bool
}

type parentSpanKey struct{}

func (r *spanRecorder) Start(ctx context.Context, op, name string) (context.Context, coreobserve.Span) {
	parent, _ := ctx.Value(parentSpanKey{}).(string)
	sp := &recordedSpan{op: op, name: name, parent: parent, attrs: map[string]string{}}
	r.mu.Lock()
	r.spans = append(r.spans, sp)
	r.mu.Unlock()
	return context.WithValue(ctx, parentSpanKey{}, name), sp
}

func (s *recordedSpan) SetAttr(k, v string) { s.attrs[k] = v }
func (s *recordedSpan) End(error)           { s.ended = true }

// byName returns the recorded spans of one name.
func (r *spanRecorder) byName(name string) []*recordedSpan {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*recordedSpan
	for _, sp := range r.spans {
		if sp.name == name {
			out = append(out, sp)
		}
	}
	return out
}

// A session start is traced phase by phase: the log's reading, with the
// segment fetch inside it, the dealing of the cards, and the reach count.
func TestContextSessions_StartIsTracedByPhase(t *testing.T) {
	_, _, _, start, _ := reachProject(t, 5)
	rec := &spanRecorder{}
	coreobserve.Register(rec)
	t.Cleanup(func() { coreobserve.Register(nil) })

	sess := start()
	require.NotEmpty(t, sess.Cards)

	read := rec.byName("context log: read")
	require.NotEmpty(t, read, "the log's reading is a span")
	fetch := rec.byName("context log: fetch segments")
	require.NotEmpty(t, fetch, "the segment fetch is a span")
	assert.Equal(t, "context log: read", fetch[0].parent, "the fetch nests in the log's reading")
	assert.NotEmpty(t, fetch[0].attrs["segments"])
	assert.NotEmpty(t, fetch[0].attrs["cached"])

	deal := rec.byName("context deck: deal cards")
	require.NotEmpty(t, deal, "dealing the cards is a span")
	assert.NotEmpty(t, deal[0].attrs["cards"])

	reach := rec.byName("context reach: count blocks")
	require.Len(t, reach, 1, "the reach count is one span")
	assert.NotEqual(t, "0", reach[0].attrs["counted"], "the cards without a reach are counted")
	assert.Equal(t, "0", reach[0].attrs["recorded"])

	for _, sp := range rec.spans {
		assert.True(t, sp.ended, "span %s is ended", sp.name)
	}
}
