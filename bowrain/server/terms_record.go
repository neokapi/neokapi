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
// termsDB: each is bound to the one workspace its store's key resolves to
// through the auth store (termslog.ResolveWorkspace), and appends every write
// to the operation log of that workspace's projects, held in content's
// database. Where the two are one database the record is written on the terms
// write's own transaction.
func (s *Server) termsRecorder(content *bstore.PostgresStore, termsDB *storage.PgDB) func(context.Context, string) (sqlterms.Recorder, error) {
	return func(ctx context.Context, key string) (sqlterms.Recorder, error) {
		if s.AuthStore == nil {
			return nil, errors.New("record terms writes: the auth store is not configured")
		}
		wsID, err := termslog.ResolveWorkspace(ctx, s.AuthStore, key)
		if err != nil {
			return nil, err
		}
		rec := &termslog.Log{WorkspaceID: wsID, Content: content}
		if content.DB() != termsDB {
			rec.Pool = content.DB()
		}
		return rec, nil
	}
}
