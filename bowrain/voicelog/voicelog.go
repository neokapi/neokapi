// Package voicelog keeps a workspace's voice profiles as a read model of the
// operation logs of its projects.
//
// A checkout's voice store is a projection of the project's log: every write
// is a voice.write operation first (core/projector). The server keeps one set
// of voice profiles per workspace, shared by its projects, keyed by the name
// slug a checkout keys them by. Every server write of a profile goes through
// voicewrite.Apply, which records the voice.write in the log of each bound
// project of the workspace. Once every project of the workspace is bound, Log
// folds those logs through the review gate (termslog.ReadGated) and brings the
// rows to the union (PostgresVoiceStore.Replace), the one writer of the voice
// profile tables.
//
// A profile is workspace-wide: its row is the newest version, in the order
// the server accepted the writes, whose author may manage voice in every bound
// project. A newer version by someone who may not stays a suggestion.
package voicelog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termslog"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/partjoin"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Log folds the voice writes in the logs of one workspace's projects.
type Log struct {
	// WorkspaceID is the id of the workspace whose voice profiles these are.
	WorkspaceID string
	// Content is the content store whose database holds the projects and
	// their logs.
	Content *bstore.PostgresStore
	// Gate is the review gate the logs are read through.
	Gate *termslog.Gate
	// GateOn, when set, is the review gate with its permission reads on q,
	// the transaction a fold runs on. A writer holding the workspace's voice
	// lock then needs no second connection, which writers waiting on the
	// lock could have taken from the pool.
	GateOn func(q storage.Runner) *termslog.Gate
}

// gate is the review gate a fold on q reads the logs through.
func (l *Log) gate(q storage.Runner) *termslog.Gate {
	if l.GateOn != nil {
		return l.GateOn(q)
	}
	return l.Gate
}

// Projected reports whether the workspace's voice rows are what its projects'
// logs fold to: every project of the workspace is bound, and there is one. A
// project no push has bound holds no log, so a profile written while it is
// unbound has nowhere to live but the rows; until each is bound, writes go to
// the rows directly and are recorded in the logs they reach.
func (l *Log) Projected(ctx context.Context, q storage.Runner) (bool, error) {
	projects, err := l.Content.LedgerReadsOn(q).WorkspaceProjects(ctx, l.WorkspaceID)
	if err != nil || len(projects) == 0 {
		return false, err
	}
	for _, p := range projects {
		if p.Key == "" {
			return false, nil
		}
	}
	return true, nil
}

// Folded is the workspace's voice profiles as its projects' logs fold them,
// with the voice writes each project's log holds as suggestions.
type Folded struct {
	Profiles []platvoice.ProjectedProfile
	// Suggestions are the voice writes the review gate refused that nothing
	// has kept or dropped, by project id, and SuggestedBy names who made each.
	Suggestions map[string][]workspace.Op
	SuggestedBy map[string]platstore.Pusher
}

// candidate is one project's last word on a profile: the revision it holds,
// or the operation that removed it.
type candidate struct {
	project string
	entry   termslog.Entry
	history []projector.VoiceRevision
	removed bool
	// by names who wrote each revision of history, by operation id.
	by map[string]termslog.Entry
}

// Fold folds the logs of the workspace's bound projects through the review
// gate into its voice profiles.
func (l *Log) Fold(ctx context.Context, q storage.Runner) (*Folded, error) {
	projects, err := l.Content.LedgerReadsOn(q).WorkspaceProjects(ctx, l.WorkspaceID)
	if err != nil {
		return nil, err
	}
	out := &Folded{Suggestions: map[string][]workspace.Op{}, SuggestedBy: map[string]platstore.Pusher{}}
	g := l.gate(q)
	candidates := map[string][]candidate{}
	var bound []string
	for _, p := range projects {
		if p.Key == "" {
			continue
		}
		bound = append(bound, p.ID)
		key := workspace.ProjectKey(p.Key)
		rd, err := termslog.ReadGated(ctx, l.Content.LedgerReadsOn(q), g, p.ID, key)
		if err != nil {
			return nil, err
		}
		fold, err := projector.FoldVoice(ctx, rd.Reader, key, time.Time{})
		if err != nil {
			return nil, err
		}
		byOp := map[string]termslog.Entry{}
		for _, e := range rd.Admitted {
			byOp[e.Op.ID] = e
		}
		for id, history := range fold.History {
			last := history[len(history)-1]
			candidates[id] = append(candidates[id], candidate{project: p.ID, entry: byOp[last.Op], history: history, by: byOp})
		}
		for id, op := range fold.Removed {
			candidates[id] = append(candidates[id], candidate{project: p.ID, entry: byOp[op], removed: true})
		}
		for _, sg := range rd.Suggestions {
			if sg.Kind == projector.KindVoice {
				out.Suggestions[p.ID] = append(out.Suggestions[p.ID], sg)
				out.SuggestedBy[sg.ID] = rd.SuggestedBy[sg.ID]
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(candidates)) {
		cs := candidates[id]
		slices.SortFunc(cs, newer)
		win := -1
		for i, c := range cs {
			if mayManageVoiceIn(ctx, g, c.entry, bound) {
				win = i
				break
			}
		}
		if win < 0 {
			continue
		}
		for _, c := range cs[:win] {
			if c.entry.Op.ID != cs[win].entry.Op.ID {
				out.Suggestions[c.project] = append(out.Suggestions[c.project], c.entry.Op)
				out.SuggestedBy[c.entry.Op.ID] = c.entry.PushedBy
			}
		}
		w := cs[win]
		if w.removed {
			continue
		}
		out.Profiles = append(out.Profiles, l.projected(w))
	}
	return out, nil
}

// projected is the row a winning candidate writes: its last revision, with
// the times and authors the log records, and its earlier revisions.
func (l *Log) projected(c candidate) platvoice.ProjectedProfile {
	stamp := func(r projector.VoiceRevision) *coreprofile.VoiceProfile {
		p := *r.Profile
		p.Scope = l.WorkspaceID
		p.UpdatedAt = r.At
		p.UpdatedBy = c.by[r.Op].PushedBy.UserID
		return &p
	}
	first := c.history[0]
	last := c.history[len(c.history)-1]
	prof := stamp(last)
	prof.CreatedAt = first.At
	prof.CreatedBy = c.by[first.Op].PushedBy.UserID
	var earlier []*coreprofile.VoiceProfile
	for _, r := range c.history[:len(c.history)-1] {
		v := stamp(r)
		v.CreatedAt, v.CreatedBy = prof.CreatedAt, prof.CreatedBy
		earlier = append(earlier, v)
	}
	sum := sha256.Sum256([]byte(partjoin.NUL(last.Op, strconv.Itoa(prof.Version))))
	return platvoice.ProjectedProfile{Profile: prof, History: earlier, Revision: hex.EncodeToString(sum[:12])}
}

// newer orders candidates by the server's accepted sequence, newest first.
func newer(a, b candidate) int {
	if a.entry.AcceptedAt != b.entry.AcceptedAt {
		if a.entry.AcceptedAt > b.entry.AcceptedAt {
			return -1
		}
		return 1
	}
	if a.entry.Accepted != b.entry.Accepted {
		if a.entry.Accepted > b.entry.Accepted {
			return -1
		}
		return 1
	}
	return strings.Compare(b.project, a.project)
}

// mayManageVoiceIn reports whether the author of an operation may manage
// voice in every bound project, since a profile applies across the workspace.
// An operation with no pusher takes effect only from the server's own
// segment.
func mayManageVoiceIn(ctx context.Context, g *termslog.Gate, e termslog.Entry, bound []string) bool {
	if e.PushedBy == (platstore.Pusher{}) {
		return e.Writer == termslog.Writer
	}
	if e.PushedBy.Tool != "" || e.PushedBy.UserID == "" || g == nil || g.Project == nil {
		return false
	}
	for _, p := range bound {
		perms, err := g.Project(ctx, p, e.PushedBy.UserID)
		if err != nil || !perms.Has(platauth.PermManageVoice) {
			return false
		}
	}
	return true
}

// Materialize brings the workspace's voice rows to what its projects' logs
// fold to, on the transaction store is bound to, after seeding what the rows
// hold and no log does (Seed). The caller holds the workspace's voice lock.
func (l *Log) Materialize(ctx context.Context, store *platvoice.PostgresVoiceStore) error {
	if err := l.Seed(ctx, store); err != nil {
		return err
	}
	f, err := l.Fold(ctx, store.Runner())
	if err != nil {
		return err
	}
	return store.Replace(ctx, f.Profiles)
}

// MaterializeStore is Materialize on a transaction of its own that holds the
// workspace's voice lock. A workspace whose rows are not yet folded from the
// logs (Projected) only has its legacy rows seeded.
func (l *Log) MaterializeStore(ctx context.Context, store *platvoice.PostgresVoiceStore) error {
	store = store.InWorkspace(l.WorkspaceID)
	return store.DB().Transition(ctx, func(tx storage.Runner) error {
		bound := store.Bind(tx)
		if err := bound.Lock(ctx); err != nil {
			return err
		}
		projected, err := l.Projected(ctx, tx)
		if err != nil {
			return err
		}
		if !projected {
			return l.Seed(ctx, bound)
		}
		return l.Materialize(ctx, bound)
	})
}
