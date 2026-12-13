package server

import (
	"net/http"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
)

// A sequence of writes through several entry points keeps the admission
// invariant after each: the owner's push, a translator's pushed edit standing
// as a suggestion, the manager keeping it, a voice profile the admin creates,
// and a translator's pin.
func TestAdmission_ASequenceOfWritesKeepsTheInvariant(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	id := "mx-seq"
	f.concepts = append(f.concepts, id)
	env.pushAsOwner(t, f, f.A, newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []termtypes.Concept{mxConcept(id, "original")}})))
	requireAdmission(t, env, f)

	edit := newOp(t)(projector.TermsWrite(f.KeyA, time.Now(), projector.Origin{By: "apply"},
		projector.TermsChange{PutConcepts: []termtypes.Concept{mxConcept(id, "edited")}}))
	accepted, body := env.pushOps(t, pTranslator, f, f.A, "mxkapi", edit)
	require.True(t, accepted, body)
	require.True(t, env.listedTermsSuggestion(t, f.A, edit.ID))
	requireAdmission(t, env, f)

	status, raw := env.send(t, pManager, f, http.MethodPost, "/api/v1/test/"+f.A+"/terms/suggestions/"+edit.ID+"/keep", nil)
	require.Equal(t, http.StatusNoContent, status, string(raw))
	requireAdmission(t, env, f)

	f.voices = append(f.voices, "mx-seq-voice")
	status, raw = env.send(t, pAdmin, f, http.MethodPost, "/api/v1/test/voice-profiles", VoiceProfileRequest{Name: "mx-seq-voice", Description: "Plain."})
	require.Equal(t, http.StatusCreated, status, string(raw))
	status, raw = env.send(t, pTranslator, f, http.MethodPost, "/api/v1/test/"+f.A+"/context/pinned", map[string]any{"name": "mx"})
	require.Equal(t, http.StatusCreated, status, string(raw))
	requireAdmission(t, env, f)
}
