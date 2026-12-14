package contextop_test

import (
	"context"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// A hosted venue's verdict demotes what its gate refused. A demoted keep
// applies nothing, so what it kept stays a suggestion; a rule written
// directly and demoted is a suggestion; a demoted reset sets nothing aside.
func TestLedger_AVerdictDemotesToASuggestion(t *testing.T) {
	ctx := context.Background()
	ws := openWorkspace(t)
	ledger := contextop.NewLedger(ws, contextop.Allow)

	proposed, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: agent("claude", "s1"),
		Kind: contextop.KindObserve, Subject: termRule("utilise", "use", false),
	})
	require.NoError(t, err)
	keep, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("translator"), Kind: contextop.KindKeep, Target: proposed.ID,
	})
	require.NoError(t, err)
	edit, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("translator"), Kind: contextop.KindEdit, Subject: termRule("leverage", "use", false),
	})
	require.NoError(t, err)
	reset, err := ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("translator"), Kind: contextop.KindReset, Before: proposed.ID,
	})
	require.NoError(t, err)

	verdict, err := workspace.GateVerdict("prj_docs", time.Now(), []string{keep.ID, edit.ID, reset.ID})
	require.NoError(t, err)
	_, err = ws.Record(ctx, verdict)
	require.NoError(t, err)

	got, err := ledger.Get(ctx, proposed.ID)
	require.NoError(t, err)
	assert.Equal(t, optypes.StatusSuggested, got.Status, "the demoted keep kept nothing, and the demoted reset set nothing aside")
	assert.False(t, got.Established)
	assert.False(t, got.Demoted)

	written, err := ledger.Get(ctx, edit.ID)
	require.NoError(t, err)
	assert.Equal(t, optypes.StatusSuggested, written.Status, "the demoted edit is a suggestion")
	assert.False(t, written.Established)
	assert.True(t, written.Demoted)

	kept, err := ledger.Get(ctx, keep.ID)
	require.NoError(t, err)
	assert.True(t, kept.Demoted)

	// A person who may keep it does so, and it is established.
	_, err = ledger.Append(ctx, contextop.Record{
		Project: "prj_docs", Actor: person("manager"), Kind: contextop.KindKeep, Target: proposed.ID,
	})
	require.NoError(t, err)
	got, err = ledger.Get(ctx, proposed.ID)
	require.NoError(t, err)
	assert.Equal(t, optypes.StatusEstablished, got.Status)
}
