package transfer

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

func TestExplainRefusal(t *testing.T) {
	commit := func(status int, body string) error {
		return fmt.Errorf("push commit: %w", apiclient.NewStatusError(apiclient.PushCommitOp, status, []byte(body)))
	}
	ledger := &workspace.StagedPush{Pushed: 3}
	tests := []struct {
		name      string
		err       error
		ledger    *workspace.StagedPush
		contains  []string
		unchanged bool
	}{
		{
			name: "no permission to write context", err: commit(http.StatusForbidden, `{"error":"insufficient project permissions","code":"context_no_write"}`), ledger: ledger,
			contains: []string{"refused the project context in this push", "3 context operations", "content changes included", "Ask a project admin", "kapi context log", "insufficient project permissions"},
		},
		{
			name: "outside the member's reach", err: commit(http.StatusForbidden, `{"error":"operation abc needs manage_terms","code":"outside_reach"}`), ledger: &workspace.StagedPush{Pushed: 1},
			contains: []string{"1 context operation recorded", "Ask a project admin"},
		},
		{
			name: "another project's context", err: commit(http.StatusConflict, `{"error":"bound to another key","code":"project_key_mismatch"}`), ledger: ledger,
			contains: []string{"refused the project context", "bound to another key"},
		},
		{
			name: "a server that names no cause", err: commit(http.StatusForbidden, `{"error":"insufficient project permissions"}`), ledger: ledger,
			contains: []string{"may be what it refused", "3 context operations", "Ask a project admin"},
		},
		{name: "no context in the push", err: commit(http.StatusForbidden, `{"error":"no","code":"context_no_write"}`), unchanged: true},
		{name: "a content conflict", err: commit(http.StatusConflict, `{"error":"ref_moved"}`), ledger: ledger, unchanged: true},
		{name: "the push refused before commit", err: apiclient.NewStatusError("push init", http.StatusForbidden, nil), ledger: ledger, unchanged: true},
		{name: "not a server answer", err: errors.New("broken pipe"), ledger: ledger, unchanged: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := explainRefusal(tt.err, tt.ledger)
			if tt.unchanged {
				assert.Equal(t, tt.err, got)
				return
			}
			refused, ok := errors.AsType[*ContextRefusedError](got)
			require.True(t, ok, "%v", got)
			assert.Equal(t, tt.ledger.Pushed, refused.Operations)
			for _, want := range tt.contains {
				assert.Contains(t, got.Error(), want)
			}
			require.ErrorAs(t, got, new(*apiclient.StatusError), "the server's answer stays in the chain")
		})
	}
}
