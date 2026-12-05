package event

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// manyBlocks is n blocks with distinct ids.
func manyBlocks(prefix string, n int) []*model.Block {
	blocks := make([]*model.Block, n)
	for i := range blocks {
		blocks[i] = model.NewBlock(fmt.Sprintf("%s%05d", prefix, i), "text "+strconv.Itoa(i))
	}
	return blocks
}

// projectAuditRows counts the audit rows on a project's chain.
func projectAuditRows(t *testing.T, h *outboxHarness, projectID string) int {
	t.Helper()
	return h.count(t, `SELECT COUNT(*) FROM audit_log WHERE chain_key = $1`, projectID)
}

// A push of N blocks writes one audit record: the review.push_decided its
// governance stages on the push's transaction. The chain verifies, and the
// gap report finds the push's change log rows named by that record.
func TestAudit_OnePushIsOneRecordAndTheChainVerifies(t *testing.T) {
	h := newOutboxHarness(t)
	ctx := t.Context()
	projectID := h.project(t)
	const n = 2000

	type writer interface {
		WriteAuditIntents(context.Context, []platev.Event) error
		CorrelationID() string
	}
	var record platev.Event
	var correlation string
	require.NoError(t, h.pdb.ApplyPush(ctx, func(tx store.PushApplier) error {
		w := tx.(writer)
		correlation = w.CorrelationID()
		if err := tx.StoreBlocksForItem(ctx, projectID, "main", "doc.json", manyBlocks("b", n)); err != nil {
			return err
		}
		record = auditoutbox.Stamp(platev.Event{
			Type: platev.EventReviewPushDecided, Source: "sync-worker", ProjectID: projectID,
			Actor: "u-pusher", ResourceType: "locale", ResourceID: "fr",
			Data: map[string]string{
				"locale": "fr", "stream": "main", "via": "push", "decided": strconv.Itoa(n),
				"decisions": fmt.Sprintf(`{"translated":%d}`, n), "correlation_id": correlation,
			},
		})
		return w.WriteAuditIntents(ctx, []platev.Event{record})
	}))
	assert.Equal(t, n, h.count(t, `SELECT COUNT(*) FROM change_log WHERE correlation_id = $1`, correlation),
		"the change log holds the push's per-block detail")

	// The bus delivers the record once the push has committed.
	require.NoError(t, h.al.handleEvent(record))
	assert.Equal(t, 1, projectAuditRows(t, h, projectID), "one audit record for the push")
	assert.Equal(t, 0, h.intents(t))
	v, err := h.al.VerifyChain(ctx, projectID)
	require.NoError(t, err)
	assert.True(t, v.Valid, "%+v", v)

	// Old enough for the gap report to judge, and named by the record.
	_, err = h.db.ExecContext(ctx,
		`UPDATE change_log SET logged_at = NOW() - INTERVAL '1 hour' WHERE correlation_id = $1`, correlation)
	require.NoError(t, err)
	rep, err := h.al.GapReport(ctx, AuditGapQuery{})
	require.NoError(t, err)
	for _, cs := range rep.UnrecordedChangeSets {
		assert.NotEqual(t, correlation, cs.CorrelationID, "the push's record names its change set")
	}
	assert.Empty(t, rep.BrokenChains)
}

// A server-side write of many blocks through the event store records one
// audit row per batch of blockEventBatch blocks, and the chain verifies.
func TestAudit_BlockWriteIsOneRecordPerBatch(t *testing.T) {
	h := newOutboxHarness(t)
	ctx := t.Context()
	projectID := h.project(t)
	const n = 2*blockEventBatch + 1

	// The bus loses every publish, so the relay appends what the write staged.
	es := NewEventEmittingStore(h.pdb, &lostBus{})
	require.NoError(t, es.StoreBlocksForItem(ctx, projectID, "main", "doc.json", manyBlocks("w", n)))
	assert.Equal(t, 3, h.intents(t), "one intent per batch")

	relayed, err := h.relay.RelayOnce(ctx)
	require.NoError(t, err)
	assert.Equal(t, 3, relayed)
	assert.Equal(t, 3, projectAuditRows(t, h, projectID))
	v, err := h.al.VerifyChain(ctx, projectID)
	require.NoError(t, err)
	assert.True(t, v.Valid, "%+v", v)
}
