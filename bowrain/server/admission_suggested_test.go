package server

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/workspace"
)

// suggestedOps names the operations of a project's log that stand as
// suggestions: those a verdict the server wrote as a system write names.
func suggestedOps(t *testing.T, cos platstore.ContextObjectStore, projectID string) map[string]bool {
	t.Helper()
	key, err := cos.ContextKey(t.Context(), projectID)
	require.NoError(t, err)
	entries, err := admission.ReadProjectLog(t.Context(), cos, projectID, workspace.ProjectKey(key))
	require.NoError(t, err)
	var verdicts []workspace.Op
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict && admission.SystemWrite(e) {
			verdicts = append(verdicts, e.Op)
		}
	}
	return workspace.Demoted(verdicts)
}

// loggedOps names every operation of a project's log.
func loggedOps(t *testing.T, cos platstore.ContextObjectStore, projectID string) map[string]bool {
	t.Helper()
	key, err := cos.ContextKey(t.Context(), projectID)
	require.NoError(t, err)
	entries, err := admission.ReadProjectLog(t.Context(), cos, projectID, workspace.ProjectKey(key))
	require.NoError(t, err)
	out := map[string]bool{}
	for _, e := range entries {
		out[e.Op.ID] = true
	}
	return out
}
