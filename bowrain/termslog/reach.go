package termslog

import (
	"context"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/projector"
)

// workspaceReach judges what a store write reaches beyond its own project:
// the bound projects of the workspace, for a voice write, and the projects a
// concept applies in, for a put of a concept. It reads the workspace once,
// on q, when a write first needs it.
type workspaceReach struct {
	g *Gate
	q storage.Runner

	loaded bool
	bound  []string
	folded *Folded
	perms  map[reachKey]platauth.Permission
}

// load reads the workspace of projectID, its bound projects and the fold of
// their logs.
func (wr *workspaceReach) load(ctx context.Context, projectID string) error {
	if wr.loaded {
		return nil
	}
	reads := bstore.LedgerReadsAt(wr.q)
	ws, err := reads.ProjectWorkspace(ctx, projectID)
	if err != nil {
		return err
	}
	if ws != "" {
		projects, err := reads.WorkspaceProjects(ctx, ws)
		if err != nil {
			return err
		}
		for _, p := range projects {
			if p.Key != "" {
				wr.bound = append(wr.bound, p.ID)
			}
		}
		if wr.folded, err = (&Log{WorkspaceID: ws}).Fold(ctx, wr.q); err != nil {
			return err
		}
	}
	wr.loaded = true
	return nil
}

// reachKey caches one pusher's permission on one project.
type reachKey struct {
	project string
	by      platstore.Pusher
}

// may reports whether the pusher holds perm in every project of projects.
func (wr *workspaceReach) may(ctx context.Context, user platstore.Pusher, perm platauth.Permission, projects []string) (bool, error) {
	if wr.g.Unguarded {
		return true, nil
	}
	if wr.g.Project == nil {
		return false, nil
	}
	if wr.perms == nil {
		wr.perms = map[reachKey]platauth.Permission{}
	}
	for _, p := range projects {
		k := reachKey{p, user}
		got, ok := wr.perms[k]
		if !ok {
			var err error
			if got, err = wr.g.Project(ctx, p, user); err != nil {
				return false, err
			}
			wr.perms[k] = got
		}
		if !got.Has(perm) {
			return false, nil
		}
	}
	return true, nil
}

// landing is the projects a concept applies in as the workspace's logs fold
// it, with projectID, where the write puts it.
func (wr *workspaceReach) landing(conceptID, projectID string) []string {
	out := []string{projectID}
	if wr.folded == nil {
		return out
	}
	for _, pc := range wr.folded.Concepts {
		if pc.Concept.ID != conceptID {
			continue
		}
		if termscope.Workspace(pc.Concept) {
			return append(out, wr.bound...)
		}
		return append(out, termscope.Projects(pc.Concept)...)
	}
	return out
}

// refuses reports whether a store write the gate admits in its own project
// lacks its permission in a project it reaches. Writes the gate decides by
// other rules (a write with no pusher, a tool's write, a widening) are not
// judged here.
func (wr *workspaceReach) refuses(ctx context.Context, projectID string, e Entry) (bool, error) {
	if e.PushedBy.UserID == "" || e.PushedBy.Tool != "" {
		return false, nil
	}
	switch e.Op.Kind {
	case projector.KindVoice:
		if err := wr.load(ctx, projectID); err != nil {
			return false, err
		}
		ok, err := wr.may(ctx, e.PushedBy, platauth.PermManageVoice, wr.bound)
		return !ok, err
	case projector.KindTerms:
		change, err := projector.TermsChangeOf(ctx, GatedReader(bstore.LedgerReadsAt(wr.q), projectID, nil), e.Op)
		if err != nil {
			// Where a write lands cannot be judged when what it puts cannot be
			// read: the gate refuses it, so it stands as a suggestion and is
			// never admitted.
			return true, nil //nolint:nilerr // an unreadable change is refused, which is no error of the push
		}
		if len(change.PutConcepts) == 0 {
			return false, nil
		}
		if err := wr.load(ctx, projectID); err != nil {
			return false, err
		}
		for _, c := range change.PutConcepts {
			ok, err := wr.may(ctx, e.PushedBy, platauth.PermManageTerms, wr.landing(c.ID, projectID))
			if err != nil || !ok {
				return !ok, err
			}
		}
	}
	return false, nil
}
