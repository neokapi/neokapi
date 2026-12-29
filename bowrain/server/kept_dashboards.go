package server

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
)

const (
	// maxKeptDashboards is how many bytes of counts a server keeps in all.
	maxKeptDashboards = 64 << 20
	// maxKeptDashboard is how many of them one stream may take. A stream with
	// more, which is one of very many files, is counted for each request.
	maxKeptDashboard = maxKeptDashboards / 2
	// keptDashboardFor is how long the counts of a stream nobody looks at stay.
	keptDashboardFor = time.Hour
	// dashboardPendingTTL is how long counts are kept while translations of the
	// stream wait for a pass. The pass stores verdicts, and no mark covers those.
	dashboardPendingTTL = 5 * time.Second
)

// dashboardKey is the stream that kept counts are of.
type dashboardKey struct{ workspace, project, stream string }

// keptDashboard is the counts of a stream, and what they were counted from.
// Nobody changes it, so any number of requests may read it.
type keptDashboard struct {
	stats *store.TranslationDashboardStats
	// content is the store's mark of the texts, translations, files, decisions
	// and settings, and rules stands for the terms and the voices.
	content []byte
	rules   rulesInForce
	// until ends the counts of a stream whose translations wait for a pass. It
	// is zero when none waits: a verdict that is stored follows from content
	// and rules alone, so the counts then change only when one of them does.
	until time.Time
}

// shipDashboardStats returns the counts of a stream's dashboard with its ship
// states and compliance rates. They are the kept ones as long as everything they
// were counted from is as it was, which is compared at each call, so a change
// that another server writes counts at the next call too. The dashboard, the
// public list of ready languages, the voice summary and the gate events share
// one count, so nobody may change it.
func (s *Server) shipDashboardStats(ctx context.Context, proj *store.Project, stream, wsID string) (*store.TranslationDashboardStats, error) {
	marks, ok := store.StreamCoverageMarks(s.ContentStore)
	if !ok || !s.rulesHaveMarks(wsID) {
		return s.shipStats(ctx, proj, stream, wsID)
	}
	key := dashboardKey{wsID, proj.ID, runStream(stream)}
	kept, rules, err := s.keptDashboard(ctx, marks, key)
	if err != nil {
		return nil, err
	}
	if kept != nil {
		return kept, nil
	}

	// The state is read before the counts, and the project after it: a change
	// during the count is then found by the next call.
	content, err := marks.MarkStreamCoverage(ctx, key.project, key.stream)
	if err != nil {
		return nil, err
	}
	if proj, err = s.ContentStore.GetProject(ctx, key.project); err != nil {
		return nil, fmt.Errorf("read the project: %w", err)
	}
	stats, err := s.shipStats(ctx, proj, stream, wsID)
	if err != nil {
		return nil, err
	}
	// A name the project has no stream for is answered as an empty stream and
	// kept nowhere, so asking for names does not fill the memory.
	if known, err := s.projectHasStream(ctx, proj, stream); err != nil || !known {
		return stats, nil //nolint:nilerr // the stats are whole, and only go unkept
	}
	entry := keptDashboard{stats: stats, content: content, rules: rules}
	if slices.ContainsFunc(stats.LocaleStats, func(ls store.LocaleTranslationStats) bool { return ls.CheckPendingBlocks > 0 }) {
		entry.until = time.Now().Add(dashboardPendingTTL)
	}
	s.keptDashboards.keepWithin(keptLimits{all: maxKeptDashboards, one: maxKeptDashboard, unused: keptDashboardFor}, key, entry, dashboardSize(stats))
	return stats, nil
}

// keptDashboard returns the kept counts of a stream if they still hold, and what
// stands for the rules now. It reads no text and no translation.
func (s *Server) keptDashboard(ctx context.Context, marks store.StreamCoverageMarker, key dashboardKey) (stats *store.TranslationDashboardStats, rules rulesInForce, err error) {
	ctx, span := shipSpan(ctx, "compare kept counts")
	defer func() {
		held := 0
		if stats != nil {
			held = 1
		}
		span.SetAttr("kept", strconv.Itoa(held))
		span.End(err)
	}()
	if rules, err = s.rulesInForce(ctx, key.workspace); err != nil {
		return nil, rules, fmt.Errorf("%w: %w", errRulesUnread, err)
	}
	last, ok := s.keptDashboards.of(key)
	if !ok || last.rules != rules || (!last.until.IsZero() && time.Now().After(last.until)) {
		return nil, rules, nil
	}
	holds, err := marks.StreamCoverageHolds(ctx, key.project, key.stream, last.content)
	if err != nil || !holds {
		return nil, rules, err
	}
	return last.stats, rules, nil
}

// dashboardSize is about how many bytes the counts of a stream take. They are
// counts for each file and language, and a few names for each file.
func dashboardSize(stats *store.TranslationDashboardStats) int {
	ofLocale := int(reflect.TypeFor[store.LocaleTranslationStats]().Size())
	ofItem := int(reflect.TypeFor[store.ItemTranslationStats]().Size())
	ofCollection := int(reflect.TypeFor[store.CollectionTranslationStats]().Size())
	size := len(stats.LocaleStats) * ofLocale
	for _, it := range stats.ItemStats {
		size += ofItem + len(it.ItemName) + len(it.SourcePath) + len(it.ItemID) + len(it.Locales)*ofLocale
	}
	for _, c := range stats.CollectionStats {
		size += ofCollection + len(c.CollectionName) + len(c.PreviewURL) + len(c.Locales)*ofLocale
	}
	return size
}
