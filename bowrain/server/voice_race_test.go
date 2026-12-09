package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"

	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// Concurrent edits of one profile from the version they all read: one lands,
// the rest are told the profile changed, and the version the edit replaced is
// archived. Before the revision, every edit landed under the same version
// number, and the archive kept only one of the versions they replaced.
func TestConcurrentVoiceEditsLandOnceAndArchiveWhatTheyReplace(t *testing.T) {
	s, wsID, _, _ := voiceWriteHarness(t)
	ctx := t.Context()
	profile := &coreprofile.VoiceProfile{ID: "docs", Scope: wsID, Name: "Docs", Version: 1}
	createVoiceProfile(t, s, profile)
	base := voiceRevisionOf(t, s, wsID, profile.ID)

	const writers = 8
	codes := make([]int, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			body := fmt.Sprintf(`{"name":"Docs","description":"edit %d","base_revision":%q}`, i, base)
			c, rec := voiceRequest(s, http.MethodPut, body, wsID, "member-b", "id", profile.ID)
			if err := s.HandleUpdateVoiceProfile(c); err != nil {
				codes[i] = -1
				return
			}
			codes[i] = rec.Code
		})
	}
	wg.Wait()

	landed := 0
	for i, code := range codes {
		switch code {
		case http.StatusOK:
			landed++
		case http.StatusConflict:
		default:
			t.Fatalf("writer %d: %d", i, code)
		}
	}
	assert.Equal(t, 1, landed, "one edit lands on the version they all read")

	stored, err := s.voiceIn(wsID).GetProfile(ctx, profile.ID)
	require.NoError(t, err)
	assert.Equal(t, 1+landed, stored.Version)
	versions, err := s.voiceIn(wsID).ListProfileVersions(ctx, profile.ID)
	require.NoError(t, err)
	assert.Len(t, versions, landed, "every version an edit replaced is archived")
}

// A delete names the revision of the profile the person saw: one that names
// none, or an older one, is refused, and the profile stays.
func TestVoiceDeleteIsBasedOnARevision(t *testing.T) {
	s, wsID, _, _ := voiceWriteHarness(t)
	ctx := t.Context()
	profile := &coreprofile.VoiceProfile{ID: "docs", Scope: wsID, Name: "Docs", Version: 1}
	createVoiceProfile(t, s, profile)
	read := voiceRevisionOf(t, s, wsID, profile.ID)
	c, rec := voiceRequest(s, http.MethodPut, `{"name":"Docs","description":"edited"}`, wsID, "member-b", "id", profile.ID)
	require.NoError(t, s.HandleUpdateVoiceProfile(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	del := func(target string) int {
		req := httptest.NewRequest(http.MethodDelete, target, nil)
		rec := httptest.NewRecorder()
		c := s.GetEcho().NewContext(req, rec)
		c.Set("workspace_id", wsID)
		c.Set("user_id", "member-b")
		setCallerPermissions(c, platauth.PermAll)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: profile.ID}})
		require.NoError(t, s.HandleDeleteVoiceProfile(c))
		return rec.Code
	}
	assert.Equal(t, http.StatusPreconditionRequired, del("/"))
	assert.Equal(t, http.StatusConflict, del("/?base_revision="+read), "a delete made over a later edit is refused")
	_, err := s.voiceIn(wsID).GetProfile(ctx, profile.ID)
	require.NoError(t, err, "the profile stays")
	assert.Equal(t, http.StatusNoContent, del("/?base_revision="+voiceRevisionOf(t, s, wsID, profile.ID)))
}

// An update based on a revision a later edit replaced is refused, with the
// profile as it now stands, and writes nothing.
func TestVoiceUpdateOnAnOlderRevisionIsRefused(t *testing.T) {
	s, wsID, _, _ := voiceWriteHarness(t)
	ctx := t.Context()
	profile := &coreprofile.VoiceProfile{ID: "docs", Scope: wsID, Name: "Docs", Version: 1}
	createVoiceProfile(t, s, profile)
	read := voiceRevisionOf(t, s, wsID, profile.ID)

	put := func(body string) *httptest.ResponseRecorder {
		c, rec := voiceRequest(s, http.MethodPut, body, wsID, "member-b", "id", profile.ID)
		require.NoError(t, s.HandleUpdateVoiceProfile(c))
		return rec
	}
	require.Equal(t, http.StatusOK, put(fmt.Sprintf(`{"name":"Docs","description":"first","base_revision":%q}`, read)).Code)
	rec := put(fmt.Sprintf(`{"name":"Docs","description":"second","base_revision":%q}`, read))
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "voice_profile_changed")

	stored, err := s.voiceIn(wsID).GetProfile(ctx, profile.ID)
	require.NoError(t, err)
	assert.Equal(t, "first", stored.Description, "a refused update writes nothing")
}

// A profile's id is its name slug, so a rename moves it to a new id. A writer
// still holding an old id is told the profile changed (409), with the profile
// as it now stands under its current id, after any number of renames. Once
// the profile is deleted, the old id is gone (404).
func TestVoiceWriteToARenamedProfileIsStale(t *testing.T) {
	s, wsID, _, _ := voiceWriteHarness(t)
	ctx := t.Context()
	profile := &coreprofile.VoiceProfile{ID: "docs", Scope: wsID, Name: "Docs", Version: 1}
	createVoiceProfile(t, s, profile)
	read := voiceRevisionOf(t, s, wsID, "docs")

	put := func(id, body string) *httptest.ResponseRecorder {
		c, rec := voiceRequest(s, http.MethodPut, body, wsID, "member-b", "id", id)
		require.NoError(t, s.HandleUpdateVoiceProfile(c))
		return rec
	}
	del := func(id, base string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/?base_revision="+base, nil)
		rec := httptest.NewRecorder()
		c := s.GetEcho().NewContext(req, rec)
		c.Set("workspace_id", wsID)
		c.Set("user_id", "member-b")
		setCallerPermissions(c, platauth.PermAll)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: id}})
		require.NoError(t, s.HandleDeleteVoiceProfile(c))
		return rec
	}
	rename := func(from, name string) {
		rec := put(from, fmt.Sprintf(`{"name":%q,"base_revision":%q}`, name, voiceRevisionOf(t, s, wsID, from)))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	rename("docs", "Handbook")
	rename("handbook", "Guide")

	current := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
		var body struct {
			Code    string `json:"code"`
			Current struct {
				ID string `json:"id"`
			} `json:"current"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "voice_profile_changed", body.Code)
		return body.Current.ID
	}
	assert.Equal(t, "guide", current(put("docs", fmt.Sprintf(`{"name":"Docs","description":"stale","base_revision":%q}`, read))))
	assert.Equal(t, "guide", current(put("handbook", fmt.Sprintf(`{"name":"Handbook","base_revision":%q}`, read))))
	assert.Equal(t, "guide", current(del("docs", read)))
	stored, err := s.voiceIn(wsID).GetProfile(ctx, "guide")
	require.NoError(t, err)
	assert.Empty(t, stored.Description, "a refused write changes nothing")

	require.Equal(t, http.StatusNoContent, del("guide", voiceRevisionOf(t, s, wsID, "guide")).Code)
	assert.Equal(t, http.StatusNotFound, put("docs", fmt.Sprintf(`{"name":"Docs","base_revision":%q}`, read)).Code)
	assert.Equal(t, http.StatusNotFound, del("handbook", read).Code)
}
