package jobs

import (
	"context"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	fwmemory "github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lookupCountingMemory counts the lookups a content memory answers.
type lookupCountingMemory struct {
	fwmemory.Store
	lookups int
}

func (m *lookupCountingMemory) Lookup(ctx context.Context, source *model.Block, src, tgt model.LocaleID, opts fwmemory.LookupOptions) ([]fwmemory.Match, error) {
	m.lookups++
	return m.Store.Lookup(ctx, source, src, tgt, opts)
}

func (m *lookupCountingMemory) LookupText(ctx context.Context, source string, src, tgt model.LocaleID, opts fwmemory.LookupOptions) ([]fwmemory.Match, error) {
	m.lookups++
	return m.Store.LookupText(ctx, source, src, tgt, opts)
}

// A content memory holding nothing in the target language fills nothing, so
// the estimate prices the pending work as AI without a lookup per block. A
// memory that holds the pair is asked, and its answer counts.
func TestEstimateConvergence_SkipsLookupsTheMemoryCannotAnswer(t *testing.T) {
	f := newBasisFixture(t)
	ctx := t.Context()
	proj, err := f.cs.GetProject(ctx, f.projectID)
	require.NoError(t, err)

	other := fwmemory.NewInMemoryStore()
	require.NoError(t, other.Add(ctx, fwmemory.Entry{
		ID: "de-only",
		Variants: map[model.LocaleID][]model.Run{
			"en": {{Text: &model.TextRun{Text: basisStaleSource}}},
			"de": {{Text: &model.TextRun{Text: "Farbauswahl"}}},
		},
		HintSrcLang: "en",
	}))
	counting := &lookupCountingMemory{Store: other}
	est, err := EstimateConvergence(ctx, f.cs, counting, nil, proj)
	require.NoError(t, err)
	require.Len(t, est.Locales, 1)
	assert.Equal(t, 1, est.Locales[0].ViaAI)
	assert.Zero(t, est.Locales[0].ViaMemory)
	assert.Zero(t, counting.lookups, "no entry carries French, so no block is looked up")

	paired := fwmemory.NewInMemoryStore()
	seedMemoryEntry(t, paired, basisStaleSource, "Sélecteur de couleurs")
	counting = &lookupCountingMemory{Store: paired}
	est, err = EstimateConvergence(ctx, f.cs, counting, nil, proj)
	require.NoError(t, err)
	require.Len(t, est.Locales, 1)
	assert.Equal(t, 1, est.Locales[0].ViaMemory, "the memory holds the pair and answers the unit")
	assert.Positive(t, counting.lookups)
}

// A request cancelled during the recycle pass gets an error. Every lookup the
// cancellation reaches answers "no match", so the partial pass would price
// the blocks it never reached as AI work and report that as the estimate.
func TestEstimateConvergence_CancelledPassIsNotAnEstimate(t *testing.T) {
	f := newBasisFixture(t)
	proj, err := f.cs.GetProject(t.Context(), f.projectID)
	require.NoError(t, err)

	paired := fwmemory.NewInMemoryStore()
	seedMemoryEntry(t, paired, basisStaleSource, "Sélecteur de couleurs")
	ctx, cancel := context.WithCancel(t.Context())
	cancelling := &cancelOnLookupMemory{Store: paired, cancel: cancel}

	_, err = EstimateConvergence(ctx, f.cs, cancelling, nil, proj)
	require.ErrorIs(t, err, context.Canceled)
}

// cancelOnLookupMemory cancels the request on its first lookup, as a client
// disconnect or a load balancer's idle timeout does mid-pass.
type cancelOnLookupMemory struct {
	fwmemory.Store
	cancel context.CancelFunc
}

func (m *cancelOnLookupMemory) Lookup(ctx context.Context, source *model.Block, src, tgt model.LocaleID, opts fwmemory.LookupOptions) ([]fwmemory.Match, error) {
	m.cancel()
	return nil, ctx.Err()
}

func (m *cancelOnLookupMemory) LookupText(ctx context.Context, source string, src, tgt model.LocaleID, opts fwmemory.LookupOptions) ([]fwmemory.Match, error) {
	m.cancel()
	return nil, ctx.Err()
}
