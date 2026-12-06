// Package termslog records the server's writes to a workspace's terms in the
// operation log of each project they reach.
//
// A checkout's terms store is a projection of the project's log: every write
// is a terms.write operation first (core/projector). The server keeps one terms
// store per workspace, shared by its projects, and every write to it goes
// through sqlterms.PostgresStore, which hands the write to a Recorder on the
// write's own transaction. Log is that recorder. It appends the terms.write
// operation a checkout records for the same write
// (core/projector.TermsWrite) to the log of every project of the workspace
// whose context is bound, so the server's log and a checkout's hold one
// history of the terms and fold to the same concepts
// (core/projector.ConceptsAsOf).
//
// A concept limited to some projects (termscope) is put in the logs of those
// projects and removed from the others, so a project's log folds to the
// concepts that apply in it. A relation is put where both its concepts apply.
package termslog

import (
	"context"
	"errors"
	"fmt"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Writer is the writer id the server's segments are named under
// (workspace.SegmentName), as the server's other writes to the log are.
const Writer = "bowrain"

// Log records terms writes in the logs of one workspace's projects, held in
// the content store's database.
type Log struct {
	// WorkspaceID is the id of the workspace whose terms store this records,
	// resolved by the caller through the workspace lookup. Only the projects
	// filed under this id are recorded in; a slug is never matched here.
	WorkspaceID string
	// Content is the content store whose database holds the projects and
	// their logs.
	Content *bstore.PostgresStore
	// Pool, when set, is where the record is written instead of the write's
	// transaction: for a terms store on another database than Content's.
	// The record is then written before the terms write commits, and a
	// record that fails refuses the write.
	Pool storage.Runner
}

var _ sqlterms.Recorder = (*Log)(nil)

// RecordTerms implements sqlterms.Recorder.
func (l *Log) RecordTerms(ctx context.Context, tx storage.Runner, w sqlterms.Write) error {
	if l.WorkspaceID == "" {
		return errors.New("termslog: the recorder names no workspace")
	}
	q := tx
	if l.Pool != nil {
		q = l.Pool
	}
	projects, err := l.Content.LedgerReadsOn(q).WorkspaceProjects(ctx, l.WorkspaceID)
	if err != nil {
		return err
	}
	at := time.Now().UTC()
	id := workspace.NewOpID(at, "")
	for _, p := range projects {
		if p.Key == "" {
			continue
		}
		change := Scoped(w, p.ID)
		if change.Empty() {
			continue
		}
		op, err := projector.TermsWrite(workspace.ProjectKey(p.Key), at, projector.Origin{By: Writer}, change)
		if err != nil {
			return err
		}
		op.ID = id
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		if err != nil {
			return err
		}
		obj := platstore.ContextObject{Name: workspace.SegmentName(Writer, id), Data: data}
		if _, err := bstore.PutContextObjectsOn(ctx, q, p.ID, platstore.Pusher{}, []platstore.ContextObject{obj}); err != nil {
			return fmt.Errorf("record the terms write in project %s: %w", p.ID, err)
		}
	}
	return nil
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
