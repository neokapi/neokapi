package store

import (
	"container/list"
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/workspace"
)

// DefaultSegmentBudget is the number of segment bytes LogSegments keeps
// decoded. A decoded segment takes about as much memory as its bytes.
const DefaultSegmentBudget = 192 << 20

// LogSegments is the server's one cache of decoded log segments. Every reader
// of a project's log reads its segments here, so each segment is held decoded
// once, however many readers read it.
var LogSegments = NewSegmentCache(DefaultSegmentBudget)

// LogSegment is one segment of a project's log, decoded under the project's
// key. Its operations are shared by every reader and must not be changed.
type LogSegment struct {
	Name     string
	Ops      []workspace.Op
	SHA256   string
	PushedBy Pusher
	// PushedAt is when the server stored the segment, in nanoseconds.
	PushedAt int64
	size     int64
}

// SegmentReader reads one context object of a project.
type SegmentReader interface {
	GetContextObject(ctx context.Context, projectID, name string) (*ContextObject, error)
}

// SegmentCache holds decoded log segments by project, key and name, up to a
// budget of segment bytes. A context object is never replaced, so a segment
// read once is the same on every later reading. Past the budget the segments
// read least recently are dropped, and the functions registered with OnEvict
// are told which project lost one. A segment larger than the whole budget is
// decoded for its reader and not kept.
type SegmentCache struct {
	mu       sync.Mutex
	budget   int64
	used     int64
	lru      *list.List
	entries  map[string]*list.Element
	inflight map[string]*segmentRead
	onEvict  []*evictHook
}

// evictHook is one function registered with OnEvict.
type evictHook struct{ fn func(projectID string) bool }

type cachedLogSegment struct {
	key     string
	project string
	seg     *LogSegment
}

// segmentRead is a read in progress, which concurrent readers of the same
// segment wait for rather than decoding it again.
type segmentRead struct {
	done chan struct{}
	seg  *LogSegment
	err  error
}

// NewSegmentCache returns a cache keeping up to budget segment bytes.
func NewSegmentCache(budget int64) *SegmentCache {
	return &SegmentCache{budget: budget, lru: list.New(), entries: map[string]*list.Element{}, inflight: map[string]*segmentRead{}}
}

// OnEvict registers fn to be called, without the cache's lock held, with the
// project each dropped segment belonged to. A function that returns false is
// not called again.
func (c *SegmentCache) OnEvict(fn func(projectID string) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onEvict = append(c.onEvict, &evictHook{fn})
}

// Used is the number of segment bytes the cache holds.
func (c *SegmentCache) Used() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used
}

// Segments returns the named segments of a project, decoded under key, in the
// order of names. A segment the cache does not hold is read through r.
func (c *SegmentCache) Segments(ctx context.Context, r SegmentReader, projectID string, key workspace.ProjectKey, names []string) ([]*LogSegment, error) {
	out := make([]*LogSegment, 0, len(names))
	for _, name := range names {
		seg, err := c.Segment(ctx, r, projectID, key, name)
		if err != nil {
			return nil, err
		}
		out = append(out, seg)
	}
	return out, nil
}

// Segment returns one segment of a project, decoded under key.
func (c *SegmentCache) Segment(ctx context.Context, r SegmentReader, projectID string, key workspace.ProjectKey, name string) (*LogSegment, error) {
	ck := partjoin.NUL(projectID, string(key), name)
	c.mu.Lock()
	if el, ok := c.entries[ck]; ok {
		c.lru.MoveToFront(el)
		seg := el.Value.(*cachedLogSegment).seg
		c.mu.Unlock()
		return seg, nil
	}
	if read, ok := c.inflight[ck]; ok {
		c.mu.Unlock()
		select {
		case <-read.done:
			return read.seg, read.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	read := &segmentRead{done: make(chan struct{})}
	c.inflight[ck] = read
	c.mu.Unlock()

	read.seg, read.err = decodeLogSegment(ctx, r, projectID, key, name)

	c.mu.Lock()
	delete(c.inflight, ck)
	var evicted []string
	if read.err == nil {
		evicted = c.keep(ck, projectID, read.seg)
	}
	hooks := slices.Clone(c.onEvict)
	c.mu.Unlock()
	close(read.done)
	c.notify(hooks, evicted)
	return read.seg, read.err
}

// notify tells each hook which projects lost a segment, once per project,
// and unregisters the hooks that answer false.
func (c *SegmentCache) notify(hooks []*evictHook, evicted []string) {
	if len(evicted) == 0 {
		return
	}
	slices.Sort(evicted)
	evicted = slices.Compact(evicted)
	for _, h := range hooks {
		for _, project := range evicted {
			if !h.fn(project) {
				c.mu.Lock()
				c.onEvict = slices.DeleteFunc(c.onEvict, func(o *evictHook) bool { return o == h })
				c.mu.Unlock()
				break
			}
		}
	}
}

// keep adds a segment and drops the least recently read past the budget,
// returning the project of each segment dropped. The caller holds the lock.
func (c *SegmentCache) keep(ck, projectID string, seg *LogSegment) []string {
	if seg.size > c.budget {
		return nil
	}
	c.entries[ck] = c.lru.PushFront(&cachedLogSegment{key: ck, project: projectID, seg: seg})
	c.used += seg.size
	var evicted []string
	for c.used > c.budget {
		el := c.lru.Back()
		old := el.Value.(*cachedLogSegment)
		c.lru.Remove(el)
		delete(c.entries, old.key)
		c.used -= old.seg.size
		evicted = append(evicted, old.project)
	}
	return evicted
}

func decodeLogSegment(ctx context.Context, r SegmentReader, projectID string, key workspace.ProjectKey, name string) (*LogSegment, error) {
	obj, err := r.GetContextObject(ctx, projectID, name)
	if err != nil {
		return nil, err
	}
	ops, err := workspace.DecodeSegment(obj.Data, key)
	if err != nil {
		return nil, fmt.Errorf("context log: segment %s: %w", name, err)
	}
	return &LogSegment{
		Name: name, Ops: ops, SHA256: obj.SHA256, PushedBy: obj.PushedBy,
		PushedAt: obj.PushedAt.UnixNano(), size: int64(len(obj.Data)),
	}, nil
}
