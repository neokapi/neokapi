package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/review"
)

// auditIntentWriter is a push transaction that records audit intents on
// itself (bowrain/auditoutbox), so the trail's intent commits with the push.
type auditIntentWriter interface {
	WriteAuditIntents(ctx context.Context, evs []platev.Event) error
}

// pushCorrelation is a push transaction that names the correlation id its
// change log rows carry.
type pushCorrelation interface {
	CorrelationID() string
}

// stageAudit writes, on the push's transaction, the audit intents of what the
// push decided: one review.push_decided per language for the rungs it moved
// (rungSummaryEvents), the source approvals it sent for review, the
// proposals its source writes lapsed, and the files it found gone. Once the push has committed,
// emitProposals publishes the same events, with the ids the outbox rows carry.
//
// Call it after the push's last block write and before the transaction
// commits. A transaction that cannot record intents leaves every event to be
// published after the commit.
func (g *pushGovernor) stageAudit(ctx context.Context, tx platstore.PushApplier, deps *WorkerDeps, projectID, stream string, lapses *platstore.SourceApprovalLapses) error {
	w, ok := tx.(auditIntentWriter)
	if !ok || deps.EventBus == nil {
		return nil
	}
	correlation := ""
	if pc, ok := tx.(pushCorrelation); ok {
		correlation = pc.CorrelationID()
	}
	evs := g.rungSummaryEvents(projectID, stream, correlation)
	evs = append(evs, g.proposalEvents(projectID, stream)...)
	evs = append(evs, LapsedSourceApprovalEvents("sync-worker", g.actor, lapses.All())...)
	evs = append(evs, g.governance...)
	evs = append(evs, g.retired...)
	for i := range evs {
		evs[i] = auditoutbox.Stamp(evs[i])
	}
	if err := w.WriteAuditIntents(ctx, evs); err != nil {
		return fmt.Errorf("record the push's audit trail: %w", err)
	}
	g.staged = evs
	return nil
}

// rungSummaryEvents is the audit record of the rungs this push moved: one
// review.push_decided per language, counting the rungs by the decision the
// review surfaces name them with, attributed to the pusher and marked as having
// arrived by push. A push of 29,000 translated units is one audit row per
// language, appended under the chain lock once, where one row per target
// held the lock 29,000 times.
//
// The per-target record is the decision ledger the push wrote, and the block
// history and change log rows that carry the push's correlation id, which the
// event names when the transaction gave one.
func (g *pushGovernor) rungSummaryEvents(projectID, stream, correlation string) []platev.Event {
	byLocale := map[string]map[string]int{}
	for _, a := range g.accepted {
		decision := review.DecisionName(a.to.Rank() > a.from.Rank(), a.to)
		if byLocale[a.locale] == nil {
			byLocale[a.locale] = map[string]int{}
		}
		byLocale[a.locale][decision]++
	}
	locales := make([]string, 0, len(byLocale))
	for locale := range byLocale {
		locales = append(locales, locale)
	}
	sort.Strings(locales)
	evs := make([]platev.Event, 0, len(locales))
	for _, locale := range locales {
		counts := byLocale[locale]
		total := 0
		for _, n := range counts {
			total += n
		}
		decisions, _ := json.Marshal(counts) // a map of string to int always encodes
		data := map[string]string{
			"locale":    locale,
			"stream":    stream,
			"via":       "push",
			"decided":   strconv.Itoa(total),
			"decisions": string(decisions),
		}
		if correlation != "" {
			data["correlation_id"] = correlation
		}
		evs = append(evs, platev.Event{
			Type:         platev.EventReviewPushDecided,
			Source:       "sync-worker",
			ProjectID:    projectID,
			Actor:        g.actor,
			ResourceType: "locale",
			ResourceID:   locale,
			Data:         data,
		})
	}
	return evs
}
