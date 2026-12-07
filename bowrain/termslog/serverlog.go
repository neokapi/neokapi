package termslog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// The server's log, read through the review gate. Every reader of a project's
// log on the server reads it through ReadProjectLog and Gate.Admit: the terms
// read model, the governing context it resolves, the decision context, impact
// and navigation. A store write its pusher could not make is applied nowhere.
// It is a suggestion, listed beside the log, or nothing.

// Entry is one operation of a project's log with where the server accepted
// it: the segment it was read from, the writer that segment is named under,
// the member who pushed it, and its place in the order the server accepted
// operations in.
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
			return nil, fmt.Errorf("termslog: segment %s: %w", name, err)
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
		writer := segmentWriter(s.name)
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

// segmentWriter is the writer id a segment is named under.
func segmentWriter(name string) string {
	rest := strings.TrimPrefix(name, workspace.RemoteLogDir)
	rest = strings.TrimPrefix(rest, "/")
	writer, _, _ := strings.Cut(rest, "/")
	return writer
}

// Gate is the review gate over a project's log: the one policy function
// applied to each store write's attributed actor, with that member's
// permission where the write lands.
type Gate struct {
	// Project resolves a member's permissions on a project.
	Project Permissions
	// Workspace resolves a member's permissions on the workspace, which a
	// widening needs, since it lands in every project.
	Workspace func(ctx context.Context, userID string) (platauth.Permission, error)
	// Unguarded is the gate of a server with no members to resolve
	// permissions for (no auth store): the route that accepted a write is all
	// the authority there is, so a person's write is admitted. A tool's
	// write, and one with no pusher outside the server's own segment, are
	// still refused.
	Unguarded bool
}

// gated reports whether an operation kind writes a store the gate governs.
func gated(kind string) bool {
	return kind == projector.KindTerms || kind == projector.KindVoice || kind == projector.KindRules
}

// Admit splits a project's log into the operations that take effect and the
// suggestions: store writes the gate refused that no admitted keep or drop
// has resolved. A governed context operation the gate refused (a keep, a
// drop, an edit by someone who may not make it) is left out of what takes
// effect, as is a verdict read from anywhere but the server's own segment.
// Operations that write no governed store pass as they are.
//
// The gate judges an operation once, when the server accepts it, and records
// that it did (a judgement, ReadJudged) and what it refused (a verdict):
// RecordVerdicts. Admit reads those records and resolves no permission, so a
// later change of a member's role never changes what an operation accepted
// earlier did. It fails closed: a governed operation takes effect only once a
// judgement names it and no verdict does, and one no judgement names yet
// (accepted before judgements were recorded, until BackfillJudgements judges
// it) stands as a suggestion. An operation the server wrote itself, in its
// own segment with no pusher, takes effect; one with no pusher in any other
// segment takes effect nowhere.
func (g *Gate) Admit(entries []Entry, judged map[string]bool) (admitted []Entry, suggestions []workspace.Op) {
	var verdicts []workspace.Op
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict && trustedVerdict(e) {
			verdicts = append(verdicts, e.Op)
		}
	}
	demoted := workspace.Demoted(verdicts)
	pending := map[string]workspace.Op{}
	var order []string
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict {
			if trustedVerdict(e) {
				admitted = append(admitted, e)
			}
			continue
		}
		refused := demoted[e.Op.ID] || unattributed(e) || (needsJudgement(e) && !judged[e.Op.ID])
		if !gated(e.Op.Kind) {
			if !refused {
				admitted = append(admitted, e)
			}
			continue
		}
		if refused {
			pending[e.Op.ID] = e.Op
			order = append(order, e.Op.ID)
			continue
		}
		admitted = append(admitted, e)
		if cause, ok := resolves(e.Op); ok {
			delete(pending, cause)
		}
	}
	for _, id := range order {
		if op, ok := pending[id]; ok {
			suggestions = append(suggestions, op)
		}
	}
	return admitted, suggestions
}

// unattributed reports a governed operation (a store write or a governed
// context operation) with no pusher, read from a segment the server did not
// write: it takes effect nowhere.
func unattributed(e Entry) bool {
	return e.PushedBy == (platstore.Pusher{}) && e.Writer != Writer && Governed(e.Op)
}

// admits decides one store write. An operation with no pusher takes effect
// only from a segment the server wrote itself; any other is refused.
func (g *Gate) admits(e Entry, perm, wsPerm permissionFunc) (bool, error) {
	if e.PushedBy == (platstore.Pusher{}) {
		return e.Writer == Writer, nil
	}
	actor := contextop.Actor{Kind: contextop.ActorPerson, Name: e.PushedBy.UserID}
	if e.PushedBy.Tool != "" {
		actor = contextop.Actor{Kind: contextop.ActorTool, Name: e.PushedBy.Tool, OnBehalfOf: e.PushedBy.UserID}
	}
	kind := contextop.KindEdit
	if e.Op.Kind == projector.KindRules {
		kind = contextop.KindWiden
	}
	if contextop.PersonDecides(contextop.Transition{Actor: actor, Kind: kind, Widening: kind == contextop.KindWiden}) != nil {
		return false, nil
	}
	if e.PushedBy.UserID == "" {
		return false, nil
	}
	switch e.Op.Kind {
	case projector.KindRules:
		// A widening lands in every project of the workspace.
		p, err := wsPerm(e.PushedBy.UserID)
		return p.Has(platauth.PermManageTerms), err
	case projector.KindVoice:
		p, err := perm(e.PushedBy.UserID)
		return p.Has(platauth.PermManageVoice), err
	default:
		p, err := perm(e.PushedBy.UserID)
		return p.Has(platauth.PermManageTerms), err
	}
}

// resolves names the suggestion an operation keeps or drops.
func resolves(op workspace.Op) (string, bool) {
	var body struct {
		Origin projector.Origin `json:"origin"`
	}
	if json.Unmarshal(op.Payload, &body) != nil {
		return "", false
	}
	if body.Origin.By != projector.OriginKeep && body.Origin.By != projector.OriginDrop {
		return "", false
	}
	return body.Origin.Cause, body.Origin.Cause != ""
}

// GatedReader is a project's log as the gate admitted it, for every fold the
// server runs over it: a store write the gate refused is not in it.
func GatedReader(r ObjectReader, projectID string, admitted []Entry) projector.LogReader {
	ops := make([]workspace.Op, 0, len(admitted))
	for _, e := range admitted {
		ops = append(ops, e.Op)
	}
	workspace.SortOps(ops)
	for i := range ops {
		ops[i].Seq = int64(i + 1)
	}
	return &gatedLog{ops: ops, r: r, project: projectID}
}

type gatedLog struct {
	ops     []workspace.Op
	r       ObjectReader
	project string
}

func (m *gatedLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	var out []workspace.Op
	for _, op := range m.ops {
		if op.Seq <= q.After ||
			(q.KindPrefix != "" && !strings.HasPrefix(op.Kind, q.KindPrefix)) ||
			(q.Project != "" && op.Project != q.Project) ||
			(q.Subject != "" && op.Subject != q.Subject) {
			continue
		}
		out = append(out, op)
		if q.Limit > 0 && len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

func (m *gatedLog) Blob(ctx context.Context, digest string) ([]byte, error) {
	obj, err := m.r.GetContextObject(ctx, m.project, workspace.BlobObjectName(digest))
	if errors.Is(err, platstore.ErrNoContextObject) {
		return nil, fmt.Errorf("%w: %s", workspace.ErrNoBlob, digest)
	}
	if err != nil {
		return nil, err
	}
	return obj.Data, nil
}
