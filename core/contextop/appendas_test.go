package contextop_test

import (
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// An operation appended under an id drawn beforehand keeps that id, so a
// write recorded before it can name it as its cause.
func TestLedger_AppendAsKeepsTheDrawnID(t *testing.T) {
	ledger := contextop.NewLedger(openWorkspace(t), nil)
	id := workspace.NewOpID(time.Now(), "")
	r, err := ledger.AppendAs(t.Context(), id, contextop.Record{
		Project: "p", Actor: person("ada"), Kind: contextop.KindImport,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: "terms bundle terms.json, 1 concept"},
		Import:  &contextop.ImportSource{Source: contextop.ImportTerms, Path: "terms.json", Count: 1},
	})
	require.NoError(t, err)
	assert.Equal(t, id, r.ID)
	got, err := ledger.Get(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, contextop.KindImport, got.Kind)

	_, err = ledger.AppendAs(t.Context(), "", contextop.Record{Project: "p", Actor: person("ada"), Kind: contextop.KindImport})
	require.Error(t, err)
}
