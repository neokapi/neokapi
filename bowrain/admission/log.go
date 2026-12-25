package admission

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/projector"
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
	if e.PushedBy != platstore.ServerPusher() || e.Writer != Writer || !platstore.SystemOp(e.Op) {
		return false
	}
	if e.Op.Kind == workspace.OpGateVerdict {
		alone, _ := workspace.VerdictAlone(e.Op)
		return len(workspace.VerdictDemotes(e.Op)) > 0 || len(workspace.VerdictReinstates(e.Op)) > 0 || len(alone) > 0
	}
	return true
}

// ScanWork reads, for each concept in ids, whether the log shows a write
// touching it (touched: a put or a removal) and whether the context scan alone
// wrote it (scan: a system write put it, and no other write put or removed
// it). A concept a person wrote, or one carrying the scan's proposer property
// in a write that is not a system write, is touched and is not the scan's.
func ScanWork(ctx context.Context, r projector.LogReader, entries []Entry, ids map[string]bool) (scan, touched map[string]bool, err error) {
	bySystem, byOther := map[string]bool{}, map[string]bool{}
	touched = map[string]bool{}
	for _, e := range entries {
		if e.Op.Kind != projector.KindTerms {
			continue
		}
		change, err := projector.TermsChangeOf(ctx, r, e.Op)
		if err != nil {
			return nil, nil, fmt.Errorf("admission: read terms write %s: %w", e.Op.ID, err)
		}
		system := SystemWrite(e)
		for _, c := range change.PutConcepts {
			if !ids[c.ID] {
				continue
			}
			touched[c.ID] = true
			if system {
				bySystem[c.ID] = true
			} else {
				byOther[c.ID] = true
			}
		}
		for _, id := range change.DeleteConcepts {
			if ids[id] {
				touched[id], byOther[id] = true, true
			}
		}
	}
	scan = map[string]bool{}
	for id := range bySystem {
		scan[id] = !byOther[id]
	}
	return scan, touched, nil
}

// ScanWrote reports whether the context scan alone wrote a concept in a
// project's log (ScanWork). A concept no write touched is not the scan's.
func ScanWrote(ctx context.Context, r ObjectReader, projectID string, key workspace.ProjectKey, conceptID string) (bool, error) {
	entries, err := ReadProjectLog(ctx, r, projectID, key)
	if err != nil {
		return false, err
	}
	scan, _, err := ScanWork(ctx, ObjectBlobs{R: r, ProjectID: projectID}, entries, map[string]bool{conceptID: true})
	if err != nil {
		return false, err
	}
	return scan[conceptID], nil
}

// ObjectBlobs reads the blobs a project's operations name from its context
// objects (projector.LogReader). It selects nothing.
type ObjectBlobs struct {
	R         ObjectReader
	ProjectID string
}

// Select implements projector.LogReader.
func (ObjectBlobs) Select(context.Context, workspace.OpQuery) ([]workspace.Op, error) {
	return nil, nil
}

// Blob implements projector.LogReader.
func (b ObjectBlobs) Blob(ctx context.Context, digest string) ([]byte, error) {
	obj, err := b.R.GetContextObject(ctx, b.ProjectID, workspace.BlobObjectName(digest))
	if errors.Is(err, platstore.ErrNoContextObject) {
		return nil, fmt.Errorf("%w: %s", workspace.ErrNoBlob, digest)
	}
	if err != nil {
		return nil, err
	}
	return obj.Data, nil
}

// ObjectReader reads a project's context objects.
type ObjectReader interface {
	ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error)
	ContextObjectVersions(ctx context.Context, projectID, dir string) (map[string]platstore.ObjectVersion, error)
	GetContextObject(ctx context.Context, projectID, name string) (*platstore.ContextObject, error)
}

// ReadProjectLog reads a project's log: each operation once, as the copy the
// server accepted first, attributed to the segment that copy came from, and
// numbered in the order the server accepted operations (segments by the
// instant each was stored, then by name, then by position).
func ReadProjectLog(ctx context.Context, r ObjectReader, projectID string, key workspace.ProjectKey) ([]Entry, error) {
	versions, err := r.ContextObjectVersions(ctx, projectID, workspace.RemoteLogDir)
	if err != nil {
		return nil, err
	}
	return logOf(ctx, r, projectID, key, versions)
}

// logOf reads a project's log from the segments that versions names
// (ReadProjectLog).
func logOf(ctx context.Context, r ObjectReader, projectID string, key workspace.ProjectKey, versions map[string]platstore.ObjectVersion) ([]Entry, error) {
	// The segments are decoded once for every reader of the log
	// (platstore.LogSegments).
	segs, err := platstore.LogSegments.Segments(ctx, r, projectID, key, versions)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(segs, func(a, b *platstore.LogSegment) int {
		if a.PushedAt != b.PushedAt {
			if a.PushedAt < b.PushedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	seen := map[string]bool{}
	var out []Entry
	for _, s := range segs {
		writer := workspace.SegmentWriter(s.Name)
		for _, op := range s.Ops {
			if seen[op.ID] {
				continue
			}
			seen[op.ID] = true
			out = append(out, Entry{Op: op, Segment: s.Name, Writer: writer, PushedBy: s.PushedBy, AcceptedAt: s.PushedAt, Accepted: int64(len(out) + 1)})
		}
	}
	return out, nil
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
	return judgedBy(ctx, r, projectID, names)
}

// judgedBy reads what the named judgement objects of a project admitted
// (ReadJudged).
func judgedBy(ctx context.Context, r ObjectReader, projectID string, names []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, name := range names {
		ck := partjoin.NUL(projectID, name)
		ids, ok := judgementCache.Load(ck)
		if !ok {
			obj, err := r.GetContextObject(ctx, projectID, name)
			if err != nil {
				return nil, err
			}
			judged, err := workspace.DecodeJudgement(obj.Data)
			if obj.PushedBy != platstore.ServerPusher() || err != nil {
				judged = nil
			}
			judgementCache.Store(ck, judged)
			ids = judged
		}
		for _, id := range ids.([]string) {
			out[id] = true
		}
	}
	return out, nil
}

// JudgementObject is the judgement object naming ids: the admitted marker of
// each governed operation it names, which a checkout pulling the project
// reads (workspace.RemoteJudgedDir).
func JudgementObject(ids []string) (platstore.ContextObject, error) {
	data, err := workspace.EncodeJudgement(ids)
	if err != nil {
		return platstore.ContextObject{}, err
	}
	return platstore.ContextObject{Name: workspace.JudgementName(Writer, workspace.NewOpID(time.Now().UTC(), "")), Data: data}, nil
}

// ApprovalSegment is the segment of the verdict that puts in force the
// operations reinstated names, as approvedBy approved them after review.
func ApprovalSegment(key workspace.ProjectKey, latest string, reinstated []string, approvedBy string) (platstore.ContextObject, error) {
	now := time.Now().UTC()
	op, err := workspace.GateApproval(key, now, reinstated, approvedBy)
	if err != nil {
		return platstore.ContextObject{}, err
	}
	return verdictObject(op, now, latest)
}

func verdictObject(op workspace.Op, now time.Time, latest string) (platstore.ContextObject, error) {
	op.ID = workspace.NewOpID(now, latest)
	data, err := workspace.EncodeSegment([]workspace.Op{op})
	if err != nil {
		return platstore.ContextObject{}, err
	}
	return platstore.ContextObject{Name: workspace.SegmentName(Writer, op.ID), Data: data}, nil
}

// VerdictSegment is the server's segment holding one verdict that demotes
// demoted and reinstates reinstated, named after latest, the newest
// operation the log holds.
func VerdictSegment(key workspace.ProjectKey, latest string, demoted, reinstated []string, by string) (platstore.ContextObject, error) {
	return VerdictOf(key, latest, workspace.Verdict{Demoted: demoted, Reinstated: reinstated, By: by})
}

// VerdictOf is the server's segment holding the verdict v, named after latest,
// the newest operation the log holds.
func VerdictOf(key workspace.ProjectKey, latest string, v workspace.Verdict) (platstore.ContextObject, error) {
	now := time.Now().UTC()
	op, err := workspace.GateVerdictOn(key, now, v)
	if err != nil {
		return platstore.ContextObject{}, err
	}
	return verdictObject(op, now, latest)
}
