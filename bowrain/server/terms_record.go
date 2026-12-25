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
// termsDB, by workspace id. Each records every write in
// the logs of its workspace's projects, held in content's database, under
// the member the request authenticated as, and keeps the store's rows as what
// the logs fold to through the review gate. Where the two are one database the
// record and the rows are written on the terms write's own transaction.
func (s *Server) termsRecorder(content *bstore.PostgresStore, termsDB *storage.PgDB) func(context.Context, string) (sqlterms.Recorder, error) {
	return func(_ context.Context, workspaceID string) (sqlterms.Recorder, error) {
		rec, err := s.termsLog(content, workspaceID)
		if err != nil {
			return nil, err
		}
		if content.DB() != termsDB {
			rec.Pool = content.DB()
		}
		return rec, nil
	}
}

// termsLog is the terms recorder of the workspace with the id. A project nobody
// has claimed belongs to none, so its terms have no log to be recorded in.
func (s *Server) termsLog(content *bstore.PostgresStore, workspaceID string) (*termslog.Log, error) {
	if s.AuthStore == nil {
		return nil, errors.New("record terms writes: the auth store is not configured")
	}
	if workspaceID == "" {
		return nil, errors.New("record terms writes: no workspace named")
	}
	return &termslog.Log{
		WorkspaceID: workspaceID,
		Content:     content,
		Principals:  s.principals().PusherPrincipals(workspaceID),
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
