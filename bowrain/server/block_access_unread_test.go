package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
)

// unreadStore is a content store whose reads fail while an error is set: of a
// block's access state, of the rows of an item, and of the last decision on a
// translation.
type unreadStore struct {
	*bstore.PostgresStore
	access, rows, decisions error
}

func (s *unreadStore) GetUnitDecision(ctx context.Context, projectID, stream, item, unit, variant string) (*venue.UnitDecision, error) {
	if s.decisions != nil {
		return nil, s.decisions
	}
	return s.PostgresStore.GetUnitDecision(ctx, projectID, stream, item, unit, variant)
}

func (s *unreadStore) GetBlockAccess(ctx context.Context, projectID, stream, blockID string) (string, string, error) {
	if s.access != nil {
		return "", "", s.access
	}
	return s.PostgresStore.GetBlockAccess(ctx, projectID, stream, blockID)
}

func (s *unreadStore) ItemBlocks(ctx context.Context, projectID, stream, item string, keys []string) ([]*venue.StoredBlock, error) {
	if s.rows != nil {
		return nil, s.rows
	}
	return s.PostgresStore.ItemBlocks(ctx, projectID, stream, item, keys)
}

// A change to a block whose access state cannot be read is refused with the
// code that tells the sender to try again, whoever sends it, and lands once
// the state reads.
func TestChanges_WaitForABlocksAccessToBeRead(t *testing.T) {
	s, ownerToken := newTestServer(t)
	memberToken := addWorkspaceMember(t, s, "unread-mem", "unread@example.com", platauth.RoleMember)
	cs := &unreadStore{PostgresStore: s.ContentStore.(*bstore.PostgresStore)}
	s.ContentStore = cs
	ctx := t.Context()
	require.NoError(t, cs.CreateProject(ctx, &platstore.Project{ID: "p-unread", Name: "Unread", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws"}))
	bid := storeItemBlock(t, cs, "p-unread", "hi.txt", model.NewBlock("ba", "hi"))
	target := func() string {
		sb, err := cs.GetBlock(ctx, "p-unread", "main", bid)
		require.NoError(t, err)
		return sb.Block.TargetText("fr")
	}

	cs.access = errors.New("the database does not answer")
	for who, token := range map[string]string{"member": memberToken, "owner": ownerToken} {
		code, _ := postChanges(t, s, token, "p-unread", translateOp(t, cs, "p-unread", "hi.txt", bid, "fr", "salut"))
		assert.Equal(t, http.StatusServiceUnavailable, code, who)
		assert.Empty(t, target(), who)
	}

	cs.access = nil
	code, res := postChanges(t, s, memberToken, "p-unread", translateOp(t, cs, "p-unread", "hi.txt", bid, "fr", "salut"))
	require.Equal(t, http.StatusOK, code, res)
	assert.Equal(t, "salut", target())
}

// A block that cannot be read leaves its access state and the author of its
// notes unknown, so an edit and a note's removal wait as well. One that is not
// there is left to the write, which refuses it as not found.
func TestStreamPolicy_WaitsForABlockToBeRead(t *testing.T) {
	s, _ := newTestServer(t)
	cs := &unreadStore{PostgresStore: s.ContentStore.(*bstore.PostgresStore)}
	s.ContentStore = cs
	proj := &platstore.Project{ID: "p-row", Name: "Row", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "test-ws"}
	require.NoError(t, cs.CreateProject(t.Context(), proj))
	bid := storeItemBlock(t, cs, "p-row", "hi.txt", model.NewBlock("ba", "hi"))
	policy := &streamPolicy{
		ctx: t.Context(), s: s, proj: proj, stream: "main", wsID: "test-ws",
		sender: changeSender{userID: "translator", allows: func(p platauth.Permission, _ string) bool {
			return p == platauth.PermTranslate || p == platauth.PermViewContent
		}},
		rows: newRowLookup(s, proj.ID, "main"),
	}
	ops := map[string]change.Op{
		"an edit":          setText(at("hi.txt", bid, "fr"), "", "salut"),
		"a note's removal": removeNote("hi.txt", bid, "note-1"),
	}
	person := change.Actor{Kind: change.ActorPerson, Name: "translator"}

	cs.rows = errors.New("the database does not answer")
	for what, op := range ops {
		refused := policy.Permit(person, nil, op)
		require.NotNil(t, refused, what)
		assert.Equal(t, change.CodeUnreachable, refused.Code, what)
		assert.NotContains(t, refused.Message, "database", what)
	}

	cs.rows = nil
	for what, op := range ops {
		assert.Nil(t, policy.Permit(person, nil, op), what)
	}
	assert.Nil(t, policy.Permit(person, nil, setText(at("hi.txt", "no-such-block", "fr"), "", "salut")))
}

// The bulk editor answers 503 when it cannot read whether a person may edit a
// block. It neither writes the block nor reports it as refused.
func TestHandleBulkApplyMemory_WaitsForABlocksAccessToBeRead(t *testing.T) {
	srv, pg := newEditorBulkServer(t)
	cs := &unreadStore{PostgresStore: pg, access: errors.New("the database does not answer")}
	srv.ContentStore = cs
	pid, ids := seedEditorBulkProject(t, pg)
	tm, err := srv.wsStores.getMemory(t.Context(), "acme")
	require.NoError(t, err)
	require.NoError(t, tm.Add(t.Context(), memory.Entry{
		ID: "seed-untranslated", HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: "Untranslated"}}},
			"fr": {{Text: &model.TextRun{Text: "Non traduit"}}},
		},
	}))
	body, err := json.Marshal(BulkApplyMemoryRequest{BlockIDs: []string{ids["Untranslated"]}, TargetLocale: "fr"})
	require.NoError(t, err)

	rec, err := editorCall(t, srv, http.MethodPost, pid,
		"/api/v1/acme/"+pid+"/blocks/main/bulk-apply-memory", string(body), srv.HandleBulkApplyMemory)
	require.ErrorIs(t, err, errAnswered)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), codePermissionsLookupFailed)
	sb, err := pg.GetBlock(t.Context(), pid, "main", ids["Untranslated"])
	require.NoError(t, err)
	assert.Empty(t, sb.Block.TargetText("fr"))
}
