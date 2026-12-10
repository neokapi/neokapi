package store

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreobserve "github.com/neokapi/neokapi/core/observe"
	"github.com/neokapi/neokapi/core/workspace"
)

// segmentObjects is a project's segments in memory, counting the reads of
// each.
type segmentObjects struct {
	mu    sync.Mutex
	data  map[string][]byte
	reads map[string]int
	gate  chan struct{}
}

// size is the number of bytes the segments hold.
func (o *segmentObjects) size() int64 {
	var n int64
	for _, data := range o.data {
		n += int64(len(data))
	}
	return n
}

func (o *segmentObjects) GetContextObject(_ context.Context, _, name string) (*ContextObject, error) {
	if o.gate != nil {
		<-o.gate
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.reads[name]++
	data, ok := o.data[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoContextObject, name)
	}
	// A store reads the bytes afresh on every call.
	return &ContextObject{Name: name, Data: bytes.Clone(data), PushedAt: time.Unix(0, 1)}, nil
}

// testSegments writes n segments of the project key, each holding ops
// operations with a payload of payload bytes.
func testSegments(t testing.TB, key workspace.ProjectKey, n, ops, payload int) (*segmentObjects, []string) {
	t.Helper()
	o := &segmentObjects{data: map[string][]byte{}, reads: map[string]int{}}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	body := `{"note":"` + strings.Repeat("x", payload) + `"}`
	var names []string
	for i := range n {
		var seg []workspace.Op
		for range ops {
			at = at.Add(time.Millisecond)
			seg = append(seg, workspace.Op{ID: workspace.NewOpID(at, ""), Project: key, Kind: "context.observe", Payload: []byte(body), At: at})
		}
		data, err := workspace.EncodeSegment(seg)
		require.NoError(t, err)
		name := workspace.SegmentName(fmt.Sprintf("w%03d", i), seg[0].ID)
		o.data[name] = bytes.Clone(data)
		names = append(names, name)
	}
	return o, names
}

// Two readers of one log share each decoded segment: the second reads
// nothing and gets the operations the first decoded.
func TestSegmentCache_ReadersShareOneDecodedSegment(t *testing.T) {
	c := NewSegmentCache(1 << 30)
	objects, names := testSegments(t, "site", 3, 4, 10)

	first, err := c.Segments(t.Context(), objects, "p1", "site", names)
	require.NoError(t, err)
	second, err := c.Segments(t.Context(), objects, "p1", "site", names)
	require.NoError(t, err)
	require.Len(t, second, 3)
	for i := range first {
		assert.Same(t, first[i], second[i], "one decoded copy of %s", names[i])
		assert.Len(t, first[i].Ops, 4)
		assert.Equal(t, 1, objects.reads[names[i]], "segment %s read once", names[i])
	}
	assert.Equal(t, objects.size(), c.Used())

	// Another key names another reading of the same bytes.
	_, err = c.Segments(t.Context(), objects, "p1", "other", names[:1])
	require.Error(t, err, "the segment holds operations of site, not other")
}

// Concurrent readers of a segment nobody holds yet decode it once.
func TestSegmentCache_ConcurrentReadersDecodeOnce(t *testing.T) {
	c := NewSegmentCache(1 << 30)
	objects, names := testSegments(t, "site", 1, 2, 10)
	objects.gate = make(chan struct{})
	var wg sync.WaitGroup
	var got [8]*LogSegment
	var started atomic.Int32
	for i := range got {
		wg.Go(func() {
			started.Add(1)
			seg, err := c.Segment(t.Context(), objects, "p1", "site", names[0])
			assert.NoError(t, err)
			got[i] = seg
		})
	}
	for started.Load() < int32(len(got)) {
		runtime.Gosched()
	}
	close(objects.gate)
	wg.Wait()
	for _, seg := range got {
		assert.Same(t, got[0], seg)
	}
	assert.Equal(t, 1, objects.reads[names[0]])
}

// Past its budget the cache drops the segments read least recently, tells
// each registered function which project lost one, and reads a dropped
// segment again when it is asked for. A function that answers false is not
// called again.
func TestSegmentCache_StaysWithinItsBudget(t *testing.T) {
	objects, names := testSegments(t, "site", 6, 2, 100)
	size := int64(len(objects.data[names[0]]))
	c := NewSegmentCache(3*size + size/2)

	var evicted []string
	c.OnEvict(func(project string) bool {
		evicted = append(evicted, project)
		return true
	})
	calls := 0
	c.OnEvict(func(string) bool {
		calls++
		return false
	})

	_, err := c.Segments(t.Context(), objects, "p1", "site", names)
	require.NoError(t, err)
	assert.LessOrEqual(t, c.Used(), 3*size+size/2)
	assert.Equal(t, []string{"p1", "p1", "p1"}, evicted)
	assert.Equal(t, 1, calls, "the hook that answered false was unregistered")

	seg, err := c.Segment(t.Context(), objects, "p1", "site", names[0])
	require.NoError(t, err)
	assert.Len(t, seg.Ops, 2)
	assert.Equal(t, 2, objects.reads[names[0]], "the dropped segment is read again")
	assert.Equal(t, 1, objects.reads[names[5]])
}

// A segment larger than the whole budget is decoded for its reader and not
// kept.
func TestSegmentCache_KeepsNothingLargerThanItsBudget(t *testing.T) {
	objects, names := testSegments(t, "site", 1, 2, 1000)
	c := NewSegmentCache(100)
	seg, err := c.Segment(t.Context(), objects, "p1", "site", names[0])
	require.NoError(t, err)
	assert.Len(t, seg.Ops, 2)
	assert.Zero(t, c.Used())
}

// retainedHeap is the live heap, after collecting what is garbage.
func retainedHeap() int64 {
	runtime.GC()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return int64(ms.HeapAlloc)
}

// The heap a log takes is one decoded copy of it, however many readers read
// it.
func TestSegmentCache_HeapIsOneCopyOfTheLog(t *testing.T) {
	objects, names := testSegments(t, "site", 40, 50, 4000)
	raw := objects.size()
	c := NewSegmentCache(1 << 30)
	before := retainedHeap()
	var held [][]*LogSegment
	for range 3 {
		segs, err := c.Segments(t.Context(), objects, "p1", "site", names)
		require.NoError(t, err)
		held = append(held, segs)
	}
	grown := retainedHeap() - before
	t.Logf("log %.1f MB, retained %.1f MB after three readings", float64(raw)/1e6, float64(grown)/1e6)
	assert.Less(t, grown, raw*3/2, "three readings retain one decoded copy")
	runtime.KeepAlive(held)
	runtime.KeepAlive(c)
	runtime.KeepAlive(objects)
}

// A cache whose budget is below the log's size retains about its budget.
func TestSegmentCache_HeapStaysNearItsBudget(t *testing.T) {
	objects, names := testSegments(t, "site", 40, 50, 4000)
	raw := objects.size()
	c := NewSegmentCache(raw / 4)
	before := retainedHeap()
	_, err := c.Segments(t.Context(), objects, "p1", "site", names)
	require.NoError(t, err)
	grown := retainedHeap() - before
	t.Logf("log %.1f MB, budget %.1f MB, retained %.1f MB", float64(raw)/1e6, float64(raw/4)/1e6, float64(grown)/1e6)
	assert.Less(t, grown, raw/2, "a bounded cache retains about its budget")
	runtime.KeepAlive(c)
	runtime.KeepAlive(objects)
}

// streamingObjects is segmentObjects that also streams, counting its queries.
type streamingObjects struct {
	*segmentObjects
	streams int
}

func (o *streamingObjects) StreamContextObjects(ctx context.Context, projectID string, names []string, fn func(*ContextObject) error) error {
	o.streams++
	for _, name := range names {
		if _, ok := o.data[name]; !ok {
			continue
		}
		obj, err := o.GetContextObject(ctx, projectID, name)
		if err != nil {
			return err
		}
		if err := fn(obj); err != nil {
			return err
		}
	}
	return nil
}

// A store that streams objects gives every segment the cache does not hold
// in one query, and only those.
func TestSegmentCache_ReadsWhatItLacksInOneQuery(t *testing.T) {
	objects, names := testSegments(t, "site", 5, 2, 10)
	s := &streamingObjects{segmentObjects: objects}
	c := NewSegmentCache(1 << 30)

	_, err := c.Segments(t.Context(), s, "p1", "site", names[:2])
	require.NoError(t, err)
	segs, err := c.Segments(t.Context(), s, "p1", "site", names)
	require.NoError(t, err)
	require.Len(t, segs, 5)
	for i, seg := range segs {
		assert.Equal(t, names[i], seg.Name, "the segments come in the order named")
		assert.Equal(t, 1, objects.reads[names[i]], "segment %s is read once", names[i])
	}
	assert.Equal(t, 2, s.streams, "one query for the first two, one for the other three")

	_, err = c.Segments(t.Context(), s, "p1", "site", []string{names[0], "log/w9/missing.jsonl", "log/w9/gone.jsonl"})
	require.ErrorIs(t, err, ErrNoContextObject, "a name the store does not hold reads as it does alone")
	seg, err := c.Segment(t.Context(), s, "p1", "site", names[4])
	require.NoError(t, err)
	assert.Same(t, segs[4], seg, "a failed read leaves the segments held")
}

// attrTracer records the attributes of each span it opens.
type attrTracer struct{ spans []map[string]string }

type attrSpan map[string]string

func (a *attrTracer) Start(ctx context.Context, _, _ string) (context.Context, coreobserve.Span) {
	sp := attrSpan{}
	a.spans = append(a.spans, sp)
	return ctx, sp
}

func (s attrSpan) SetAttr(k, v string) { s[k] = v }
func (attrSpan) End(error)             {}

// A read of segments is one span that says how many the cache held and how
// many bytes it read for the others.
func TestSegmentCache_TracesWhatItRead(t *testing.T) {
	objects, names := testSegments(t, "site", 3, 2, 10)
	c := NewSegmentCache(1 << 30)
	tr := &attrTracer{}
	ctx := coreobserve.WithTracer(t.Context(), tr)

	_, err := c.Segments(ctx, objects, "p1", "site", names[:1])
	require.NoError(t, err)
	_, err = c.Segments(ctx, objects, "p1", "site", names)
	require.NoError(t, err)
	require.Len(t, tr.spans, 2)
	assert.Equal(t, map[string]string{"segments": "3", "cached": "1", "read": "2",
		"bytes": tr.spans[1]["bytes"], "decode_ms": tr.spans[1]["decode_ms"]}, tr.spans[1])
	assert.NotEqual(t, "0", tr.spans[1]["bytes"])

	_, err = c.Segments(ctx, objects, "p1", "site", names)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"segments": "3", "cached": "3", "read": "0"}, tr.spans[2],
		"a read the cache answers reads nothing")
}
