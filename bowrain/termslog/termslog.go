// Package termslog keeps a workspace's terms as a read model of the operation
// logs of its projects.
//
// A checkout's terms store is a projection of the project's log: every write
// is a terms.write operation first (core/projector). The server keeps one terms
// store per workspace, shared by its projects. Every write to it goes through
// sqlterms.PostgresStore, which checks the write against the rows and hands it
// to a Recorder on the write's own transaction. Log is that recorder:
//
//   - It appends the terms.write a checkout records for the same write
//     (core/projector.TermsWrite) to the log of each bound project of the
//     workspace, under the member who made it, and the widening or narrowing
//     (core/projector.WidenConcept) a concept's scope implies.
//   - It then folds every project's log (core/projector.FoldTerms) through the
//     review gate and brings the rows to the union (PostgresStore.Replace), the
//     one writer of the terms tables.
//
// A concept applies in the projects whose logs hold it, and in every project
// once a person widens it. The review gate applies the one policy function
// (contextop.PersonDecides) to each operation's attributed actor, with that
// member's permission on the project: a person who may manage terms writes
// with effect, and any other write stands as a suggestion until a person keeps
// or drops it. An operation pushed from a checkout passes the same gate. The
// gate judges each operation once, when the server accepts it, and records
// what it refuses as a verdict (RecordVerdicts); every fold reads those
// verdicts and resolves no permission.
package termslog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// Writer is the writer id the server's segments are named under
// (workspace.SegmentName), as the server's other writes to the log are.
const Writer = platstore.ServerWriter

// Permissions resolves a member's permissions on a project.
type Permissions func(ctx context.Context, projectID, userID string) (platauth.Permission, error)

// Log records terms writes in the logs of one workspace's projects, held in
// the content store's database, and keeps the workspace's terms rows as what
// those logs fold to.
type Log struct {
	// WorkspaceID is the id of the workspace whose terms store this records,
	// resolved by the caller through the workspace lookup. Only the projects
	// filed under this id are recorded in; a slug is never matched here.
	WorkspaceID string
	// Content is the content store whose database holds the projects and
	// their logs.
	Content *bstore.PostgresStore
	// Pool, when set, is where the logs are read and written instead of the
	// write's transaction: for a terms store on another database than
	// Content's.
	Pool storage.Runner
	// Permissions resolves the members' permissions for the review gate.
	Permissions Permissions
	// Writer is who writes when the context names nobody (WithWriter).
	Writer platstore.Pusher
	// WorkspacePermissions resolves a member's permissions on the workspace,
	// which a widening needs.
	WorkspacePermissions func(ctx context.Context, userID string) (platauth.Permission, error)
	// Tool, when set, records every write as this tool's, on behalf of the
	// member the context names: a job's writes are a tool's suggestions.
	Tool string
}

var _ sqlterms.Recorder = (*Log)(nil)

type writerKey struct{}

// WithWriter returns ctx naming the member, or the tool on behalf of a
// member, whose terms writes it carries. The writes are recorded under it,
// and the review gate decides by it.
func WithWriter(ctx context.Context, w platstore.Pusher) context.Context {
	return context.WithValue(ctx, writerKey{}, w)
}

// writerOf is the writer ctx names (WithWriter), or the member a request
// authenticated as and the tool its token acts as, or fallback.
func writerOf(ctx context.Context, fallback platstore.Pusher) platstore.Pusher {
	if w, ok := ctx.Value(writerKey{}).(platstore.Pusher); ok && !w.IsZero() && !w.Server {
		return w
	}
	if actor := platev.ActorFromContext(ctx); actor != "" {
		w := platstore.Pusher{UserID: actor}
		if t, ok := platev.ToolFromContext(ctx); ok {
			w.Tool, w.TokenID = t.Name, t.TokenID
		}
		return w
	}
	return fallback
}

// runner is where the logs are read and written for a write on tx.
func (l *Log) runner(tx storage.Runner) storage.Runner {
	if l.Pool != nil {
		return l.Pool
	}
	return tx
}

// RecordTerms implements sqlterms.Recorder.
func (l *Log) RecordTerms(ctx context.Context, tx storage.Runner, store *sqlterms.PostgresStore, w sqlterms.Write) error {
	if l.WorkspaceID == "" {
		return errors.New("termslog: the recorder names no workspace")
	}
	q := l.runner(tx)
	projects, err := bstore.LedgerReadsAt(q).WorkspaceProjects(ctx, l.WorkspaceID)
	if err != nil {
		return err
	}
	pusher := writerOf(ctx, l.Writer)
	if l.Tool != "" {
		pusher.Tool = l.Tool
	}
	if pusher.IsZero() {
		pusher = platstore.Pusher{Tool: Writer}
	}
	at := time.Now().UTC()
	first := workspace.NewOpID(at, "")
	recorded := map[string][]string{}
	for _, p := range projects {
		if p.Key == "" {
			continue
		}
		ops, err := l.projectOps(w, workspace.ProjectKey(p.Key), p.ID, at, first)
		if err != nil {
			return err
		}
		if len(ops) == 0 {
			continue
		}
		data, err := workspace.EncodeSegment(ops)
		if err != nil {
			return err
		}
		obj := platstore.ContextObject{Name: workspace.SegmentName(Writer, first), Data: data}
		if _, err := bstore.PutContextObjectsOn(ctx, q, p.ID, pusher, []platstore.ContextObject{obj}); err != nil {
			return fmt.Errorf("record the terms write in project %s: %w", p.ID, err)
		}
		for _, op := range ops {
			recorded[p.ID] = append(recorded[p.ID], op.ID)
		}
	}
	// The gate judges the write once, now, in every project that records it:
	// what it refuses (a tool's write, a member's write where the member may
	// not manage terms) is a suggestion on the server and on every checkout
	// that pulls the log. One reading of the workspace serves every project.
	wr := &workspaceReach{g: l.gate(), q: q}
	for _, p := range sortedKeys(recorded) {
		if _, err := recordVerdicts(ctx, q, l.gate(), p, recorded[p], wr); err != nil {
			return err
		}
	}
	projected, err := l.Projected(ctx, store)
	if err != nil || !projected {
		return err
	}
	return l.Materialize(ctx, tx, store)
}

// Projected implements sqlterms.Recorder: the workspace's terms rows are what
// its projects' logs fold to once every project of the workspace has a log. A
// project no push has bound holds none, so the terms that apply in it would
// have nowhere to live; until each is bound, the store writes its rows
// directly and records each write in the logs it can reach.
//
// A workspace whose rows the logs cannot account for without losing or
// duplicating a concept (Conflicts) also keeps writing its rows directly, and
// the reason is logged.
func (l *Log) Projected(ctx context.Context, store *sqlterms.PostgresStore) (bool, error) {
	bound, err := l.allBound(ctx, store.Runner())
	if err != nil || !bound {
		return false, err
	}
	conflicts, err := l.Conflicts(ctx, store)
	if err != nil {
		return false, err
	}
	if len(conflicts) > 0 {
		slog.ErrorContext(ctx, "termslog: the workspace's terms rows are kept as written; folding the projects' logs would lose or duplicate concepts",
			"workspace", l.WorkspaceID, "conflicts", conflicts)
		return false, nil
	}
	return true, nil
}

// allBound reports whether the workspace has projects and each has a log.
func (l *Log) allBound(ctx context.Context, q storage.Runner) (bool, error) {
	projects, err := bstore.LedgerReadsAt(l.runner(q)).WorkspaceProjects(ctx, l.WorkspaceID)
	if err != nil {
		return false, err
	}
	if len(projects) == 0 {
		return false, nil
	}
	for _, p := range projects {
		if p.Key == "" {
			return false, nil
		}
	}
	return true, nil
}

// projectOps are the operations one project's log records for a write: the
// part of it that reaches the project (Scoped), and a widening for each
// concept put for the whole workspace, or a narrowing for one the write took
// back from it.
func (l *Log) projectOps(w sqlterms.Write, key workspace.ProjectKey, projectID string, at time.Time, first string) ([]workspace.Op, error) {
	var ops []workspace.Op
	id := first
	add := func(op workspace.Op, err error) error {
		if err != nil {
			return err
		}
		op.ID = id
		id = workspace.NewOpID(at, id)
		ops = append(ops, op)
		return nil
	}
	origin := projector.Origin{By: Writer}
	if change := Scoped(w, projectID); !change.Empty() {
		if err := add(projector.TermsWrite(key, at, origin, change)); err != nil {
			return nil, err
		}
	}
	prior := map[string]terms.Concept{}
	for _, c := range w.Prior {
		prior[c.ID] = c
	}
	for _, c := range w.PutConcepts {
		before, held := prior[c.ID]
		switch {
		case termscope.Workspace(c) && (!held || !termscope.Workspace(before)):
			if err := add(projector.WidenConcept(key, at, origin, c.ID)); err != nil {
				return nil, err
			}
		case !termscope.Workspace(c) && held && termscope.Workspace(before):
			if err := add(projector.NarrowConcept(key, at, origin, c.ID)); err != nil {
				return nil, err
			}
		}
	}
	return ops, nil
}

// Scoped is the part of a write a project's log records: the concepts put that
// apply in the project, removals of those that do not, the relations put whose
// two concepts both apply, and every removal the write made. A removal of what
// a project's store lacks changes nothing there.
func Scoped(w sqlterms.Write, projectID string) projector.TermsChange {
	out := projector.TermsChange{
		Stream:          w.Stream,
		DeleteConcepts:  append([]string(nil), w.DeleteConcepts...),
		DeleteRelations: append([]string(nil), w.DeleteRelations...),
	}
	for _, c := range w.PutConcepts {
		if termscope.AppliesIn(c, projectID) {
			out.PutConcepts = append(out.PutConcepts, c)
		} else {
			out.DeleteConcepts = append(out.DeleteConcepts, c.ID)
		}
	}
	applies := map[string]bool{}
	for _, c := range w.Endpoints {
		applies[c.ID] = termscope.AppliesIn(c, projectID)
	}
	for _, rel := range w.PutRelations {
		if applies[rel.SourceID] && applies[rel.TargetID] {
			out.PutRelations = append(out.PutRelations, rel)
		} else {
			out.DeleteRelations = append(out.DeleteRelations, rel.ID)
		}
	}
	return out
}

// Materialize brings the workspace's terms rows to what the logs of its
// projects fold to, on tx. It is how a write lands, and how a push or a
// review decision recorded straight in a log reaches the rows.
//
// Before it replaces the rows it records, in the server's own segment, what
// the rows hold that the logs give no account of (seed), so the fold loses
// nothing the rows held. When that cannot be done safely it fails and leaves
// the rows as they are.
func (l *Log) Materialize(ctx context.Context, tx storage.Runner, store *sqlterms.PostgresStore) error {
	p, err := l.Fold(ctx, tx)
	if err != nil {
		return err
	}
	seeded, err := l.seed(ctx, tx, store, p)
	if err != nil {
		return err
	}
	if seeded {
		if p, err = l.Fold(ctx, tx); err != nil {
			return err
		}
	}
	return store.Replace(ctx, p.Projection)
}

// MaterializeStore is Materialize under the workspace's terms lock, on the
// transaction store is bound to or one of its own. A workspace whose rows are
// not yet folded from the logs (Projected) is left as it is.
func (l *Log) MaterializeStore(ctx context.Context, store *sqlterms.PostgresStore) error {
	return store.Locked(ctx, func(bound *sqlterms.PostgresStore) error {
		projected, err := l.Projected(ctx, bound)
		if err != nil || !projected {
			return err
		}
		return l.Materialize(ctx, bound.Runner(), bound)
	})
}

// Reset brings the workspace's terms rows to what the admitted, judged
// operations of its projects' logs fold to, and drops every row they give no
// account of. It records nothing: unlike Materialize it seeds no row into the
// logs, so a row only an unmarked server segment produced is gone. It
// returns how many concepts it dropped. A workspace whose rows are not yet
// folded from the logs (Projected) is left as it is.
func (l *Log) Reset(ctx context.Context, store *sqlterms.PostgresStore) (dropped int, err error) {
	err = store.Locked(ctx, func(bound *sqlterms.PostgresStore) error {
		projected, err := l.Projected(ctx, bound)
		if err != nil || !projected {
			return err
		}
		f, err := l.Fold(ctx, bound.Runner())
		if err != nil {
			return err
		}
		held, err := bound.Held(ctx)
		if err != nil {
			return err
		}
		p := f.Projection
		want := map[string]bool{}
		for _, c := range p.Concepts {
			want[c.Concept.ID] = true
		}
		p.Recorded = maps.Clone(p.Recorded)
		if p.Recorded == nil {
			p.Recorded = map[string]bool{}
		}
		p.RecordedRelations = maps.Clone(p.RecordedRelations)
		if p.RecordedRelations == nil {
			p.RecordedRelations = map[string]bool{}
		}
		for _, c := range held.Concepts {
			p.Recorded[c.Concept.ID] = true
			if !want[c.Concept.ID] {
				dropped++
			}
		}
		for _, r := range held.Relations {
			p.RecordedRelations[r.Relation.ID] = true
		}
		return bound.Replace(ctx, p)
	})
	return dropped, err
}

// Folded is the workspace's terms as its projects' logs fold them, with the
// suggestions each project's log holds.
type Folded struct {
	sqlterms.Projection
	// Suggestions are the writes the review gate refused that nothing has
	// kept or dropped, by project id, and SuggestedBy names who made each.
	Suggestions map[string][]workspace.Op
	SuggestedBy map[string]platstore.Pusher

	// What the logs give an account of, by bound project, for seed.
	bound        []string
	keys         map[string]workspace.ProjectKey
	touched      map[string]map[string]bool
	holds        map[string]map[string]bool
	touchedRels  map[string]bool
	scopeTouched map[string]bool
	// winners names, per concept, the operation whose version stands.
	winners map[string]string
}

// gate is the review gate this log folds through.
func (l *Log) gate() *Gate {
	return &Gate{Project: l.Permissions, Workspace: l.WorkspacePermissions}
}

// Readable is a project's log as the review gate admitted it, and what the
// gate refused.
type Readable struct {
	Reader      projector.LogReader
	Admitted    []Entry
	Suggestions []workspace.Op
	SuggestedBy map[string]platstore.Pusher
}

// ProjectLog reads a project's log on q through the review gate.
func (l *Log) ProjectLog(ctx context.Context, q storage.Runner, projectID string, key workspace.ProjectKey) (*Readable, error) {
	return ReadGated(ctx, bstore.LedgerReadsAt(q), l.gate(), projectID, key)
}

// ReadGated reads a project's log through a gate: every reader of the log on
// the server reads it here.
func ReadGated(ctx context.Context, r ObjectReader, g *Gate, projectID string, key workspace.ProjectKey) (*Readable, error) {
	entries, err := ReadProjectLog(ctx, r, projectID, key)
	if err != nil {
		return nil, err
	}
	judged, err := ReadJudged(ctx, r, projectID)
	if err != nil {
		return nil, err
	}
	admitted, suggestions := g.Admit(entries, judged)
	by := map[string]platstore.Pusher{}
	for _, e := range entries {
		by[e.Op.ID] = e.PushedBy
	}
	out := &Readable{Reader: GatedReader(r, projectID, admitted), Admitted: admitted, Suggestions: suggestions, SuggestedBy: map[string]platstore.Pusher{}}
	for _, s := range suggestions {
		out.SuggestedBy[s.ID] = by[s.ID]
	}
	return out, nil
}

// candidate is one project's version of a concept.
type candidate struct {
	project    string
	concept    terms.Concept
	stream     string
	op         string
	acceptedAt int64
	accepted   int64
}

// newer orders candidates by the server's accepted sequence, newest first,
// never by the operation ids a client chose.
func newer(a, b candidate) int {
	if a.acceptedAt != b.acceptedAt {
		if a.acceptedAt > b.acceptedAt {
			return -1
		}
		return 1
	}
	if a.accepted != b.accepted {
		if a.accepted > b.accepted {
			return -1
		}
		return 1
	}
	return strings.Compare(b.project, a.project)
}

// Fold folds the logs of the workspace's bound projects through the review
// gate into the workspace's terms.
//
// A concept applies in the projects whose logs hold it, and in every project
// once widened. Its row is the newest version, in the order the server
// accepted the writes, among the versions the review gate admitted when the
// server accepted them. The fold resolves no permission: the gate judged each
// write once, against every project the write reached (RecordVerdicts).
func (l *Log) Fold(ctx context.Context, tx storage.Runner) (*Folded, error) {
	q := l.runner(tx)
	projects, err := bstore.LedgerReadsAt(q).WorkspaceProjects(ctx, l.WorkspaceID)
	if err != nil {
		return nil, err
	}
	g := l.gate()
	candidates := map[string][]candidate{}
	widened := map[string]bool{}
	rels := map[string]sqlterms.ProjectedRelation{}
	var bound []string
	out := &Folded{
		Suggestions: map[string][]workspace.Op{}, SuggestedBy: map[string]platstore.Pusher{}, winners: map[string]string{},
		keys: map[string]workspace.ProjectKey{}, touched: map[string]map[string]bool{}, holds: map[string]map[string]bool{},
		touchedRels: map[string]bool{}, scopeTouched: map[string]bool{},
	}
	for _, p := range projects {
		if p.Key == "" {
			continue
		}
		bound = append(bound, p.ID)
		key := workspace.ProjectKey(p.Key)
		rd, err := ReadGated(ctx, bstore.LedgerReadsAt(q), g, p.ID, key)
		if err != nil {
			return nil, err
		}
		fold, err := projector.FoldTerms(ctx, rd.Reader, key, time.Time{}, nil)
		if err != nil {
			return nil, err
		}
		out.keys[p.ID] = key
		for id := range fold.Touched {
			if out.touched[id] == nil {
				out.touched[id] = map[string]bool{}
			}
			out.touched[id][p.ID] = true
		}
		for _, c := range fold.Concepts {
			if out.holds[c.ID] == nil {
				out.holds[c.ID] = map[string]bool{}
			}
			out.holds[c.ID][p.ID] = true
		}
		maps.Copy(out.touchedRels, fold.TouchedRelations)
		maps.Copy(out.scopeTouched, fold.ScopeTouched)
		byOp := map[string]Entry{}
		for _, e := range rd.Admitted {
			byOp[e.Op.ID] = e
		}
		for _, c := range fold.Concepts {
			e := byOp[fold.Revisions[c.ID]]
			candidates[c.ID] = append(candidates[c.ID], candidate{
				project: p.ID, concept: c, stream: fold.Streams[c.ID], op: e.Op.ID,
				acceptedAt: e.AcceptedAt, accepted: e.Accepted,
			})
		}
		for id := range fold.Widened {
			widened[id] = true
		}
		for _, r := range fold.Relations {
			rels[r.ID] = sqlterms.ProjectedRelation{Relation: r, Stream: fold.RelationStreams[r.ID]}
		}
		if len(rd.Suggestions) > 0 {
			out.Suggestions[p.ID] = append(out.Suggestions[p.ID], rd.Suggestions...)
		}
		maps.Copy(out.SuggestedBy, rd.SuggestedBy)
	}
	held := map[string]bool{}
	for _, id := range sortedKeys(candidates) {
		cs := candidates[id]
		lands := map[string]bool{}
		var projectsOf []string
		for _, c := range cs {
			if !lands[c.project] {
				lands[c.project] = true
				projectsOf = append(projectsOf, c.project)
			}
		}
		slices.Sort(projectsOf)
		// Every candidate is a version the gate admitted when the server
		// accepted it, judged then against every project the concept applied
		// in (RecordVerdicts); the newest stands.
		slices.SortFunc(cs, newer)
		w := cs[0]
		concept := w.concept
		if widened[id] {
			termscope.Limit(&concept)
		} else {
			termscope.Limit(&concept, projectsOf...)
		}
		scope := "workspace"
		if !widened[id] {
			scope = strings.Join(projectsOf, ",")
		}
		out.Concepts = append(out.Concepts, sqlterms.ProjectedConcept{
			Concept: concept, Stream: w.stream, Revision: revision(w.op, scope),
		})
		out.winners[id] = w.op
		held[id] = true
	}
	out.bound = bound
	for _, id := range sortedKeys(rels) {
		r := rels[id]
		if !held[r.Relation.SourceID] || !held[r.Relation.TargetID] {
			continue
		}
		out.Relations = append(out.Relations, r)
	}
	// What the logs give an account of: Replace deletes no row of anything
	// else.
	out.Recorded = map[string]bool{}
	for id := range out.touched {
		out.Recorded[id] = true
	}
	out.RecordedRelations = maps.Clone(out.touchedRels)
	return out, nil
}

// revision names the version of a concept a fold writes: the operation that
// put it, and the scope it applies in.
func revision(op, scope string) string {
	sum := sha256.Sum256([]byte(partjoin.NUL(op, scope)))
	return hex.EncodeToString(sum[:12])
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Workspaces finds a workspace by its slug or by its id.
type Workspaces interface {
	GetWorkspaceBySlug(ctx context.Context, slug string) (*platauth.Workspace, error)
	GetWorkspace(ctx context.Context, id string) (*platauth.Workspace, error)
}

// ResolveWorkspace returns the id of the one workspace whose terms store is
// keyed by key. The server keys a workspace's terms by its slug, and by its id
// only for a workspace that has no slug. The slug is looked up first, so a
// slug that spells another workspace's id names the workspace that owns the
// slug; an id is accepted only when that workspace has no slug of its own.
func ResolveWorkspace(ctx context.Context, ws Workspaces, key string) (string, error) {
	if key == "" {
		return "", errors.New("termslog: no workspace named")
	}
	if w, err := ws.GetWorkspaceBySlug(ctx, key); err == nil && w != nil {
		return w.ID, nil
	}
	if w, err := ws.GetWorkspace(ctx, key); err == nil && w != nil && w.Slug == "" {
		return w.ID, nil
	}
	return "", fmt.Errorf("termslog: no workspace keys its terms by %q", key)
}

// WorkspaceRolePermissions resolves a member's permissions on the workspace:
// the default permissions of the member's workspace role.
func WorkspaceRolePermissions(as interface {
	GetMembership(ctx context.Context, workspaceID, userID string) (*platauth.Membership, error)
}, workspaceID string) func(ctx context.Context, userID string) (platauth.Permission, error) {
	return func(ctx context.Context, userID string) (platauth.Permission, error) {
		m, err := as.GetMembership(ctx, workspaceID, userID)
		if err != nil || m == nil {
			return 0, err
		}
		return platauth.DefaultPermissionsForRole(m.Role).Permissions, nil
	}
}

// MemberPermissions resolves a member's permissions on a project through the
// auth store: an explicit project membership decides, and otherwise the
// member's workspace role gives the default permissions of that role.
func MemberPermissions(as interface {
	ResolveProjectPermissions(ctx context.Context, projectID, userID string) (*platauth.ResolvedPermission, error)
	GetMembership(ctx context.Context, workspaceID, userID string) (*platauth.Membership, error)
}, workspaceID string) Permissions {
	return func(ctx context.Context, projectID, userID string) (platauth.Permission, error) {
		if resolved, err := as.ResolveProjectPermissions(ctx, projectID, userID); err == nil && resolved != nil {
			return resolved.Permissions, nil
		}
		m, err := as.GetMembership(ctx, workspaceID, userID)
		if err != nil || m == nil {
			return 0, err
		}
		return platauth.DefaultPermissionsForRole(m.Role).Permissions, nil
	}
}
