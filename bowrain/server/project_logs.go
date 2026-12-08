package server

import (
	"context"
	"log/slog"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// Every project the server creates is born with a context key and a log
// (platstore.MintContextKey, the store's first segment). A project created
// before that holds neither, so the terms and voice its workspace writes have
// no log to live in. openProjectLogs gives each such project its key and its
// first segment, once, and then brings each workspace it touched to its logs
// (termslog and voicelog MaterializeStore). A row no admitted operation
// accounts for is dropped, never recorded as the server's: it comes back
// through a write admission judges, such as a manager's push. A project
// already bound is left alone, so running it again does nothing.

// openProjectLogsTimeout bounds the startup pass.
const openProjectLogsTimeout = 5 * time.Minute

// openProjectLogsBatch is how many unbound projects one read of the pass
// takes.
const openProjectLogsBatch = 200

// openUnboundProjectLogs runs openProjectLogs at startup. A failure is logged
// and leaves the projects it did not reach for the next start.
func (s *Server) openUnboundProjectLogs() {
	cs, ok := postgresContentStore(s.ContentStore)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), openProjectLogsTimeout)
	defer cancel()
	if err := s.openProjectLogs(ctx, cs); err != nil {
		slog.Error("open the logs of the projects created before each had one", "error", err)
	}
}

// openProjectLogs binds every unbound project to a context key, opens its log
// with the server's first segment, and brings each workspace it touched to
// its logs. A project created from a recipe's id is keyed by that id, which
// its checkouts already record under.
func (s *Server) openProjectLogs(ctx context.Context, cs *bstore.PostgresStore) error {
	var workspaces []string
	for {
		unbound, err := cs.UnboundProjects(ctx, openProjectLogsBatch)
		if err != nil {
			return err
		}
		if len(unbound) == 0 {
			break
		}
		if workspaces, err = s.bindProjects(ctx, cs, unbound, workspaces); err != nil {
			return err
		}
	}
	slices.Sort(workspaces)
	for _, ws := range workspaces {
		s.materializeWorkspaceLogs(ctx, ws)
	}
	return nil
}

// bindProjects opens the log of each project of a batch, and returns
// workspaces with the workspaces of the batch added.
func (s *Server) bindProjects(ctx context.Context, cs *bstore.PostgresStore, unbound []bstore.UnboundProject, workspaces []string) ([]string, error) {
	for _, p := range unbound {
		mint := platstore.Project{ID: p.ID}
		platstore.MintContextKey(&mint)
		key, err := cs.OpenProjectLog(ctx, p.ID, mint.ContextKey)
		if err != nil {
			return nil, err
		}
		slog.InfoContext(ctx, "opened the log of a project created before each had one",
			"project", p.ID, "workspace", p.WorkspaceID, "key", key)
		if p.WorkspaceID != "" && !slices.Contains(workspaces, p.WorkspaceID) {
			workspaces = append(workspaces, p.WorkspaceID)
		}
	}
	return workspaces, nil
}

// materializeWorkspaceLogs brings a workspace's terms and voice rows to what
// the admitted operations of its projects' logs fold to, and drops every row
// they give no account of. A failure is logged and leaves the rows as they
// are.
func (s *Server) materializeWorkspaceLogs(ctx context.Context, wsID string) {
	if slug := s.workspaceSlug(ctx, "", wsID); slug != "" {
		tb, rec, ok, err := s.workspaceTermsLog(ctx, slug)
		if err == nil && ok {
			if err = rec.MaterializeStore(ctx, tb); err == nil {
				s.touchTermsGraph(wsID)
			}
		}
		if err != nil {
			slog.ErrorContext(ctx, "bring the workspace's terms to its projects' logs", "workspace", wsID, "error", err)
		}
	}
	if err := s.materializeVoice(ctx, wsID); err != nil {
		slog.ErrorContext(ctx, "bring the workspace's voice profiles to its projects' logs", "workspace", wsID, "error", err)
	}
}
