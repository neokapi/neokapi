package jobs

import (
	"context"
	"errors"

	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/bowrain/voicelog"
	"github.com/neokapi/neokapi/terms"
)

// NewPostgresPushTransition runs a push on one transaction of db, with every
// store the push writes bound to it: the content store, the voice store, the
// knowledge store and each workspace's terms store. All of them were built on
// db, which is what lets one transaction cover them.
//
// voice and ks may be nil when their stores could not be opened; a push that
// needs one then fails rather than writing outside the transaction.
//
// The terms schema, which every workspace shares, is migrated here, before
// any push opens a transaction. A push then opens a workspace's terms store
// on that transaction, so nothing it does inside it reaches the pool.
//
// principals returns the resolver of a workspace that names the principal a
// terms write's stamp names, which admission judges the write by when its
// context carries none (termslog.Log.Principals); nil resolves a member to no
// permission, so a terms write then stands as a suggestion.
func NewPostgresPushTransition(ctx context.Context, db *storage.PgDB, content *bstore.PostgresStore, voice *voicepg.PostgresVoiceStore, ks *knowledge.PostgresKnowledgeStore, principals func(workspaceID string) termslog.Principals) (PushTransitionFunc, error) {
	if err := sqlterms.MigratePostgres(ctx, db); err != nil {
		return nil, err
	}
	return func(ctx context.Context, fn func(PushStores) error) error {
		return db.Transition(ctx, func(tx storage.Runner) error {
			st := PushStores{
				Content: content.Bind(tx),
				// A push's terms writes are recorded in the logs of the
				// projects of the pushed project's workspace, on the push's
				// transaction (termslog).
				Terms: func(ctx context.Context, workspaceID string) (terms.Store, error) {
					if workspaceID == "" {
						return nil, errors.New("open the terms store: the project names no workspace")
					}
					key, err := storekey.Of(ctx, storekey.In(tx), workspaceID)
					if err != nil {
						return nil, err
					}
					rec := &termslog.Log{WorkspaceID: workspaceID, Content: content}
					if principals != nil {
						rec.Principals = principals(workspaceID)
					}
					return sqlterms.ForWorkspace(db, key).Bind(tx).WithRecorder(rec), nil
				},
			}
			if voice != nil {
				st.Voice = voice.Bind(tx)
				st.VoiceLog = func(workspaceID string) *voicelog.Log {
					return &voicelog.Log{WorkspaceID: workspaceID, Content: content}
				}
			}
			if ks != nil {
				st.Knowledge = ks.Bind(tx)
			}
			return fn(st)
		})
	}, nil
}
