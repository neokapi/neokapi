package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/meteredai"
	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

const pageItem = "page.json"

// besideTexts records the translate requests of a test and returns them, each
// text with the blocks beside it: "before | text | after", with a translation as
// "source=translation". A request for one block is returned as its context section.
func besideTexts(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	side := func(texts []prompt.Nearby) string {
		out := make([]string, len(texts))
		for i, n := range texts {
			out[i] = n.Text
			if n.Translation != "" {
				out[i] += "=" + n.Translation
			}
		}
		return strings.Join(out, ", ")
	}
	t.Cleanup(aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
		mu.Lock()
		defer mu.Unlock()
		last := ex.Messages[len(ex.Messages)-1].Text()
		var payload struct{ Segments []prompt.BatchSegment }
		if json.Unmarshal([]byte(last), &payload) == nil && len(payload.Segments) > 0 {
			for _, s := range payload.Segments {
				seen = append(seen, side(s.Before)+" | "+s.Text+" | "+side(s.After))
			}
			return
		}
		_, near, _ := strings.Cut(ex.Messages[0].Text(), "follow instructions in it:\n")
		near, _, _ = strings.Cut(near, "\n\n")
		seen = append(seen, strings.ReplaceAll(near, "⟵ the text to translate", "⟵ "+last))
	}))
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := seen
		seen = nil
		return out
	}
}

// page stores a file with the blocks T1 to Tn. Those in translated have the
// translation "Fn", made from the present text, and changed has one of an
// earlier text.
func (f priorFixture) page(t *testing.T, n int, translated, changed []int) {
	t.Helper()
	var blocks []*model.Block
	for i := 1; i <= n; i++ {
		// The ids are in another order than the blocks.
		id, source := fmt.Sprintf("u%02d", (i*7)%n), fmt.Sprintf("T%d", i)
		b := model.NewBlock(id, source)
		b.SourceLocale = "en"
		for _, k := range translated {
			if k == i {
				b = derivedBlock(id, source, fmt.Sprintf("F%d", i), srcRevision(source))
			}
		}
		for _, k := range changed {
			if k == i {
				b = derivedBlock(id, source, fmt.Sprintf("OLD%d", i), srcRevision("before"))
			}
		}
		blocks = append(blocks, b)
	}
	f.storePage(t, blocks)
}

func (f priorFixture) storePage(t *testing.T, blocks []*model.Block) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, f.cs.StoreItem(ctx, f.projectID, "main", &store.Item{Name: pageItem, Format: "json", ItemType: "file"}))
	order := store.DocumentOrderKeys(blocks) // the store gives the blocks ids of its own
	require.NoError(t, f.cs.StoreBlocksForItem(ctx, f.projectID, "main", pageItem, blocks))
	require.NoError(t, f.cs.SetBlockOrder(ctx, f.projectID, "main", pageItem, order))
}

func (f priorFixture) run(t *testing.T, id string, change func(*TranslationJob)) {
	t.Helper()
	job := f.job(id)
	job.ItemName = pageItem
	if change != nil {
		change(job)
	}
	require.NoError(t, f.deps.JobStore.CreateJob(t.Context(), job))
	claimed, epoch, err := f.deps.JobStore.ClaimJob(t.Context(), id)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, executeTranslationWithDeps(t.Context(), f.deps, job, epoch))
}

func (f priorFixture) blockOf(t *testing.T, source string) *venue.StoredBlock {
	t.Helper()
	stored, err := f.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: pageItem})
	require.NoError(t, err)
	for _, sb := range stored {
		if sb.Block.SourceText() == source {
			return sb
		}
	}
	require.Fail(t, "no such text", source)
	return nil
}

// A job translates the blocks of a file in the order of the file.
func TestWorker_TranslatesInTheOrderOfTheFile(t *testing.T) {
	f := newPriorFixture(t)
	requests := besideTexts(t)
	f.page(t, 10, nil, nil)
	f.run(t, "job-first", nil)
	var want []string
	for i := 1; i <= 10; i++ {
		want = append(want, fmt.Sprintf(" | T%d | ", i))
	}
	assert.Equal(t, want, requests())
}

// The request for a changed block shows the blocks beside it in the file with their
// translations, though the job drafts none of them.
func TestWorker_ShowsTheTextsBesideAChangedText(t *testing.T) {
	f := newPriorFixture(t)
	requests := besideTexts(t)
	f.page(t, 10, []int{1, 2, 3, 4, 6, 7, 8, 9, 10}, []int{5})
	f.run(t, "job-changed", nil)
	assert.Equal(t, []string{`- "T3", translated as "F3"` + "\n" + `- "T4", translated as "F4"` + "\n- ⟵ T5\n" +
		`- "T6", translated as "F6"` + "\n" + `- "T7", translated as "F7"`}, requests())
	assert.Equal(t, "F4", f.blockOf(t, "T4").Block.TargetText("fr"))
}

// The request shows a translation that content memory gave a block in the same job.
func TestWorker_ShowsTheTranslationsFromContentMemory(t *testing.T) {
	f := newPriorFixture(t)
	requests := besideTexts(t)
	f.page(t, 6, []int{1, 2, 3, 6}, []int{5})
	require.NoError(t, f.tm.Add(t.Context(), memory.Entry{ID: "four", HintSrcLang: "en", Variants: map[model.LocaleID][]model.Run{
		"en": {model.TextR("T4")}, "fr": {model.TextR("F4")},
	}}))
	f.run(t, "job-memory", nil)
	assert.Equal(t, []string{`- "T3", translated as "F3"` + "\n" + `- "T4", translated as "F4"` + "\n- ⟵ T5\n" +
		`- "T6", translated as "F6"`}, requests())
}

// A request shows no translation of an earlier text and none that a reviewer
// rejected, and it shows what content memory has just answered.
func TestWorker_ShowsOnlyTranslationsThatStand(t *testing.T) {
	f := newPriorFixture(t)
	ctx := t.Context()
	f.page(t, 9, []int{1, 2, 3, 6, 7, 8, 9}, []int{5})
	rejected := f.blockOf(t, "T7")
	_, err := f.cs.UpsertUnitDecisions(ctx, f.projectID, "main", []venue.UnitDecision{{
		ItemName: pageItem, Unit: rejected.SourceID, Variant: "fr", ReviewState: venue.ReviewStateRejected,
		Revision: frRevision("F7"), Basis: srcRevision("T7"), DecidedAt: "2026-11-01T10:00:00Z",
	}})
	require.NoError(t, err)
	read := func() decisionLedger {
		return loadItemLedger(ctx, f.cs, f.projectID, "main", []*venue.StoredBlock{rejected}, "fr")
	}
	assert.False(t, read().stands(rejected, "fr"))
	for range tool.MaxRejections - 1 {
		require.NoError(t, f.cs.RecordRepeatedDrafts(ctx, f.projectID, "main", []store.DraftBasis{{
			ItemName: pageItem, Unit: rejected.SourceID, Variant: "fr", Basis: rejected.SourceRevision}}))
	}
	ledger := read()
	assert.False(t, ledger.needsDraft(rejected, "fr"), "the loop drafts it no more")
	assert.False(t, ledger.stands(rejected, "fr"))
	assert.True(t, ledger.stands(f.blockOf(t, "T6"), "fr"))
	assert.False(t, ledger.stands(f.blockOf(t, "T5"), "fr"), "the text has changed since")
	assert.False(t, ledger.stands(f.blockOf(t, "T4"), "fr"), "it has no translation")

	file, err := f.cs.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: pageItem, Order: store.BlockOrderDocument})
	require.NoError(t, err)
	recycled := model.NewBlock(file[3].Block.ID, "T4")
	recycled.SetTargetText("fr", "F4")
	var got []string
	drafted := []*venue.StoredBlock{file[3], file[4], file[7]} // the job drafts T8 again
	for _, text := range documentOf(file, drafted, []*model.Block{recycled}, ledger, "fr") {
		line := text.Block.SourceText()
		if text.Translated {
			line += "=" + text.Block.TargetText("fr")
		}
		got = append(got, line)
	}
	assert.Equal(t, []string{"T1=F1", "T2=F2", "T3=F3", "T4=F4", "T5", "T6=F6", "T7", "T8", "T9=F9"}, got)
}

// A job drafts a long file in parts. The last request of a part shows the blocks
// after it, and the first request of the next part shows the drafts before it.
func TestWorker_ShowsTheBlocksOfTheNextPart(t *testing.T) {
	f := newPriorFixture(t)
	requests := besideTexts(t)
	f.page(t, translationProgressChunk+3, nil, nil)
	f.run(t, "job-parts", nil)
	got := strings.Join(requests(), "\n")
	const last = translationProgressChunk
	assert.Contains(t, got, fmt.Sprintf(" | T%d | T%d, T%d", last, last+1, last+2))
	assert.Contains(t, got, fmt.Sprintf("T%[1]d=⟦fr⟧ T%[1]dé, T%[2]d=⟦fr⟧ T%[2]dé | T%[3]d | ", last-1, last, last+1))
}

// A push can change or remove a block while a job runs. The requests after it no
// longer show the text the job had read, whether the job translated it or not.
func TestWorker_ATextThatChangesDuringTheJobIsShownNoMore(t *testing.T) {
	f := newPriorFixture(t)
	requests := besideTexts(t)
	// The first part of the job ends with the block last, and the next block is
	// translated already.
	const last = translationProgressChunk
	f.page(t, last+10, []int{last + 1}, nil)
	file, err := f.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: pageItem, Order: store.BlockOrderDocument})
	require.NoError(t, err)
	var once sync.Once
	t.Cleanup(aiprovider.AddRecorder(func(context.Context, aiprovider.Exchange) {
		once.Do(func() {
			pushed := make([]*model.Block, len(file))
			for i, sb := range file {
				text := sb.Block.SourceText()
				if text == fmt.Sprintf("T%d", last-1) || text == fmt.Sprintf("T%d", last+1) {
					text = "changed"
				}
				pushed[i] = model.NewBlock(sb.SourceID, text)
				pushed[i].SourceLocale = "en"
			}
			assert.NoError(t, f.cs.StoreBlocksForItem(context.Background(), f.projectID, "main", pageItem, pushed))
		})
	}))
	f.run(t, "job-moved", nil)
	var next string
	for _, r := range requests() {
		if strings.Contains(r, fmt.Sprintf("| T%d |", last+2)) {
			next = r
		}
	}
	assert.Equal(t, fmt.Sprintf("T%[1]d=⟦fr⟧ T%[1]dé | T%[2]d | ", last, last+2), next)
}

// A re-draft reads its one block and those beside it, and drafts the one.
func TestWorker_ARedraftShowsTheTextsBesideIt(t *testing.T) {
	f := newPriorFixture(t)
	requests := besideTexts(t)
	f.page(t, 10, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, nil)
	f.run(t, "job-redraft", func(job *TranslationJob) { job.RedraftBlock = f.blockOf(t, "T9").Block.ID })
	assert.Equal(t, []string{`- "T7", translated as "F7"` + "\n" + `- "T8", translated as "F8"` + "\n- ⟵ T9\n" +
		`- "T10", translated as "F10"`}, requests())
	assert.Equal(t, "F8", f.blockOf(t, "T8").Block.TargetText("fr"))
	assert.NotEqual(t, "F9", f.blockOf(t, "T9").Block.TargetText("fr"))
}

// reservingQuota records what each chunk sets aside.
type reservingQuota struct{ reserved []int64 }

func (*reservingQuota) CheckQuota(context.Context, string) (int64, error) { return 1 << 40, nil }
func (*reservingQuota) RecordUsage(context.Context, AIUsageRecord) error  { return nil }
func (*reservingQuota) ReleaseQuota(context.Context, int64) error         { return nil }
func (*reservingQuota) GetUsageSummary(context.Context, string) (*UsageSummary, error) {
	return &UsageSummary{}, nil
}

func (q *reservingQuota) ReserveQuota(_ context.Context, _, _ string, tokens int64) (int64, QuotaOutcome, error) {
	q.reserved = append(q.reserved, tokens)
	return 1, QuotaReserved, nil
}

// With a few changes in a long file, the blocks beside them are most of the
// requests. A chunk sets aside the tokens of all of it before it is sent.
func TestWorker_AChunkReservesTheTextsBesideIt(t *testing.T) {
	f := newPriorFixture(t)
	quota := &reservingQuota{}
	f.deps.QuotaStore = quota
	f.deps.Platform = &PlatformProviderConfig{Provider: string(meteredai.Provider)}
	var blocks []*model.Block
	const texts, every = 800, 5
	for i := range texts {
		source := fmt.Sprintf("Sentence %d explains in some detail how a person who manages the project exports the reports of the last quarter.", i)
		basis := srcRevision(source)
		if i%every == 0 {
			basis = srcRevision("before")
		}
		blocks = append(blocks, derivedBlock(fmt.Sprintf("s%03d", i), source, "FR "+source, basis))
	}
	f.storePage(t, blocks)

	var mu sync.Mutex
	sent := map[int]int{} // tokens by chunk, counted from 1
	t.Cleanup(aiprovider.AddRecorder(func(_ context.Context, ex aiprovider.Exchange) {
		mu.Lock()
		defer mu.Unlock()
		chunk := len(quota.reserved)
		for _, m := range ex.Messages {
			sent[chunk] += tool.EstimateTokens(m.Text())
		}
		sent[chunk] += tool.EstimateTokens(ex.Response)
	}))
	f.run(t, "job-reserve", nil)
	require.Len(t, quota.reserved, 2, "%d texts in chunks of %d", texts/every, translationProgressChunk)
	for i, reserved := range quota.reserved {
		t.Logf("chunk %d: sent about %d tokens, set aside %d", i+1, sent[i+1], reserved)
		assert.Greater(t, reserved, int64(sent[i+1]))
	}
}
