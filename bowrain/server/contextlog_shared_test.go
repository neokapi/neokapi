package server

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/workspace"
)

// sharedLogProject is a project whose log holds n segments of ops operations
// each, with a payload of payload bytes, written straight to the store.
func sharedLogProject(tb testing.TB, n, ops, payload int) (*sqlitestore.SQLiteStore, string, workspace.ProjectKey) {
	tb.Helper()
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(tb, "content.db"))
	require.NoError(tb, err)
	tb.Cleanup(func() { _ = cs.Close() })
	p := &platstore.Project{Name: "log", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: "ws", Properties: map[string]string{}}
	require.NoError(tb, cs.CreateProject(tb.Context(), p))
	const key = workspace.ProjectKey("site")
	_, err = cs.BindContextKey(tb.Context(), p.ID, string(key))
	require.NoError(tb, err)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	body := `{"note":"` + strings.Repeat("x", payload) + `"}`
	for i := range n {
		var seg []workspace.Op
		for range ops {
			at = at.Add(time.Millisecond)
			seg = append(seg, workspace.Op{ID: workspace.NewOpID(at, ""), Project: key, Kind: "context.observe", Payload: []byte(body), At: at})
		}
		data, err := workspace.EncodeSegment(seg)
		require.NoError(tb, err)
		obj := platstore.ContextObject{Name: workspace.SegmentName(fmt.Sprintf("w%03d", i), seg[0].ID), Data: data}
		require.NoError(tb, cs.PutContextObjects(tb.Context(), p.ID, platstore.Pusher{UserID: "u1"}, []platstore.ContextObject{obj}))
	}
	return cs, p.ID, key
}

// The context ledger and admission read one project's log from one decoded
// copy: an operation each returns carries the same payload bytes.
func TestContextLog_LedgerAndAdmissionShareOneDecodedLog(t *testing.T) {
	cs, pid, key := sharedLogProject(t, 4, 3, 20)
	s := &Server{ContentStore: cs}

	_, ops, _, err := s.contextLogs.project(pid).readPushers(t.Context(), cs, pid)
	require.NoError(t, err)
	entries, err := admission.ReadProjectLog(t.Context(), cs, pid, key)
	require.NoError(t, err)
	require.Len(t, ops, 12)
	require.Len(t, entries, 12)

	byID := map[string]workspace.Op{}
	for _, op := range ops {
		byID[op.ID] = op
	}
	for _, e := range entries {
		op, ok := byID[e.Op.ID]
		require.True(t, ok, e.Op.ID)
		assert.Same(t, &op.Payload[0], &e.Op.Payload[0], "operation %s is decoded once", e.Op.ID)
	}
}

// When the shared cache drops a segment of a project, the project's merged
// log goes with it, and the next reading builds it again.
func TestContextLog_DroppedSegmentDropsTheMergedLog(t *testing.T) {
	cs, pid, _ := sharedLogProject(t, 2, 2, 20)
	s := &Server{ContentStore: cs}
	first := s.contextLogs.project(pid)
	_, _, _, err := first.readPushers(t.Context(), cs, pid)
	require.NoError(t, err)
	require.Same(t, first, s.contextLogs.project(pid), "the merged log is kept between readings")

	s.contextLogs.forget(pid)
	again := s.contextLogs.project(pid)
	assert.NotSame(t, first, again, "a forgotten project's merge is built again")
	_, ops, _, err := again.readPushers(t.Context(), cs, pid)
	require.NoError(t, err)
	assert.Len(t, ops, 4)
}

// BenchmarkContextLog_RetainedHeap reports the heap a project's log retains
// once the context ledger and admission have both read it, against the bytes
// of its segments.
func BenchmarkContextLog_RetainedHeap(b *testing.B) {
	cs, pid, key := sharedLogProject(b, 40, 50, 4000)
	versions, err := cs.ContextObjectVersions(b.Context(), pid, workspace.RemoteLogDir)
	require.NoError(b, err)
	var raw int64
	for name := range versions {
		obj, err := cs.GetContextObject(b.Context(), pid, name)
		require.NoError(b, err)
		raw += int64(len(obj.Data))
	}
	heap := func() int64 {
		runtime.GC()
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return int64(ms.HeapAlloc)
	}
	var grown int64
	for b.Loop() {
		b.StopTimer()
		s := &Server{ContentStore: cs}
		before := heap()
		b.StartTimer()
		_, _, _, err := s.contextLogs.project(pid).readPushers(b.Context(), cs, pid)
		require.NoError(b, err)
		_, err = admission.ReadProjectLog(b.Context(), cs, pid, key)
		require.NoError(b, err)
		b.StopTimer()
		grown = heap() - before
		runtime.KeepAlive(s)
		b.StartTimer()
	}
	b.ReportMetric(float64(raw)/1e6, "log-MB")
	b.ReportMetric(float64(grown)/1e6, "retained-MB")
}
