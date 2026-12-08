package admission

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/workspace"
)

// Writer is the writer id the server's segments are named under
// (workspace.SegmentName).
const Writer = platstore.ServerWriter

// Entry is one operation of a project's log with where the server accepted
// it: the segment it was read from, the writer that segment is named under,
// the principal who stored it, and its place in the order the server
// accepted operations in.
type Entry struct {
	Op       workspace.Op
	Segment  string
	Writer   string
	PushedBy platstore.Pusher
	// AcceptedAt is when the server stored the segment, in nanoseconds, and
	// Accepted the operation's place in the project's accepted order.
	AcceptedAt int64
	Accepted   int64
}

// SystemWrite reports an operation of the closed set of writes the server
// makes on its own account (platstore.SystemOpKind): in the server's own
// segment, carrying the server's mark (platstore.ServerPusher), and of a
// system kind. A verdict counts only when it names an operation it judged.
// The segment's name and the mark grant nothing beyond that set: a store
// refuses the mark on any other operation, and a reader judges any other
// operation by its judgement alone.
func SystemWrite(e Entry) bool {
	if e.PushedBy != platstore.ServerPusher() || e.Writer != Writer || !platstore.SystemOpKind(e.Op.Kind) {
		return false
	}
	if e.Op.Kind == workspace.OpGateVerdict {
		return len(workspace.VerdictDemotes(e.Op)) > 0 || len(workspace.VerdictReinstates(e.Op)) > 0
	}
	return true
}

// ObjectReader reads a project's context objects.
type ObjectReader interface {
	ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error)
	GetContextObject(ctx context.Context, projectID, name string) (*platstore.ContextObject, error)
}

// segmentCache holds decoded segments by project, key and name. A segment is
// never replaced, so a name read once is never read again.
var segmentCache sync.Map

type cachedSegment struct {
	ops      []workspace.Op
	pushedBy platstore.Pusher
	pushedAt int64
}

// ReadProjectLog reads a project's log: each operation once, as the copy the
// server accepted first, attributed to the segment that copy came from, and
// numbered in the order the server accepted operations (segments by the
// instant each was stored, then by name, then by position).
func ReadProjectLog(ctx context.Context, r ObjectReader, projectID string, key workspace.ProjectKey) ([]Entry, error) {
	names, err := r.ListContextObjects(ctx, projectID, workspace.RemoteLogDir)
	if err != nil {
		return nil, err
	}
	type seg struct {
		name string
		cachedSegment
	}
	segs := make([]seg, 0, len(names))
	for _, name := range names {
		ck := partjoin.NUL(projectID, string(key), name)
		if v, ok := segmentCache.Load(ck); ok {
			segs = append(segs, seg{name, v.(cachedSegment)})
			continue
		}
		obj, err := r.GetContextObject(ctx, projectID, name)
		if err != nil {
			return nil, err
		}
		ops, err := workspace.DecodeSegment(obj.Data, key)
		if err != nil {
			return nil, fmt.Errorf("admission: segment %s: %w", name, err)
		}
		c := cachedSegment{ops: ops, pushedBy: obj.PushedBy, pushedAt: obj.PushedAt.UnixNano()}
		segmentCache.Store(ck, c)
		segs = append(segs, seg{name, c})
	}
	slices.SortFunc(segs, func(a, b seg) int {
		if a.pushedAt != b.pushedAt {
			if a.pushedAt < b.pushedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.name, b.name)
	})
	seen := map[string]bool{}
	var out []Entry
	for _, s := range segs {
		writer := workspace.SegmentWriter(s.name)
		for _, op := range s.ops {
			if seen[op.ID] {
				continue
			}
			seen[op.ID] = true
			out = append(out, Entry{Op: op, Segment: s.name, Writer: writer, PushedBy: s.pushedBy, AcceptedAt: s.pushedAt, Accepted: int64(len(out) + 1)})
		}
	}
	return out, nil
}

// judgementPayload is a judgement object: the governed operations it admits.
type judgementPayload struct {
	Judged []string `json:"judged"`
}

// judgementCache holds decoded judgements by project and name. A judgement is
// never replaced.
var judgementCache sync.Map

// ReadJudged reads the governed operations of a project that admission
// admitted: the union of its judgement objects. A judgement counts only as
// the server wrote it, marked as the server's own.
func ReadJudged(ctx context.Context, r ObjectReader, projectID string) (map[string]bool, error) {
	names, err := r.ListContextObjects(ctx, projectID, bstore.JudgedDir)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, name := range names {
		ck := partjoin.NUL(projectID, name)
		ids, ok := judgementCache.Load(ck)
		if !ok {
			obj, err := r.GetContextObject(ctx, projectID, name)
			if err != nil {
				return nil, err
			}
			var body judgementPayload
			if obj.PushedBy != platstore.ServerPusher() || json.Unmarshal(obj.Data, &body) != nil {
				body.Judged = nil
			}
			judgementCache.Store(ck, body.Judged)
			ids = body.Judged
		}
		for _, id := range ids.([]string) {
			out[id] = true
		}
	}
	return out, nil
}

// JudgementObject is the judgement object naming ids: the admitted marker of
// each governed operation it names.
func JudgementObject(ids []string) (platstore.ContextObject, error) {
	judged := slices.Clone(ids)
	slices.Sort(judged)
	data, err := json.Marshal(judgementPayload{Judged: slices.Compact(judged)})
	if err != nil {
		return platstore.ContextObject{}, err
	}
	return platstore.ContextObject{Name: bstore.JudgementObjectName(workspace.NewOpID(time.Now().UTC(), "")), Data: data}, nil
}

// VerdictSegment is the server's segment holding one verdict that demotes
// demoted and reinstates reinstated, named after latest, the newest
// operation the log holds.
func VerdictSegment(key workspace.ProjectKey, latest string, demoted, reinstated []string, by string) (platstore.ContextObject, error) {
	now := time.Now().UTC()
	op, err := workspace.GateVerdictBy(key, now, demoted, reinstated, by)
	if err != nil {
		return platstore.ContextObject{}, err
	}
	op.ID = workspace.NewOpID(now, latest)
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	if err != nil {
		return platstore.ContextObject{}, err
	}
	return platstore.ContextObject{Name: workspace.SegmentName(Writer, op.ID), Data: data}, nil
}
