package jobs

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/stretchr/testify/require"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// voicePush stages a push carrying the voice profile of the collection docs,
// with a description of its own so each push writes it.
func voicePush(t *testing.T, e *partsEnv, jobID, description string) func() error {
	t.Helper()
	profile, err := json.Marshal(&coreprofile.VoiceProfile{
		ID: "acme-voice", Name: "Acme Voice", Description: description,
	})
	require.NoError(t, err)
	entry := contextEntry("docs", map[string]string{"product": "kapi"}, "", "Acme Voice", profile)
	contexts, err := json.Marshal([]*pb.SyncContextEntry{entry})
	require.NoError(t, err)
	return e.stagePush(t, jobID, "Hello "+description, map[string]any{
		"contexts": json.RawMessage(contexts),
	})
}

// A push carrying a voice profile waits for its stream before it takes the
// workspace's context lock. While another transaction holds the stream, the
// push holds nothing the workspace's other writers wait for.
func TestPush_AVoicePushTakesItsStreamFirst(t *testing.T) {
	e := newPartsEnv(t)
	require.NoError(t, e.push(t, "job-bind", map[string]any{
		"context_objects": []apiclient.ContextObjectWire{{Name: partsSegment, Data: partsSegmentData}},
		"context_key":     "prj_parts",
	}))
	ctx := t.Context()
	stream, err := e.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = stream.Rollback() }()
	_, err = stream.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"stream-writes:"+partsProject+":main")
	require.NoError(t, err)

	run := voicePush(t, e, "job-voice", "held")
	done := make(chan error, 1)
	go func() { done <- run() }()
	require.Eventually(t, func() bool {
		var waiting int
		require.NoError(t, e.db.QueryRowContext(ctx,
			`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted`).Scan(&waiting))
		return waiting > 0
	}, 30*time.Second, 10*time.Millisecond, "the voice push waits for the stream")

	other, err := e.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	var free bool
	require.NoError(t, other.QueryRowContext(ctx,
		`SELECT pg_try_advisory_xact_lock(hashtextextended('context_workspace:' || $1, 0))`, partsWorkspace).Scan(&free))
	require.NoError(t, other.Rollback())
	assert.True(t, free, "the waiting push holds the workspace's context lock")

	require.NoError(t, stream.Rollback())
	require.NoError(t, <-done)
}

// Two pushes to one stream, run at once: one carries a voice profile, which
// takes the workspace's context lock when its write is recorded, and the
// other carries ledger operations, which take it after the content's writes.
// Each push takes the stream's lock first, so neither holds a lock the other
// waits for while it waits for one the other holds.
func TestPush_VoiceAndLedgerPushesToOneStreamDoNotDeadlock(t *testing.T) {
	e := newPartsEnv(t)
	require.NoError(t, e.push(t, "job-bind", map[string]any{
		"context_objects": []apiclient.ContextObjectWire{{Name: partsSegment, Data: partsSegmentData}},
		"context_key":     "prj_parts",
	}))
	at := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	for round := range 15 {
		voice := voicePush(t, e, fmt.Sprint("job-voice-", round), fmt.Sprint("round ", round))

		at = at.Add(time.Minute)
		op := workspace.Op{
			ID: workspace.NewOpID(at, ""), Project: "prj_parts", Kind: "context.observe", At: at,
			Payload: []byte(`{"actor":{"kind":"agent","name":"claude","session":"s1"}}`),
		}
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		ledger := e.stagePush(t, fmt.Sprint("job-ledger-", round), fmt.Sprint("Hi ", round), map[string]any{
			"context_objects": []apiclient.ContextObjectWire{{Name: workspace.SegmentName("w1", op.ID), Data: data}},
			"context_key":     "prj_parts",
		})

		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, run := range []func() error{voice, ledger} {
			wg.Go(func() { errs[i] = run() })
		}
		wg.Wait()
		require.NoError(t, errs[0], "round %d: the push with a voice profile", round)
		require.NoError(t, errs[1], "round %d: the push with ledger operations", round)
	}
}
