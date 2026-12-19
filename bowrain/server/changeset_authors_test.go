package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
)

// A client may name its own producer, and may not name one of the server's.
func TestCreateChangeSet_RefusesAnOriginTheServerSets(t *testing.T) {
	h := newKGHarness(t)
	for origin, code := range map[string]int{
		"acme-sync/terms":                             http.StatusCreated,
		knowledge.LegacyPushOrigin:                    http.StatusBadRequest,
		knowledge.PushOrigin("p", "someone-else", ""): http.StatusBadRequest,
		"  KAPI-PUSH/concepts/p/someone-else":         http.StatusBadRequest,
		"context-deck/retire/c-one":                   http.StatusBadRequest,
	} {
		body, err := json.Marshal(CreateChangeSetRequest{Name: "Sweep", Origin: origin})
		require.NoError(t, err)
		c, rec := h.req(http.MethodPost, "/", string(body), govPerms)
		withActor(c, "ana")
		require.NoError(t, h.srv.HandleCreateChangeSet(c))
		assert.Equal(t, code, rec.Code, origin)
		if origin == knowledge.LegacyPushOrigin {
			assert.Contains(t, rec.Body.String(), "upgrade kapi", "an old plugin prints this")
		}
	}
}

// Whoever wrote an op of a change-set is one of its authors, so neither they
// nor the person who opened it may review it. A third person may, and so may
// the workspace's only reviewer, on the solo_owner basis.
func TestReview_NoAuthorOfAnOpMayApprove(t *testing.T) {
	const opened, added, other = "ana", "ben", "cal"
	for _, tc := range []struct {
		name     string
		reviewer string
		members  map[string]platauth.Role
		code     int
		basis    knowledge.ReviewBasis
	}{
		{"who opened it", opened, map[string]platauth.Role{opened: platauth.RoleOwner, added: platauth.RoleAdmin}, http.StatusForbidden, ""},
		{"who added an op", added, map[string]platauth.Role{opened: platauth.RoleAdmin, added: platauth.RoleOwner}, http.StatusForbidden, ""},
		{"a third person", other, map[string]platauth.Role{opened: platauth.RoleOwner, other: platauth.RoleAdmin}, http.StatusOK, knowledge.BasisPeer},
		{"the sole reviewer, who added an op", added, map[string]platauth.Role{opened: platauth.RoleMember, added: platauth.RoleOwner}, http.StatusOK, knowledge.BasisSoloOwner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newKGHarness(t)
			ctx := t.Context()
			members := newFakeGovAuthStore()
			for id, role := range tc.members {
				members.add(kgTestWS, id, role)
			}
			h.srv.AuthStore = members
			require.NoError(t, h.fake.CreateChangeSet(ctx, &knowledge.ChangeSet{
				ID: "cs", WorkspaceID: kgTestWS, Name: "Shared", CreatedBy: opened, Status: knowledge.ChangeSetInReview,
			}))
			for _, author := range []string{opened, added} {
				require.NoError(t, h.fake.AppendOp(ctx, &knowledge.ChangeSetOp{
					WorkspaceID: kgTestWS, ChangesetID: "cs", Op: knowledge.OpConceptDelete,
					Payload: json.RawMessage(`{"concept_id":"c-` + author + `"}`), CreatedBy: author,
				}))
			}

			c, rec := h.req(http.MethodGet, "/", "", govPerms, "id", "cs")
			withActor(c, tc.reviewer)
			require.NoError(t, h.srv.HandleGetChangeSet(c))
			var detail ChangeSetDetailResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &detail))
			assert.Equal(t, tc.basis == knowledge.BasisSoloOwner, detail.SoloReview)

			c, rec = h.req(http.MethodPost, "/", "", govPerms, "id", "cs")
			withActor(c, tc.reviewer)
			require.NoError(t, h.srv.HandleApproveChangeSet(c))
			assert.Equal(t, tc.code, rec.Code, rec.Body.String())
			reviews, err := h.fake.ListReviews(ctx, kgTestWS, "cs")
			require.NoError(t, err)
			if tc.code != http.StatusOK {
				assert.Empty(t, reviews)
				return
			}
			require.Len(t, reviews, 1)
			assert.Equal(t, tc.basis, reviews[0].Basis)
		})
	}
}
