package store

import (
	"container/list"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	coreobserve "github.com/neokapi/neokapi/core/observe"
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
	PushedBy Pusher
	ObjectVersion
	size int64
}

// SegmentReader reads one context object of a project.
type SegmentReader interface {
	GetContextObject(ctx context.Context, projectID, name string) (*ContextObject, error)
}

// ContextObjectStreamer reads several objects of a project in one query,
// handing each to fn as it arrives, so a reader holds one object's bytes at a
// time. Names the project does not hold are skipped; the objects arrive in
// name order. An error from fn stops the read and is returned.
type ContextObjectStreamer interface {
	StreamContextObjects(ctx context.Context, projectID string, names []string, fn func(*ContextObject) error) error
}

// SegmentCache holds decoded log segments by project, key, name and version,
// up to a budget of segment bytes. A reader asks for the versions its store
// lists, so a segment read on a transaction that was rolled back is never
// taken for the one stored under its name since. Past the budget the segments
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
	key  string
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

// Segments returns the segments of a project that versions names, as r lists
// them (ContextObjectVersions), decoded under key and in byte order of their
// names. The segments the cache does not hold are read through r: in
// one query when r streams objects (ContextObjectStreamer), each decoded as it
// arrives, and one at a time otherwise.
//
// The read is traced as one span: how many segments were asked for, how many
// the cache held, and of those it read, their bytes and the time spent
// decoding them.
func (c *SegmentCache) Segments(ctx context.Context, r SegmentReader, projectID string, key workspace.ProjectKey, versions map[string]ObjectVersion) (_ []*LogSegment, err error) {
	ctx, span := coreobserve.Start(ctx, "db.query", "context log: fetch segments")
	defer func() { span.End(err) }()
	names := slices.Sorted(maps.Keys(versions))
	out := make([]*LogSegment, len(names))
	waits := map[int]*segmentRead{}
	claimed := map[string]*segmentRead{}
	var missing []string
	c.mu.Lock()
	for i, name := range names {
		ck := segmentKey(projectID, key, name, versions[name])
		if el, ok := c.entries[ck]; ok {
			c.lru.MoveToFront(el)
			out[i] = el.Value.(*cachedLogSegment).seg
			continue
		}
		if read, ok := c.inflight[ck]; ok {
			waits[i] = read
			continue
		}
		read := &segmentRead{key: ck, done: make(chan struct{})}
		c.inflight[ck] = read
		claimed[name] = read
		waits[i] = read
		missing = append(missing, name)
	}
	c.mu.Unlock()

	span.SetAttr("segments", strconv.Itoa(len(names)))
	span.SetAttr("cached", strconv.Itoa(len(names)-len(waits)))
	span.SetAttr("read", strconv.Itoa(len(missing)))
	if len(missing) > 0 {
		st := c.read(ctx, r, projectID, key, missing, claimed)
		span.SetAttr("bytes", strconv.FormatInt(st.bytes, 10))
		span.SetAttr("decode_ms", strconv.FormatInt(st.decode.Milliseconds(), 10))
	}
	for i, read := range waits {
		select {
		case <-read.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if read.err != nil {
			return nil, read.err
		}
		out[i] = read.seg
	}
	return out, nil
}

// segmentKey is where the cache holds one version of a segment.
func segmentKey(projectID string, key workspace.ProjectKey, name string, v ObjectVersion) string {
	return partjoin.NUL(projectID, string(key), name, v.SHA256, strconv.FormatInt(v.PushedAt, 10))
}

// readStats is what one read of segments cost: the bytes read and the time
// spent decoding them.
type readStats struct {
	bytes  int64
	decode time.Duration
}

// decodeObject decodes a segment object under key, counting it in st.
func (st *readStats) decodeObject(obj *ContextObject, key workspace.ProjectKey) (*LogSegment, error) {
	t0 := time.Now()
	seg, err := decodeObject(obj, key)
	st.decode += time.Since(t0)
	st.bytes += int64(len(obj.Data))
	return seg, err
}

// read reads the segments this caller claimed, keeps each, and settles every
// claim: with the segment, or with the error that stopped the read.
func (c *SegmentCache) read(ctx context.Context, r SegmentReader, projectID string, key workspace.ProjectKey, names []string, claimed map[string]*segmentRead) (st readStats) {
	settle := func(name string, seg *LogSegment, err error) {
		read := claimed[name]
		if read == nil {
			return
		}
		delete(claimed, name)
		read.seg, read.err = seg, err
		c.mu.Lock()
		delete(c.inflight, read.key)
		var evicted []string
		// Only the version that was asked for is kept under its key.
		if err == nil && segmentKey(projectID, key, name, seg.ObjectVersion) == read.key {
			evicted = c.keep(read.key, projectID, seg)
		}
		hooks := slices.Clone(c.onEvict)
		c.mu.Unlock()
		close(read.done)
		c.notify(hooks, evicted)
	}
	var err error
	if streamer, ok := r.(ContextObjectStreamer); ok && len(names) > 1 {
		err = streamer.StreamContextObjects(ctx, projectID, names, func(obj *ContextObject) error {
			seg, err := st.decodeObject(obj, key)
			if err != nil {
				return err
			}
			settle(obj.Name, seg, nil)
			return nil
		})
		if err == nil {
			// A name the store does not hold reads as it does one at a time.
			for _, name := range names {
				if claimed[name] != nil {
					settle(name, nil, fmt.Errorf("%w: %s", ErrNoContextObject, name))
				}
			}
		}
	} else {
		for _, name := range names {
			var obj *ContextObject
			if obj, err = r.GetContextObject(ctx, projectID, name); err != nil {
				break
			}
			seg, derr := st.decodeObject(obj, key)
			if derr != nil {
				err = derr
				break
			}
			settle(name, seg, nil)
		}
	}
	for _, name := range names {
		if claimed[name] != nil {
			settle(name, nil, err)
		}
	}
	return st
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

// decodeObject decodes a segment object under key.
func decodeObject(obj *ContextObject, key workspace.ProjectKey) (*LogSegment, error) {
	ops, err := workspace.DecodeSegment(obj.Data, key)
	if err != nil {
		return nil, fmt.Errorf("context log: segment %s: %w", obj.Name, err)
	}
	return &LogSegment{
		Name: obj.Name, Ops: ops, PushedBy: obj.PushedBy,
		ObjectVersion: obj.Version(), size: int64(len(obj.Data)),
	}, nil
}
