package host

import (
	"context"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// The lenses over the local project (contextnav.LensSummaryOf): the sources
// ContextNavSources assembles answer them, with the ledger's grouped tallies,
// the context graph's term-use tally and the project's context operations.

// ContextLens answers one lens over the local project.
func (a *App) ContextLens(ctx context.Context, cmd Command, req contextnav.LensRequest) (*contextnav.LensSummary, error) {
	src, done, err := a.ContextNavSources(ctx, cmd)
	defer done()
	if err != nil {
		return nil, err
	}
	return contextnav.LensSummaryOf(ctx, src, req)
}

// DecisionTallies implements contextnav.DecisionTallyIndex over the local
// ledger: one grouped read, each document key turned into the file it names
// in this checkout.
func (l ledgerIndex) DecisionTallies(ctx context.Context, q contextnav.DecisionTallyQuery) ([]contextnav.DecisionTally, error) {
	rows, err := l.work.EntryTallies(ctx, q.By == contextnav.TallyByDay, q.Since)
	if err != nil {
		return nil, err
	}
	paths, err := l.work.DocumentPaths(ctx)
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, d := range q.Documents {
		keep[d] = true
	}
	out := make([]contextnav.DecisionTally, 0, len(rows))
	for _, r := range rows {
		document := r.Scope
		if p, ok := paths[r.Scope]; ok {
			document = p
		}
		if q.Documents != nil && !keep[document] {
			continue
		}
		out = append(out, contextnav.DecisionTally{Actor: r.Actor, Document: document, Day: r.Day, Decisions: r.Entries})
	}
	return out, nil
}

// LensRecords reads the project's context operations, folded, the newest
// first (contextnav.OperationLog), from the log `kapi context log` reads.
func (h *navHistory) LensRecords(ctx context.Context) ([]contextop.Record, error) {
	ops, err := h.a.contextOps(ctx, h.recipe)
	if err != nil {
		return nil, err
	}
	return ops.ledger.Records(ctx, contextop.Filter{Project: ops.key})
}

// navVoices reads the project's voice profiles through the history's voice
// store, which opens on first use and is released with the sources.
type navVoices struct{ h *navHistory }

func (v navVoices) GetProfile(ctx context.Context, id string) (*coreprofile.VoiceProfile, error) {
	if err := v.h.open(ctx); err != nil {
		return nil, err
	}
	return v.h.store.GetProfile(ctx, id)
}

func (v navVoices) ListProfiles(ctx context.Context, scope string) ([]*coreprofile.VoiceProfile, error) {
	if err := v.h.open(ctx); err != nil {
		return nil, err
	}
	return v.h.store.ListProfiles(ctx, scope)
}
