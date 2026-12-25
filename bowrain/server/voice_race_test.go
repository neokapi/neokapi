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
	"github.com/neokapi/neokapi/core/venue"
)

// Members who change different settings of one profile at the same moment all
// keep their work. Of those who change the same setting one lands, and the rest
// are told what it holds now. Every version a save replaced is archived.
func TestConcurrentVoiceEdits(t *testing.T) {
	fields := []string{"description", "tone.formality", "tone.humor", "tone.emotion", "tone.guidelines", "style.person_pov", "style.contractions", "style.sentence_length"}
	for _, tt := range []struct {
		name  string
		field func(int) string
		land  int
	}{
		{"of different settings", func(i int) string { return fields[i] }, len(fields)},
		{"of the same setting", func(int) string { return "description" }, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, wsID, _, _ := voiceWriteHarness(t)
			ctx := t.Context()
			profile := &coreprofile.VoiceProfile{ID: "docs", Scope: wsID, Name: "Docs", Version: 1}
			createVoiceProfile(t, s, profile)

			codes, bodies := make([]int, len(fields)), make([]string, len(fields))
			var wg sync.WaitGroup
			for i := range fields {
				wg.Go(func() {
					body := fmt.Sprintf(`{"changes":[{"field":%q,"was":"","now":"edit %d"}]}`, tt.field(i), i)
					c, rec := voiceRequest(s, http.MethodPatch, body, wsID, "member-b", "id", profile.ID)
					if err := s.HandleUpdateVoiceProfile(c); err != nil {
						codes[i] = -1
						return
					}
					codes[i], bodies[i] = rec.Code, rec.Body.String()
				})
			}
			wg.Wait()

			landed := 0
			for i, code := range codes {
				if code == http.StatusOK {
					landed++
					continue
				}
				require.Equal(t, http.StatusConflict, code, "writer %d: %s", i, bodies[i])
				assert.Contains(t, bodies[i], `"code":"both_changed"`)
			}
			assert.Equal(t, tt.land, landed)

			stored, err := s.voiceIn(wsID).GetProfile(ctx, profile.ID)
			require.NoError(t, err)
			assert.Equal(t, 1+landed, stored.Version)
			changes, err := venue.VoiceChanges(*profile, *stored)
			require.NoError(t, err)
			assert.Len(t, changes, landed, "the profile holds each save that landed")
			versions, err := s.voiceIn(wsID).ListProfileVersions(ctx, profile.ID)
			require.NoError(t, err)
			assert.Len(t, versions, landed, "every version a save replaced is archived")
		})
	}
}

// A delete names the revision of the profile the person saw: one that names
// none, or an older one, is refused, and the profile stays.
func TestVoiceDeleteIsBasedOnARevision(t *testing.T) {
	s, wsID, _, _ := voiceWriteHarness(t)
	ctx := t.Context()
	profile := &coreprofile.VoiceProfile{ID: "docs", Scope: wsID, Name: "Docs", Version: 1}
	createVoiceProfile(t, s, profile)
	read := voiceRevisionOf(t, s, wsID, profile.ID)
	c, rec := voiceRequest(s, http.MethodPatch, `{"name":"Docs","description":"edited"}`, wsID, "member-b", "id", profile.ID)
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

// A save of a setting somebody changed meanwhile writes nothing, the settings it
// alone changes included, and the answer has both versions.
func TestVoiceSaveOfASettingBothChangedIsRefused(t *testing.T) {
	s, wsID, _, _ := voiceWriteHarness(t)
	ctx := t.Context()
	createVoiceProfile(t, s, &coreprofile.VoiceProfile{ID: "docs", Scope: wsID, Name: "Docs", Version: 1})
	save := func(body string) *httptest.ResponseRecorder {
		c, rec := voiceRequest(s, http.MethodPatch, body, wsID, "member-b", "id", "docs")
		require.NoError(t, s.HandleUpdateVoiceProfile(c))
		return rec
	}
	require.Equal(t, http.StatusOK, save(`{"changes":[{"field":"description","was":"","now":"first"}]}`).Code)
	rec := save(`{"changes":[{"field":"tone.humor","was":"","now":"light"},{"field":"description","was":"","now":"second"}]}`)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	var refused struct {
		venue.BothChanged
		Current VoiceProfileResponse `json:"current"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &refused))
	assert.Equal(t, "both_changed", refused.Code)
	require.Len(t, refused.Fields, 1)
	assert.Equal(t, "description", refused.Fields[0].Change.Field)
	assert.Equal(t, `"first"`, string(refused.Fields[0].Theirs))
	assert.Equal(t, `"second"`, string(refused.Fields[0].Change.Now))
	assert.Equal(t, "first", refused.Current.Description)
	assert.Equal(t, voiceRevisionOf(t, s, wsID, "docs"), refused.Current.Revision)

	stored, err := s.voiceIn(wsID).GetProfile(ctx, "docs")
	require.NoError(t, err)
	assert.Equal(t, "first", stored.Description)
	assert.Empty(t, stored.Tone.Humor, "a refused save writes none of its settings")
}

// A profile's id is its name slug, so a rename moves it to a new id. A save
// under an old id lands on the profile under the id it has now, after any
// number of renames, and names that id. A delete under an old id is told the
// profile changed (409): the person has not seen what it is called now. Once
// the profile is deleted, the old id is gone (404).
func TestVoiceWriteToARenamedProfile(t *testing.T) {
	s, wsID, _, _ := voiceWriteHarness(t)
	ctx := t.Context()
	createVoiceProfile(t, s, &coreprofile.VoiceProfile{ID: "docs", Scope: wsID, Name: "Docs", Version: 1})
	read := voiceRevisionOf(t, s, wsID, "docs")

	save := func(id, field, was, now string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"changes":[{"field":%q,"was":%q,"now":%q}]}`, field, was, now)
		c, rec := voiceRequest(s, http.MethodPatch, body, wsID, "member-b", "id", id)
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
	require.Equal(t, http.StatusOK, save("docs", "name", "Docs", "Handbook").Code)
	require.Equal(t, http.StatusOK, save("handbook", "name", "Handbook", "Guide").Code)

	for id, field := range map[string]string{"docs": "description", "handbook": "tone.humor"} {
		rec := save(id, field, "", "dry")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "guide", decodeJSON[VoiceProfileResponse](t, rec).ID)
	}
	assert.Equal(t, http.StatusConflict, save("docs", "name", "Docs", "Manual").Code, "the name is one somebody else changed")
	stored, err := s.voiceIn(wsID).GetProfile(ctx, "guide")
	require.NoError(t, err)
	assert.Equal(t, [3]string{"Guide", "dry", "dry"}, [3]string{stored.Name, stored.Description, stored.Tone.Humor})

	stale := del("docs", read)
	require.Equal(t, http.StatusConflict, stale.Code, stale.Body.String())
	var body struct {
		Code    string `json:"code"`
		Current struct {
			ID string `json:"id"`
		} `json:"current"`
	}
	require.NoError(t, json.Unmarshal(stale.Body.Bytes(), &body))
	assert.Equal(t, [2]string{"voice_profile_changed", "guide"}, [2]string{body.Code, body.Current.ID})

	require.Equal(t, http.StatusNoContent, del("guide", voiceRevisionOf(t, s, wsID, "guide")).Code)
	assert.Equal(t, http.StatusNotFound, save("docs", "description", "dry", "").Code)
	assert.Equal(t, http.StatusNotFound, del("handbook", read).Code)
}
