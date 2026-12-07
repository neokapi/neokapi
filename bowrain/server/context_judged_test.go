package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

const judgedKey = workspace.ProjectKey("prj_judgedjudgedjudgedjudgedjud")

// The server's context ledger never stores a governed operation it cannot
// judge as it stores it: with no gate it refuses the operation and stores
// nothing. An operation the gate does not decide is stored as before; with a
// gate, a governed one is stored with its judgement.
func TestContextLog_RefusesAGovernedOperationItCannotJudge(t *testing.T) {
	srv, _ := newTestServer(t)
	ctx := t.Context()
	cs := withPostgresTerms(t, srv)
	boundProject(t, cs, "p-judged", judgedKey)
	member := LedgerMember{UserID: "test-user"}
	logOf := func(gated bool) *contextLog {
		l := &contextLog{objects: cs, cache: srv.contextLogs.project("p-judged"), project: "p-judged", member: member, nameOf: srv.displayName}
		if gated {
			l.gate = srv.projectGate("p-judged")
		}
		return l
	}
	segments := func() int {
		t.Helper()
		names, err := cs.ListContextObjects(ctx, "p-judged", workspace.RemoteLogDir)
		require.NoError(t, err)
		return len(names)
	}

	write, err := projector.TermsWrite(judgedKey, time.Now(), projector.Origin{}, projector.TermsChange{
		PutConcepts: []terms.Concept{{ID: "c-pier", Terms: []terms.Term{{Text: "pier", Locale: "en"}}}},
	})
	require.NoError(t, err)
	before := segments()
	_, err = logOf(false).Record(ctx, write)
	require.ErrorIs(t, err, errUnjudged)
	assert.Equal(t, before, segments(), "nothing is stored")

	settings := workspace.Op{Project: judgedKey, Kind: "settings.write", Payload: []byte(`{}`)}
	_, err = logOf(false).Record(ctx, settings)
	require.NoError(t, err, "an operation the gate does not decide needs no judgement")
	assert.Equal(t, before+1, segments())

	recorded, err := logOf(true).Record(ctx, write)
	require.NoError(t, err)
	judged, err := termslog.ReadJudged(ctx, cs.LedgerReadsOn(cs.DB()), "p-judged")
	require.NoError(t, err)
	assert.True(t, judged[recorded[0].ID], "a governed operation is stored with its judgement")
}
