package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestVoiceProfile_AnswersAListWhereTheFileLeavesOneOut writes a voice with
// nothing but a name, as a voice file may be, and one whose channel and persona
// bring a tone of their own. Every answer that carries a profile holds a list
// for the examples and for each personality, never null.
func TestVoiceProfile_AnswersAListWhereTheFileLeavesOneOut(t *testing.T) {
	const ws = "ws-named-only"
	for name, body := range map[string]string{
		"nothing but a name": `{"name":"Named only"}`,
		"a channel and a persona with a tone": `{"name":"Named only",` +
			`"channels":{"push":{"tone":{"formality":"casual"}}},"personas":{"ana":{"tone":{"humor":"light"}}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := setupVoiceLoopServer(t)
			answers := map[string]json.RawMessage{}
			profile := func(what string, raw json.RawMessage) string {
				t.Helper()
				answers[what] = raw
				var p struct {
					ID string `json:"id"`
				}
				require.NoError(t, json.Unmarshal(raw, &p))
				require.NotEmpty(t, p.ID, what)
				return p.ID
			}

			rec := voiceProfileWrite(t, srv, srv.HandleCreateVoiceProfile, http.MethodPost, ws, "", body)
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
			id := profile("create", rec.Body.Bytes())

			rec = voiceProfileWrite(t, srv, srv.HandleGetVoiceProfile, http.MethodGet, ws, id, "{}")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			profile("read", rec.Body.Bytes())

			rec = voiceProfileWrite(t, srv, srv.HandleListVoiceProfiles, http.MethodGet, ws, "", "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var list []json.RawMessage
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
			require.Len(t, list, 1)
			profile("list", list[0])

			rec = voiceProfileWrite(t, srv, srv.HandleUpdateVoiceProfile, http.MethodPut, ws, id, body)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			profile("update", rec.Body.Bytes())

			rec, _ = upsertVoiceProfile(t, srv, ws, "u-1", body)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var push struct {
				Profile json.RawMessage `json:"profile"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &push))
			profile("push", push.Profile)

			for what, raw := range answers {
				assert.NotContains(t, string(raw), "null", what)
				assert.Contains(t, string(raw), `"examples":[]`, what)
				assert.Contains(t, string(raw), `"personality":[]`, what)
			}
		})
	}
}
