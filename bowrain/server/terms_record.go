package server

import (
	"context"
	"errors"

	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
)

// termsRecorder returns the recorders of the workspace terms stores opened on
// termsDB. Each is bound to the one workspace its store's key resolves to
// through the auth store (termslog.ResolveWorkspace). It records every write in
// the logs of that workspace's projects, held in content's database, under
// the member the request authenticated as, and keeps the store's rows as what
// the logs fold to through the review gate. Where the two are one database the
// record and the rows are written on the terms write's own transaction.
func (s *Server) termsRecorder(content *bstore.PostgresStore, termsDB *storage.PgDB) func(context.Context, string) (sqlterms.Recorder, error) {
	return func(ctx context.Context, key string) (sqlterms.Recorder, error) {
		rec, err := s.termsLog(ctx, content, key)
		if err != nil {
			return nil, err
		}
		if content.DB() != termsDB {
			rec.Pool = content.DB()
		}
		return rec, nil
	}
}

// termsLog is the terms recorder of the workspace keyed by key.
func (s *Server) termsLog(ctx context.Context, content *bstore.PostgresStore, key string) (*termslog.Log, error) {
	if s.AuthStore == nil {
		return nil, errors.New("record terms writes: the auth store is not configured")
	}
	wsID, err := termslog.ResolveWorkspace(ctx, s.AuthStore, key)
	if err != nil {
		return nil, err
	}
	return &termslog.Log{
		WorkspaceID:          wsID,
		Content:              content,
		Permissions:          s.principals().ProjectPermissions(wsID),
		Principals:           s.principals().PusherPrincipals(wsID),
		WorkspacePermissions: s.principals().WorkspacePermissions(wsID),
	}, nil
}

// workspaceTermsLog returns the recorded terms store of a workspace and its
// recorder, for a caller that records in a log directly (a push, a review
// decision) and then brings the rows to the log. ok is false when the
// workspace's terms are not recorded.
func (s *Server) workspaceTermsLog(ctx context.Context, wsSlug string) (*sqlterms.PostgresStore, *termslog.Log, bool, error) {
	if s.wsStores == nil {
		return nil, nil, false, nil
	}
	tb, err := s.wsStores.getTerms(ctx, wsSlug)
	if err != nil {
		return nil, nil, false, err
	}
	pg, ok := tb.(*sqlterms.PostgresStore)
	if !ok || !pg.Recorded() {
		return nil, nil, false, nil
	}
	rec, ok := pg.RecorderOf().(*termslog.Log)
	if !ok {
		return nil, nil, false, nil
	}
	return pg, rec, true, nil
}
