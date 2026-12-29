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
	// undecodable reports that err is about the bytes of the segment, so every
	// reader gets it. Any other error is of this one read, such as a cancelled
	// request or a failed transaction.
	undecodable bool
}

// segmentWait is a segment a caller waits for, and whether the caller reads it.
type segmentWait struct {
	*segmentRead
	own bool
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
// A segment that another caller is reading is waited for. When that read fails
// for a reason other than the bytes of the segment, such as a cancelled request
// or a failed transaction, the segment is read through r instead.
//
// The read is traced as one span: how many segments were asked for, how many
// the cache held, and of those it read, their bytes and the time spent
// decoding them.
func (c *SegmentCache) Segments(ctx context.Context, r SegmentReader, projectID string, key workspace.ProjectKey, versions map[string]ObjectVersion) (_ []*LogSegment, err error) {
	ctx, span := coreobserve.Start(ctx, "db.query", "context log: fetch segments")
	defer func() { span.End(err) }()
	names := slices.Sorted(maps.Keys(versions))
	segs := make(map[string]*LogSegment, len(names))
	var st readStats
	cached, read := 0, 0
	defer func() {
		span.SetAttr("segments", strconv.Itoa(len(names)))
		span.SetAttr("cached", strconv.Itoa(cached))
		span.SetAttr("read", strconv.Itoa(read))
		if read > 0 {
			span.SetAttr("bytes", strconv.FormatInt(st.bytes, 10))
			span.SetAttr("decode_ms", strconv.FormatInt(st.decode.Milliseconds(), 10))
		}
	}()
	for left := names; len(left) > 0; {
		waits, missing := c.claim(projectID, key, left, versions, segs)
		cached += len(left) - len(waits)
		read += len(missing)
		if len(missing) > 0 {
			c.read(ctx, r, projectID, key, missing, waits, &st)
		}
		var again []string
		for _, name := range left {
			wait, ok := waits[name]
			if !ok {
				continue
			}
			select {
			case <-wait.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			switch {
			case wait.err == nil:
				segs[name] = wait.seg
			case wait.own || wait.undecodable:
				return nil, wait.err
			default:
				again = append(again, name)
			}
		}
		left = again
	}
	out := make([]*LogSegment, len(names))
	for i, name := range names {
		out[i] = segs[name]
	}
	return out, nil
}

// claim puts the segments of names that the cache holds in segs, and returns a
// wait for each of the others. missing lists those that nobody is reading: the
// caller owns their waits and must read them.
func (c *SegmentCache) claim(projectID string, key workspace.ProjectKey, names []string, versions map[string]ObjectVersion, segs map[string]*LogSegment) (waits map[string]segmentWait, missing []string) {
	waits = map[string]segmentWait{}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, name := range names {
		ck := segmentKey(projectID, key, name, versions[name])
		if el, ok := c.entries[ck]; ok {
			c.lru.MoveToFront(el)
			segs[name] = el.Value.(*cachedLogSegment).seg
			continue
		}
		if read, ok := c.inflight[ck]; ok {
			waits[name] = segmentWait{segmentRead: read}
			continue
		}
		read := &segmentRead{key: ck, done: make(chan struct{})}
		c.inflight[ck] = read
		waits[name] = segmentWait{segmentRead: read, own: true}
		missing = append(missing, name)
	}
	return waits, missing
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

// read reads the segments names, which this caller claimed, keeps each, and
// settles every claim: with the segment, or with the error that stopped the read.
func (c *SegmentCache) read(ctx context.Context, r SegmentReader, projectID string, key workspace.ProjectKey, names []string, waits map[string]segmentWait, st *readStats) {
	open := make(map[string]*segmentRead, len(names))
	for _, name := range names {
		open[name] = waits[name].segmentRead
	}
	settle := func(name string, seg *LogSegment, err error, undecodable bool) {
		read := open[name]
		if read == nil {
			return
		}
		delete(open, name)
		read.seg, read.err, read.undecodable = seg, err, undecodable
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
	take := func(obj *ContextObject) error {
		seg, err := st.decodeObject(obj, key)
		settle(obj.Name, seg, err, err != nil)
		return err
	}
	var err error
	if streamer, ok := r.(ContextObjectStreamer); ok && len(names) > 1 {
		err = streamer.StreamContextObjects(ctx, projectID, names, take)
		if err == nil {
			// A name the store does not hold reads as it does one at a time.
			for _, name := range names {
				settle(name, nil, fmt.Errorf("%w: %s", ErrNoContextObject, name), false)
			}
		}
	} else {
		for _, name := range names {
			var obj *ContextObject
			if obj, err = r.GetContextObject(ctx, projectID, name); err != nil {
				break
			}
			if err = take(obj); err != nil {
				break
			}
		}
	}
	for _, name := range names {
		settle(name, nil, err, false)
	}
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
