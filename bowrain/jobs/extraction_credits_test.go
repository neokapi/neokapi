package jobs

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
)

// The fake model reads ten blocks in a request and reports 15 tokens for it, so a
// chunk of 50 blocks costs 75 credits.
const chunkCost = 75

// newCreditScanHarness is a scanHarness whose workspace has credits.
func newCreditScanHarness(t *testing.T, blocks int, credits int64) (*scanHarness, *billing.PgBillingStore) {
	t.Helper()
	h := newScanHarness(t, blocks)
	ledger, err := billing.NewPgBillingStore(h.db(t))
	require.NoError(t, err)
	require.NoError(t, ledger.GrantCredits(t.Context(), "ws-1", credits, billing.SourcePurchased))
	h.deps.BillingHooks = &billing.UsageHooks{Store: ledger}
	return h, ledger
}

func (h *scanHarness) db(t *testing.T) *storage.PgDB {
	t.Helper()
	js, ok := h.jobs.(*extractionJobStore)
	require.True(t, ok)
	return js.db
}

func (h *scanHarness) balance(t *testing.T) int64 {
	t.Helper()
	left, err := h.deps.BillingHooks.Store.CheckCredits(t.Context(), "ws-1")
	require.NoError(t, err)
	return left
}

// waiting is how many files of the project wait for credits, as the app shows it.
func (h *scanHarness) waiting(t *testing.T) int {
	t.Helper()
	held, ok := h.jobs.(HeldExtractionStore)
	require.True(t, ok)
	files, err := held.FilesWaitingForCredits(t.Context(), []string{h.projectID, "another-project"})
	require.NoError(t, err)
	assert.NotContains(t, files, "another-project")
	return files[h.projectID]
}

func (h *scanHarness) assertReadOnce(t *testing.T) {
	t.Helper()
	h.model.mu.Lock()
	defer h.model.mu.Unlock()
	for blockID, count := range h.model.perBlock {
		assert.Equal(t, 1, count, "block %s was read more than once", blockID)
	}
}

func assertNothingReserved(t *testing.T, db *storage.PgDB) {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM credit_reservations`).Scan(&n))
	assert.Zero(t, n, "credits stay reserved")
}

// A long file of a workspace with few credits is read until they are used up. What
// was read is kept, the file waits, and the rest is read when there are credits.
func TestExtractionCredits_LongFileWaitsAndGoesOn(t *testing.T) {
	h, ledger := newCreditScanHarness(t, 120, 100)
	job := h.request(t, "push-1")
	require.NoError(t, h.queue.Enqueue(t.Context(), job.ID))
	h.run(t)
	assert.Equal(t, 100, h.sent(), "two chunks, then the credits are used up")
	assert.Equal(t, int64(100-2*chunkCost), h.balance(t))
	assert.Equal(t, map[ExtractionJobStatus]int{ExtractionStatusCompleted: 1, ExtractionStatusHeld: 1}, h.statuses(t))
	assert.Equal(t, 1, h.waiting(t))
	assertNothingReserved(t, h.db(t))

	releaser := NewHeldExtractionReleaser(h.jobs, h.quota, h.deps.BillingHooks, nil, h.queue, 0)
	n, err := releaser.ReleaseOnce(t.Context())
	require.NoError(t, err)
	assert.Zero(t, n, "there are no credits yet")
	assert.Equal(t, 1, h.waiting(t))

	require.NoError(t, ledger.GrantCredits(t.Context(), "ws-1", 1000, billing.SourcePurchased))
	n, err = releaser.ReleaseWorkspace(t.Context(), "ws-1")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	h.run(t)
	assert.Equal(t, 120, h.sent(), "only the rest is read")
	h.assertReadOnce(t)
	assert.Equal(t, int64(1100-12*15), h.balance(t))
	assert.Zero(t, h.waiting(t))
	assertNothingReserved(t, h.db(t))
}

// Ten files that are read at once use the credits that are there, and go past them
// by less than one chunk. The other files wait.
func TestExtractionCredits_TenFilesAtOnce(t *testing.T) {
	const files = 10
	h, ledger := newCreditScanHarness(t, 0, 100)
	h.deps.Platform.BaseURL = slowed(t, h.deps.Platform.BaseURL)
	for f := range files {
		blocks := make([]*model.Block, 0, 50)
		for i := range 50 {
			b := &model.Block{ID: fmt.Sprintf("f%d-b%02d", f, i), Translatable: true}
			b.SetSourceText(fmt.Sprintf("Acme widget %d of file %d.", i, f))
			blocks = append(blocks, b)
		}
		item := fmt.Sprintf("file-%d.json", f)
		require.NoError(t, h.content.StoreBlocksForItem(t.Context(), h.projectID, "main", item, blocks))
		require.NoError(t, h.jobs.CreateExtractionJob(t.Context(), &ExtractionJob{
			ID: item, WorkspaceSlug: scanWorkspace, WorkspaceID: "ws-1", ProjectID: h.projectID,
			ItemName: item, Locale: "en", PushID: "push-1", Status: ExtractionStatusQueued,
		}))
	}

	var wg sync.WaitGroup
	for f := range files {
		wg.Go(func() {
			assert.NoError(t, processExtractionJob(t.Context(), h.deps, fmt.Sprintf("file-%d.json", f)))
		})
	}
	wg.Wait()
	assert.Equal(t, int64(100-2*chunkCost), h.balance(t))
	assert.Equal(t, 100, h.sent())
	assert.Equal(t, files-2, h.waiting(t))
	assertNothingReserved(t, h.db(t))

	require.NoError(t, ledger.GrantCredits(t.Context(), "ws-1", 10_000, billing.SourcePurchased))
	releaser := NewHeldExtractionReleaser(h.jobs, h.quota, h.deps.BillingHooks, nil, h.queue, 0)
	n, err := releaser.ReleaseWorkspace(t.Context(), "ws-1")
	require.NoError(t, err)
	assert.Equal(t, files-2, n)
	h.run(t)
	assert.Equal(t, 500, h.sent())
	h.assertReadOnce(t)
	assert.Equal(t, int64(10_100-files*chunkCost), h.balance(t))
	assert.Zero(t, h.waiting(t))
}

// A worker that stopped after it reserved credits, and before or after it charged
// them, leaves the reservation. The next run of the job takes its place, and the
// chunk is charged once.
func TestExtractionCredits_WorkerThatDied(t *testing.T) {
	for _, charged := range []bool{false, true} {
		t.Run(fmt.Sprintf("charged=%v", charged), func(t *testing.T) {
			h, ledger := newCreditScanHarness(t, 50, 1000)
			job := h.request(t, "push-1")
			_, outcome, err := ledger.ReserveCredits(t.Context(), "ws-1", job.ID, 1000)
			require.NoError(t, err)
			require.Equal(t, billing.CreditsReserved, outcome)
			if charged {
				blocks, err := h.content.GetBlocks(t.Context(), store.BlockQuery{ProjectID: h.projectID, Stream: "main", ItemName: "en.json"})
				require.NoError(t, err)
				require.NoError(t, ledger.DeductCredits(t.Context(), "ws-1", chunkCost, billingOpExtraction, chunkBillingRef(job.ID, blocks, 0)))
			}
			require.NoError(t, processExtractionJob(t.Context(), h.deps, job.ID))
			assert.Equal(t, 50, h.sent())
			assert.Equal(t, int64(1000-chunkCost), h.balance(t))
			assertNothingReserved(t, h.db(t))
		})
	}
}

// A chunk that fails ends the job. The chunks before it are kept and charged, and
// the next attempt reads the rest.
func TestExtractionCredits_FailedChunkKeepsWhatWasRead(t *testing.T) {
	h, _ := newCreditScanHarness(t, 100, 1000)
	good := h.deps.Platform.BaseURL
	h.deps.Platform.BaseURL = failingAfter(t, good, 5)
	job := h.request(t, "push-1")
	require.Error(t, processExtractionJob(t.Context(), h.deps, job.ID))
	assert.Equal(t, int64(1000-chunkCost), h.balance(t))
	assertNothingReserved(t, h.db(t))

	h.deps.Platform.BaseURL = good
	again := h.request(t, "push-2")
	require.NoError(t, processExtractionJob(t.Context(), h.deps, again.ID))
	assert.Equal(t, 100, h.sent())
	h.assertReadOnce(t)
	assert.Equal(t, int64(1000-2*chunkCost), h.balance(t))
}

// A chunk that panics is charged for the calls before the panic, and leaves no
// reservation.
func TestExtractionCredits_PanicReleasesTheCredits(t *testing.T) {
	h, _ := newCreditScanHarness(t, 100, 1000)
	h.deps.Platform = &PlatformProviderConfig{Provider: string(panicProviderID)}
	h.rewriteBlock(t, 100, 30, "Acme widget "+panicMarker)
	job := h.request(t, "push-1")
	require.True(t, panicked(processExtractionJob(t.Context(), h.deps, job.ID)))
	assert.Less(t, h.balance(t), int64(1000))
	assertNothingReserved(t, h.db(t))
}

// An AI key of the workspace's own needs no credits, so the files that wait for them
// are read with it.
func TestExtractionCredits_OwnKeyReadsWaitingFiles(t *testing.T) {
	h, ledger := newCreditScanHarness(t, 10, 10)
	require.NoError(t, ledger.DeductCredits(t.Context(), "ws-1", 10, "ai_translation", "other-work"))
	job := h.request(t, "push-1")
	require.NoError(t, processExtractionJob(t.Context(), h.deps, job.ID))
	assert.Zero(t, h.sent())
	assert.Equal(t, 1, h.waiting(t))

	providers := &fakeProviderResolver{err: bstore.ErrProviderConfigNotFound}
	releaser := NewHeldExtractionReleaser(h.jobs, h.quota, h.deps.BillingHooks, providers, h.queue, 0)
	n, err := releaser.ReleaseWorkspace(t.Context(), "ws-1")
	require.NoError(t, err)
	assert.Zero(t, n)

	providers.err = nil
	providers.cfg = bstore.ProviderConfig{Type: "openai", Model: "test-model", BaseURL: h.deps.Platform.BaseURL, APIKey: "k"}
	h.deps.ProviderStore = providers
	n, err = releaser.ReleaseWorkspace(t.Context(), "ws-1")
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	h.run(t)
	assert.Equal(t, 10, h.sent())
	assert.Zero(t, h.balance(t), "an own key takes no credits")
	assert.Zero(t, h.waiting(t))
}

// A file that waits for the usage limit is not one that waits for credits.
func TestExtractionCredits_OtherHeldFilesAreNotCounted(t *testing.T) {
	h, _ := newCreditScanHarness(t, 10, 1000)
	held, ok := h.jobs.(HeldExtractionStore)
	require.True(t, ok)
	job := h.request(t, "push-1")
	for _, tc := range []struct {
		waitsFor string
		added    bool
		waiting  int
	}{{"", true, 0}, {WaitsForCredits, false, 1}, {"", false, 0}} {
		file := *job
		file.ID, file.WaitsFor = "held-"+tc.waitsFor+strconv.FormatBool(tc.added), tc.waitsFor
		added, err := held.HoldExtractionJob(t.Context(), &file)
		require.NoError(t, err)
		assert.Equal(t, tc.added, added)
		assert.Equal(t, tc.waiting, h.waiting(t))
	}
}

// proxied passes the requests of the AI client on to the fake model, after before.
func proxied(t *testing.T, target string, before func(w http.ResponseWriter) bool) string {
	t.Helper()
	to, err := url.Parse(target)
	require.NoError(t, err)
	proxy := httputil.NewSingleHostReverseProxy(to)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if before(w) {
			proxy.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// slowed is the fake model with the time a real one takes, so files that are read at
// once overlap.
func slowed(t *testing.T, target string) string {
	return proxied(t, target, func(http.ResponseWriter) bool {
		time.Sleep(50 * time.Millisecond)
		return true
	})
}

// failingAfter is the fake model that rejects every request after the first n.
func failingAfter(t *testing.T, target string, n int) string {
	var mu sync.Mutex
	return proxied(t, target, func(w http.ResponseWriter) bool {
		mu.Lock()
		defer mu.Unlock()
		if n--; n >= 0 {
			return true
		}
		http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
		return false
	})
}
