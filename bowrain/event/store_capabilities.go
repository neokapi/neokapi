package event

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/venue"
)

// The server holds its content store behind EventEmittingStore, so the
// decorator implements every optional capability the PostgreSQL store does
// (TestEventEmittingStore_ImplementsEveryCapabilityOfThePostgresStore). A
// type assertion on the server's content store then finds each capability
// whether it asks the decorator or looks through it with store.Capability.
//
// The forwards below delegate and publish nothing: these writes announce
// nothing on the bus wherever they are made. store.Capability answers for the
// store underneath, so it reaches a forward only when that store has the
// capability. A direct assertion over a store that lacks it gets an error
// rather than an empty answer.

// capability finds T in the store this one decorates.
func capability[T any](s *EventEmittingStore) (T, error) {
	c, ok := store.Capability[T](s.inner)
	if !ok {
		var zero T
		return zero, fmt.Errorf("content store %T does not implement %v", s.inner, reflect.TypeFor[T]())
	}
	return c, nil
}

var _ store.CollectionCoverageStore = (*EventEmittingStore)(nil)

// CountCollectionCoverage forwards the optional CollectionCoverageStore capability.
func (s *EventEmittingStore) CountCollectionCoverage(ctx context.Context, projectID string, stream string, locales []string) ([]store.CollectionCoverage, error) {
	c, err := capability[store.CollectionCoverageStore](s)
	if err != nil {
		return nil, err
	}
	return c.CountCollectionCoverage(ctx, projectID, stream, locales)
}

var _ store.ContextAssignmentStore = (*EventEmittingStore)(nil)

// AssignContextSuggestion forwards the optional ContextAssignmentStore capability.
func (s *EventEmittingStore) AssignContextSuggestion(ctx context.Context, a store.ContextAssignment) error {
	c, err := capability[store.ContextAssignmentStore](s)
	if err != nil {
		return err
	}
	return c.AssignContextSuggestion(ctx, a)
}

// ListContextAssignments forwards the optional ContextAssignmentStore capability.
func (s *EventEmittingStore) ListContextAssignments(ctx context.Context, projectID string) ([]store.ContextAssignment, error) {
	c, err := capability[store.ContextAssignmentStore](s)
	if err != nil {
		return nil, err
	}
	return c.ListContextAssignments(ctx, projectID)
}

var _ store.ContextObjectStreamer = (*EventEmittingStore)(nil)

// StreamContextObjects forwards the optional ContextObjectStreamer capability.
func (s *EventEmittingStore) StreamContextObjects(ctx context.Context, projectID string, names []string, fn func(*store.ContextObject) error) error {
	c, err := capability[store.ContextObjectStreamer](s)
	if err != nil {
		return err
	}
	return c.StreamContextObjects(ctx, projectID, names, fn)
}

var _ store.ContextReachStore = (*EventEmittingStore)(nil)

// ContextReach forwards the optional ContextReachStore capability.
func (s *EventEmittingStore) ContextReach(ctx context.Context, projectID string, stream string) ([]store.ContextReach, error) {
	c, err := capability[store.ContextReachStore](s)
	if err != nil {
		return nil, err
	}
	return c.ContextReach(ctx, projectID, stream)
}

// PutContextReach forwards the optional ContextReachStore capability.
func (s *EventEmittingStore) PutContextReach(ctx context.Context, projectID string, stream string, rows []store.ContextReach) error {
	c, err := capability[store.ContextReachStore](s)
	if err != nil {
		return err
	}
	return c.PutContextReach(ctx, projectID, stream, rows)
}

var _ store.ContextSessionStore = (*EventEmittingStore)(nil)

// StartContextSession forwards the optional ContextSessionStore capability.
func (s *EventEmittingStore) StartContextSession(ctx context.Context, sess store.ContextSession, items []contextop.ItemRef, limit int) ([]contextop.ItemRef, error) {
	c, err := capability[store.ContextSessionStore](s)
	if err != nil {
		return nil, err
	}
	return c.StartContextSession(ctx, sess, items, limit)
}

// SetContextSessionCards forwards the optional ContextSessionStore capability.
func (s *EventEmittingStore) SetContextSessionCards(ctx context.Context, id string, cards []store.ContextSessionCard) error {
	c, err := capability[store.ContextSessionStore](s)
	if err != nil {
		return err
	}
	return c.SetContextSessionCards(ctx, id, cards)
}

// GetContextSession forwards the optional ContextSessionStore capability.
func (s *EventEmittingStore) GetContextSession(ctx context.Context, id string) (store.ContextSession, bool, error) {
	c, err := capability[store.ContextSessionStore](s)
	if err != nil {
		return store.ContextSession{}, false, err
	}
	return c.GetContextSession(ctx, id)
}

// ContextSessionHolds forwards the optional ContextSessionStore capability.
func (s *EventEmittingStore) ContextSessionHolds(ctx context.Context, projectID string, now time.Time) ([]store.ContextSessionHold, error) {
	c, err := capability[store.ContextSessionStore](s)
	if err != nil {
		return nil, err
	}
	return c.ContextSessionHolds(ctx, projectID, now)
}

// RecordContextSessionDecision forwards the optional ContextSessionStore capability.
func (s *EventEmittingStore) RecordContextSessionDecision(ctx context.Context, id string, d store.ContextSessionDecision, expires time.Time) error {
	c, err := capability[store.ContextSessionStore](s)
	if err != nil {
		return err
	}
	return c.RecordContextSessionDecision(ctx, id, d, expires)
}

// EndContextSession forwards the optional ContextSessionStore capability.
func (s *EventEmittingStore) EndContextSession(ctx context.Context, id string, at time.Time) error {
	c, err := capability[store.ContextSessionStore](s)
	if err != nil {
		return err
	}
	return c.EndContextSession(ctx, id, at)
}

// LastEndedContextSession forwards the optional ContextSessionStore capability.
func (s *EventEmittingStore) LastEndedContextSession(ctx context.Context, projectID string, now time.Time) (store.ContextSession, bool, error) {
	c, err := capability[store.ContextSessionStore](s)
	if err != nil {
		return store.ContextSession{}, false, err
	}
	return c.LastEndedContextSession(ctx, projectID, now)
}

// ContextSessionsSince forwards the optional ContextSessionStore capability.
func (s *EventEmittingStore) ContextSessionsSince(ctx context.Context, projectID string, since time.Time) ([]store.ContextSession, error) {
	c, err := capability[store.ContextSessionStore](s)
	if err != nil {
		return nil, err
	}
	return c.ContextSessionsSince(ctx, projectID, since)
}

var _ store.ContextTxStore = (*EventEmittingStore)(nil)

// InContextTx forwards the optional ContextTxStore capability.
func (s *EventEmittingStore) InContextTx(ctx context.Context, fn func(ctx context.Context, tx store.ContextTx) error) error {
	c, err := capability[store.ContextTxStore](s)
	if err != nil {
		return err
	}
	return c.InContextTx(ctx, fn)
}

var _ store.DecisionIndexReader = (*EventEmittingStore)(nil)

// UnitDecisionsOf forwards the optional DecisionIndexReader capability.
func (s *EventEmittingStore) UnitDecisionsOf(ctx context.Context, projectID string, stream string, units []store.ItemUnit) ([]venue.UnitDecision, error) {
	c, err := capability[store.DecisionIndexReader](s)
	if err != nil {
		return nil, err
	}
	return c.UnitDecisionsOf(ctx, projectID, stream, units)
}

// ListUnitDecisionsOn forwards the optional DecisionIndexReader capability.
func (s *EventEmittingStore) ListUnitDecisionsOn(ctx context.Context, projectID string, stream string, itemName string, unit string) ([]venue.UnitDecision, error) {
	c, err := capability[store.DecisionIndexReader](s)
	if err != nil {
		return nil, err
	}
	return c.ListUnitDecisionsOn(ctx, projectID, stream, itemName, unit)
}

// ListUnitDecisionsOnUnits forwards the optional DecisionIndexReader capability.
func (s *EventEmittingStore) ListUnitDecisionsOnUnits(ctx context.Context, projectID string, stream string, units []store.ItemUnit, limit int) ([]venue.UnitDecision, int, error) {
	c, err := capability[store.DecisionIndexReader](s)
	if err != nil {
		return nil, 0, err
	}
	return c.ListUnitDecisionsOnUnits(ctx, projectID, stream, units, limit)
}

// ListUnitDecisionsBy forwards the optional DecisionIndexReader capability.
func (s *EventEmittingStore) ListUnitDecisionsBy(ctx context.Context, projectID string, stream string, decidedBy string, limit int) ([]venue.UnitDecision, int, error) {
	c, err := capability[store.DecisionIndexReader](s)
	if err != nil {
		return nil, 0, err
	}
	return c.ListUnitDecisionsBy(ctx, projectID, stream, decidedBy, limit)
}

var _ store.DecisionTallier = (*EventEmittingStore)(nil)

// TallyDecisions forwards the optional DecisionTallier capability.
func (s *EventEmittingStore) TallyDecisions(ctx context.Context, q store.DecisionTallyQuery) ([]store.DecisionTallyRow, error) {
	c, err := capability[store.DecisionTallier](s)
	if err != nil {
		return nil, err
	}
	return c.TallyDecisions(ctx, q)
}

// TallyReviewsWaiting forwards the optional DecisionTallier capability.
func (s *EventEmittingStore) TallyReviewsWaiting(ctx context.Context, projectID string, stream string, items []string) (map[string]int, error) {
	c, err := capability[store.DecisionTallier](s)
	if err != nil {
		return nil, err
	}
	return c.TallyReviewsWaiting(ctx, projectID, stream, items)
}

var _ store.FollowedLanguagesStore = (*EventEmittingStore)(nil)

// FollowedLanguages forwards the optional FollowedLanguagesStore capability.
func (s *EventEmittingStore) FollowedLanguages(ctx context.Context, userID string, projectID string) ([]string, bool, error) {
	c, err := capability[store.FollowedLanguagesStore](s)
	if err != nil {
		return nil, false, err
	}
	return c.FollowedLanguages(ctx, userID, projectID)
}

// PutFollowedLanguages forwards the optional FollowedLanguagesStore capability.
func (s *EventEmittingStore) PutFollowedLanguages(ctx context.Context, userID string, projectID string, locales []string) error {
	c, err := capability[store.FollowedLanguagesStore](s)
	if err != nil {
		return err
	}
	return c.PutFollowedLanguages(ctx, userID, projectID, locales)
}

// ListFollowedLanguages forwards the optional FollowedLanguagesStore capability.
func (s *EventEmittingStore) ListFollowedLanguages(ctx context.Context, userID string) (map[string][]string, error) {
	c, err := capability[store.FollowedLanguagesStore](s)
	if err != nil {
		return nil, err
	}
	return c.ListFollowedLanguages(ctx, userID)
}

var _ store.GovernanceReader = (*EventEmittingStore)(nil)

// GetProjectGovernance forwards the optional GovernanceReader capability.
func (s *EventEmittingStore) GetProjectGovernance(ctx context.Context, projectID string, stream string) (*store.ProjectGovernance, error) {
	c, err := capability[store.GovernanceReader](s)
	if err != nil {
		return nil, err
	}
	return c.GetProjectGovernance(ctx, projectID, stream)
}

var _ store.ItemCheckTallyStore = (*EventEmittingStore)(nil)

// PutItemCheckTally forwards the optional ItemCheckTallyStore capability.
func (s *EventEmittingStore) PutItemCheckTally(ctx context.Context, t store.ItemCheckTally) error {
	c, err := capability[store.ItemCheckTallyStore](s)
	if err != nil {
		return err
	}
	return c.PutItemCheckTally(ctx, t)
}

// ListItemCheckTallies forwards the optional ItemCheckTallyStore capability.
func (s *EventEmittingStore) ListItemCheckTallies(ctx context.Context, projectID string, stream string) ([]store.ItemCheckTally, error) {
	c, err := capability[store.ItemCheckTallyStore](s)
	if err != nil {
		return nil, err
	}
	return c.ListItemCheckTallies(ctx, projectID, stream)
}

// DeleteItemCheckTally forwards the optional ItemCheckTallyStore capability.
func (s *EventEmittingStore) DeleteItemCheckTally(ctx context.Context, projectID string, stream string, itemID string) error {
	c, err := capability[store.ItemCheckTallyStore](s)
	if err != nil {
		return err
	}
	return c.DeleteItemCheckTally(ctx, projectID, stream, itemID)
}

var _ store.ItemSourceDigester = (*EventEmittingStore)(nil)

// ItemSourceDigests forwards the optional ItemSourceDigester capability.
func (s *EventEmittingStore) ItemSourceDigests(ctx context.Context, projectID string) (map[string]string, error) {
	c, err := capability[store.ItemSourceDigester](s)
	if err != nil {
		return nil, err
	}
	return c.ItemSourceDigests(ctx, projectID)
}

var _ store.ItemCoordinateStore = (*EventEmittingStore)(nil)

// ReplaceItemCoordinates forwards the optional ItemCoordinateStore capability.
func (s *EventEmittingStore) ReplaceItemCoordinates(ctx context.Context, projectID string, stream string, digest string, files []contextnav.FileCoordinates) error {
	c, err := capability[store.ItemCoordinateStore](s)
	if err != nil {
		return err
	}
	return c.ReplaceItemCoordinates(ctx, projectID, stream, digest, files)
}

// ItemCoordinateIndex forwards the optional ItemCoordinateStore capability.
func (s *EventEmittingStore) ItemCoordinateIndex(projectID string, stream string) contextnav.CoordinateIndex {
	c, err := capability[store.ItemCoordinateStore](s)
	if err != nil {
		return nil
	}
	return c.ItemCoordinateIndex(projectID, stream)
}

var _ store.OverlayStore = (*EventEmittingStore)(nil)

// CopyItemsFromParent forwards the optional OverlayStore capability.
func (s *EventEmittingStore) CopyItemsFromParent(ctx context.Context, projectID string, overlay string, items []string) error {
	c, err := capability[store.OverlayStore](s)
	if err != nil {
		return err
	}
	return c.CopyItemsFromParent(ctx, projectID, overlay, items)
}

// ListOverlays forwards the optional OverlayStore capability.
func (s *EventEmittingStore) ListOverlays(ctx context.Context) ([]*store.Stream, error) {
	c, err := capability[store.OverlayStore](s)
	if err != nil {
		return nil, err
	}
	return c.ListOverlays(ctx)
}

// SetStreamProperties forwards the optional OverlayStore capability.
func (s *EventEmittingStore) SetStreamProperties(ctx context.Context, projectID string, stream string, set map[string]string, unset []string) error {
	c, err := capability[store.OverlayStore](s)
	if err != nil {
		return err
	}
	return c.SetStreamProperties(ctx, projectID, stream, set, unset)
}

var _ store.PendingCarryStore = (*EventEmittingStore)(nil)

// StandingPendingCarries forwards the optional PendingCarryStore capability.
func (s *EventEmittingStore) StandingPendingCarries(ctx context.Context, carries []store.PendingCarry) ([]store.PendingCarry, error) {
	c, err := capability[store.PendingCarryStore](s)
	if err != nil {
		return nil, err
	}
	return c.StandingPendingCarries(ctx, carries)
}

// HoldPendingCarries forwards the optional PendingCarryStore capability.
func (s *EventEmittingStore) HoldPendingCarries(ctx context.Context, carries []store.PendingCarry) error {
	c, err := capability[store.PendingCarryStore](s)
	if err != nil {
		return err
	}
	return c.HoldPendingCarries(ctx, carries)
}

// PendingCarries forwards the optional PendingCarryStore capability.
func (s *EventEmittingStore) PendingCarries(ctx context.Context, projectID string, limit int) ([]store.PendingCarry, error) {
	c, err := capability[store.PendingCarryStore](s)
	if err != nil {
		return nil, err
	}
	return c.PendingCarries(ctx, projectID, limit)
}

// ClaimPendingCarries forwards the optional PendingCarryStore capability.
func (s *EventEmittingStore) ClaimPendingCarries(ctx context.Context, projectID string, limit int, lease time.Duration) ([]store.PendingCarry, error) {
	c, err := capability[store.PendingCarryStore](s)
	if err != nil {
		return nil, err
	}
	return c.ClaimPendingCarries(ctx, projectID, limit, lease)
}

// SettlePendingCarries forwards the optional PendingCarryStore capability.
func (s *EventEmittingStore) SettlePendingCarries(ctx context.Context, carries []store.PendingCarry) error {
	c, err := capability[store.PendingCarryStore](s)
	if err != nil {
		return err
	}
	return c.SettlePendingCarries(ctx, carries)
}

// ReleasePendingCarries forwards the optional PendingCarryStore capability.
func (s *EventEmittingStore) ReleasePendingCarries(ctx context.Context, carries []store.PendingCarry) error {
	c, err := capability[store.PendingCarryStore](s)
	if err != nil {
		return err
	}
	return c.ReleasePendingCarries(ctx, carries)
}

// PendingCarryProjects forwards the optional PendingCarryStore capability.
func (s *EventEmittingStore) PendingCarryProjects(ctx context.Context, limit int) ([]string, error) {
	c, err := capability[store.PendingCarryStore](s)
	if err != nil {
		return nil, err
	}
	return c.PendingCarryProjects(ctx, limit)
}

// ExpirePendingCarries forwards the optional PendingCarryStore capability.
func (s *EventEmittingStore) ExpirePendingCarries(ctx context.Context, olderThan time.Duration, limit int) ([]store.PendingCarry, error) {
	c, err := capability[store.PendingCarryStore](s)
	if err != nil {
		return nil, err
	}
	return c.ExpirePendingCarries(ctx, olderThan, limit)
}

var _ store.PendingReviewPager = (*EventEmittingStore)(nil)

// CountPendingReviewByLocale forwards the optional PendingReviewPager capability.
func (s *EventEmittingStore) CountPendingReviewByLocale(ctx context.Context, q store.PendingReviewQuery) (map[string]int, error) {
	c, err := capability[store.PendingReviewPager](s)
	if err != nil {
		return nil, err
	}
	return c.CountPendingReviewByLocale(ctx, q)
}

// PendingReviewAfter forwards the optional PendingReviewPager capability.
func (s *EventEmittingStore) PendingReviewAfter(ctx context.Context, q store.PendingReviewQuery, after *store.PendingReviewKey, limit int) ([]store.PendingReviewKey, error) {
	c, err := capability[store.PendingReviewPager](s)
	if err != nil {
		return nil, err
	}
	return c.PendingReviewAfter(ctx, q, after, limit)
}

var _ store.ReviewDeckStore = (*EventEmittingStore)(nil)

// UnclassifiedReview forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) UnclassifiedReview(ctx context.Context, q store.ReviewDeckQuery, limit int) ([]store.ReviewDeckEntry, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return nil, err
	}
	return c.UnclassifiedReview(ctx, q, limit)
}

// RecordReviewDeckFacts forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) RecordReviewDeckFacts(ctx context.Context, projectID string, stream string, facts []store.ReviewDeckFacts) error {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return err
	}
	return c.RecordReviewDeckFacts(ctx, projectID, stream, facts)
}

// ListReviewDeck forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) ListReviewDeck(ctx context.Context, q store.ReviewDeckQuery, groupRank int, after *store.ReviewDeckKey, limit int) ([]store.ReviewDeckRow, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return nil, err
	}
	return c.ListReviewDeck(ctx, q, groupRank, after, limit)
}

// CountReviewDeck forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) CountReviewDeck(ctx context.Context, q store.ReviewDeckQuery) (store.ReviewDeckCounts, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return store.ReviewDeckCounts{}, err
	}
	return c.CountReviewDeck(ctx, q)
}

// CountReviewDeckByLocale forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) CountReviewDeckByLocale(ctx context.Context, q store.ReviewDeckQuery, locales []string) (map[string]store.ReviewDeckCounts, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return nil, err
	}
	return c.CountReviewDeckByLocale(ctx, q, locales)
}

// CountReviewDeckByCollection forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) CountReviewDeckByCollection(ctx context.Context, q store.ReviewDeckQuery) (map[string]store.ReviewDeckCollectionCounts, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return nil, err
	}
	return c.CountReviewDeckByCollection(ctx, q)
}

// CountReviewDeckLanguage forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) CountReviewDeckLanguage(ctx context.Context, q store.ReviewDeckQuery) (store.ReviewDeckCollectionCounts, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return store.ReviewDeckCollectionCounts{}, err
	}
	return c.CountReviewDeckLanguage(ctx, q)
}

// CountReviewDeckRules forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) CountReviewDeckRules(ctx context.Context, q store.ReviewDeckQuery, groupRank int, limit int) ([]store.RuleTally, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return nil, err
	}
	return c.CountReviewDeckRules(ctx, q, groupRank, limit)
}

// CountReviewDeckRulesByLocale forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) CountReviewDeckRulesByLocale(ctx context.Context, q store.ReviewDeckQuery, locales []string, groupRank int, limit int) (map[string][]store.RuleTally, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return nil, err
	}
	return c.CountReviewDeckRulesByLocale(ctx, q, locales, groupRank, limit)
}

// ReviewDeckCopies forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) ReviewDeckCopies(ctx context.Context, q store.ReviewDeckQuery, blockIDs []string, limit int) (map[string][]store.PendingReviewRef, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return nil, err
	}
	return c.ReviewDeckCopies(ctx, q, blockIDs, limit)
}

// ListReviewDeckPages forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) ListReviewDeckPages(ctx context.Context, q store.ReviewDeckQuery, limit int) ([]store.ReviewDeckPage, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return nil, err
	}
	return c.ListReviewDeckPages(ctx, q, limit)
}

// ListReviewDeckPagesByLocale forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) ListReviewDeckPagesByLocale(ctx context.Context, q store.ReviewDeckQuery, locales []string, limit int) (map[string][]store.ReviewDeckPage, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return nil, err
	}
	return c.ListReviewDeckPagesByLocale(ctx, q, locales, limit)
}

// NextReviewInItem forwards the optional ReviewDeckStore capability.
func (s *EventEmittingStore) NextReviewInItem(ctx context.Context, q store.ReviewDeckQuery, itemName string, afterBlockID string) (string, error) {
	c, err := capability[store.ReviewDeckStore](s)
	if err != nil {
		return "", err
	}
	return c.NextReviewInItem(ctx, q, itemName, afterBlockID)
}

var _ store.ReviewPlanCounter = (*EventEmittingStore)(nil)

// CountReviewPlanByLocale forwards the optional ReviewPlanCounter capability.
func (s *EventEmittingStore) CountReviewPlanByLocale(ctx context.Context, q store.ReviewDeckQuery, locales []string, split store.ReviewPlanSplit, groupRank, ruleLimit, pageLimit int) (map[string]store.ReviewPlanLanguage, error) {
	c, err := capability[store.ReviewPlanCounter](s)
	if err != nil {
		return nil, err
	}
	return c.CountReviewPlanByLocale(ctx, q, locales, split, groupRank, ruleLimit, pageLimit)
}

var _ store.ReviewPlanSnapshotStore = (*EventEmittingStore)(nil)

// GetReviewPlanSnapshot forwards the optional ReviewPlanSnapshotStore capability.
func (s *EventEmittingStore) GetReviewPlanSnapshot(ctx context.Context, projectID string, stream string) (*store.ReviewPlanSnapshot, error) {
	c, err := capability[store.ReviewPlanSnapshotStore](s)
	if err != nil {
		return nil, err
	}
	return c.GetReviewPlanSnapshot(ctx, projectID, stream)
}

// ClaimReviewPlanSnapshot forwards the optional ReviewPlanSnapshotStore capability.
func (s *EventEmittingStore) ClaimReviewPlanSnapshot(ctx context.Context, projectID string, stream string, workspaceID string, workspaceSlug string, lease time.Duration) (store.ReviewPlanSnapshotClaim, bool, error) {
	c, err := capability[store.ReviewPlanSnapshotStore](s)
	if err != nil {
		return store.ReviewPlanSnapshotClaim{}, false, err
	}
	return c.ClaimReviewPlanSnapshot(ctx, projectID, stream, workspaceID, workspaceSlug, lease)
}

// ClaimDueReviewPlanSnapshots forwards the optional ReviewPlanSnapshotStore capability.
func (s *EventEmittingStore) ClaimDueReviewPlanSnapshots(ctx context.Context, quiet time.Duration, maxWait time.Duration, lease time.Duration, limit int) ([]store.ReviewPlanSnapshotClaim, error) {
	c, err := capability[store.ReviewPlanSnapshotStore](s)
	if err != nil {
		return nil, err
	}
	return c.ClaimDueReviewPlanSnapshots(ctx, quiet, maxWait, lease, limit)
}

// CompleteReviewPlanSnapshot forwards the optional ReviewPlanSnapshotStore capability.
func (s *EventEmittingStore) CompleteReviewPlanSnapshot(ctx context.Context, claim store.ReviewPlanSnapshotClaim, data []byte, computedAt time.Time, pause time.Duration) error {
	c, err := capability[store.ReviewPlanSnapshotStore](s)
	if err != nil {
		return err
	}
	return c.CompleteReviewPlanSnapshot(ctx, claim, data, computedAt, pause)
}

// ReleaseReviewPlanSnapshot forwards the optional ReviewPlanSnapshotStore capability.
func (s *EventEmittingStore) ReleaseReviewPlanSnapshot(ctx context.Context, claim store.ReviewPlanSnapshotClaim, retry time.Duration) error {
	c, err := capability[store.ReviewPlanSnapshotStore](s)
	if err != nil {
		return err
	}
	return c.ReleaseReviewPlanSnapshot(ctx, claim, retry)
}

// MarkReviewPlanSnapshotsChanged forwards the optional ReviewPlanSnapshotStore capability.
func (s *EventEmittingStore) MarkReviewPlanSnapshotsChanged(ctx context.Context, projectIDs []string, workspaces []string) error {
	c, err := capability[store.ReviewPlanSnapshotStore](s)
	if err != nil {
		return err
	}
	return c.MarkReviewPlanSnapshotsChanged(ctx, projectIDs, workspaces)
}

var _ store.StreamEstimateStore = (*EventEmittingStore)(nil)

// StreamEstimate forwards the optional StreamEstimateStore capability.
func (s *EventEmittingStore) StreamEstimate(ctx context.Context, projectID string, stream string) (*store.StreamEstimate, error) {
	c, err := capability[store.StreamEstimateStore](s)
	if err != nil {
		return nil, err
	}
	return c.StreamEstimate(ctx, projectID, stream)
}

// StartStreamEstimate forwards the optional StreamEstimateStore capability.
func (s *EventEmittingStore) StartStreamEstimate(ctx context.Context, projectID string, stream string, basis []byte, limit time.Duration) (time.Time, error) {
	c, err := capability[store.StreamEstimateStore](s)
	if err != nil {
		return time.Time{}, err
	}
	return c.StartStreamEstimate(ctx, projectID, stream, basis, limit)
}

// FinishStreamEstimate forwards the optional StreamEstimateStore capability.
func (s *EventEmittingStore) FinishStreamEstimate(ctx context.Context, projectID string, stream string, started time.Time, counts []byte) error {
	c, err := capability[store.StreamEstimateStore](s)
	if err != nil {
		return err
	}
	return c.FinishStreamEstimate(ctx, projectID, stream, started, counts)
}

var _ store.StreamCoverageMarker = (*EventEmittingStore)(nil)

// MarkStreamCoverage forwards the optional StreamCoverageMarker capability.
func (s *EventEmittingStore) MarkStreamCoverage(ctx context.Context, projectID string, stream string) ([]byte, error) {
	c, err := capability[store.StreamCoverageMarker](s)
	if err != nil {
		return nil, err
	}
	return c.MarkStreamCoverage(ctx, projectID, stream)
}

// StreamCoverageHolds forwards the optional StreamCoverageMarker capability.
func (s *EventEmittingStore) StreamCoverageHolds(ctx context.Context, projectID string, stream string, mark []byte) (bool, error) {
	c, err := capability[store.StreamCoverageMarker](s)
	if err != nil {
		return false, err
	}
	return c.StreamCoverageHolds(ctx, projectID, stream, mark)
}

var _ store.StreamTreeStore = (*EventEmittingStore)(nil)

// ReadStreamTree forwards the optional StreamTreeStore capability.
func (s *EventEmittingStore) ReadStreamTree(ctx context.Context, read func(store.StreamTreeReads) error) error {
	c, err := capability[store.StreamTreeStore](s)
	if err != nil {
		return err
	}
	return c.ReadStreamTree(ctx, read)
}

var _ store.ShipGateFailureStore = (*EventEmittingStore)(nil)

// OpenShipGateFailure forwards the optional ShipGateFailureStore capability.
func (s *EventEmittingStore) OpenShipGateFailure(ctx context.Context, f store.ShipGateFailure) (bool, error) {
	c, err := capability[store.ShipGateFailureStore](s)
	if err != nil {
		return false, err
	}
	return c.OpenShipGateFailure(ctx, f)
}

// CloseShipGateFailure forwards the optional ShipGateFailureStore capability.
func (s *EventEmittingStore) CloseShipGateFailure(ctx context.Context, projectID string, stream string, locale string, gate string) (bool, error) {
	c, err := capability[store.ShipGateFailureStore](s)
	if err != nil {
		return false, err
	}
	return c.CloseShipGateFailure(ctx, projectID, stream, locale, gate)
}

var _ store.ShipVerdictStore = (*EventEmittingStore)(nil)

// ShipGateRollup forwards the optional ShipVerdictStore capability.
func (s *EventEmittingStore) ShipGateRollup(ctx context.Context, q store.ShipGateQuery) (store.ShipGateRollup, error) {
	c, err := capability[store.ShipVerdictStore](s)
	if err != nil {
		return store.ShipGateRollup{}, err
	}
	return c.ShipGateRollup(ctx, q)
}

// RatedLanguages forwards the optional ShipVerdictStore capability.
func (s *EventEmittingStore) RatedLanguages(ctx context.Context, projectID, stream string, languages, sourceOnly []string) ([]string, error) {
	c, err := capability[store.ShipVerdictStore](s)
	if err != nil {
		return nil, err
	}
	return c.RatedLanguages(ctx, projectID, stream, languages, sourceOnly)
}

// StaleShipGate forwards the optional ShipVerdictStore capability.
func (s *EventEmittingStore) StaleShipGate(ctx context.Context, q store.ShipGateQuery, after store.ShipGateRef, limit int) ([]store.ShipGateStale, error) {
	c, err := capability[store.ShipVerdictStore](s)
	if err != nil {
		return nil, err
	}
	return c.StaleShipGate(ctx, q, after, limit)
}

// PutShipGateVerdicts forwards the optional ShipVerdictStore capability.
func (s *EventEmittingStore) PutShipGateVerdicts(ctx context.Context, projectID string, stream string, verdicts []store.ShipGateVerdict) (int, error) {
	c, err := capability[store.ShipVerdictStore](s)
	if err != nil {
		return 0, err
	}
	return c.PutShipGateVerdicts(ctx, projectID, stream, verdicts)
}

// ItemCollections forwards the optional ShipVerdictStore capability.
func (s *EventEmittingStore) ItemCollections(ctx context.Context, projectID string, stream string, collectionIDs []string) (map[string]string, error) {
	c, err := capability[store.ShipVerdictStore](s)
	if err != nil {
		return nil, err
	}
	return c.ItemCollections(ctx, projectID, stream, collectionIDs)
}

// ShipFeed forwards the optional ShipVerdictStore capability.
func (s *EventEmittingStore) ShipFeed(ctx context.Context, projectID string, stream string) (map[string]store.ShipFeedEntry, error) {
	c, err := capability[store.ShipVerdictStore](s)
	if err != nil {
		return nil, err
	}
	return c.ShipFeed(ctx, projectID, stream)
}

// PutShipFeed forwards the optional ShipVerdictStore capability.
func (s *EventEmittingStore) PutShipFeed(ctx context.Context, projectID string, stream string, entries map[string]store.ShipFeedEntry) error {
	c, err := capability[store.ShipVerdictStore](s)
	if err != nil {
		return err
	}
	return c.PutShipFeed(ctx, projectID, stream, entries)
}

var _ store.TouchedBlockReader = (*EventEmittingStore)(nil)

// BlocksWrittenUnder forwards the optional TouchedBlockReader capability.
func (s *EventEmittingStore) BlocksWrittenUnder(ctx context.Context, projectID string, stream string, correlationID string, limit int, offset int) ([]store.TouchedBlock, int, error) {
	c, err := capability[store.TouchedBlockReader](s)
	if err != nil {
		return nil, 0, err
	}
	return c.BlocksWrittenUnder(ctx, projectID, stream, correlationID, limit, offset)
}

// TouchedBlocksByID forwards the optional TouchedBlockReader capability.
func (s *EventEmittingStore) TouchedBlocksByID(ctx context.Context, projectID string, stream string, ids []string) ([]store.TouchedBlock, error) {
	c, err := capability[store.TouchedBlockReader](s)
	if err != nil {
		return nil, err
	}
	return c.TouchedBlocksByID(ctx, projectID, stream, ids)
}

// TouchedBlockTexts forwards the optional TouchedBlockReader capability.
func (s *EventEmittingStore) TouchedBlockTexts(ctx context.Context, projectID string, stream string, refs []store.TouchedBlockRef) (map[store.TouchedBlockRef]store.TouchedBlockText, error) {
	c, err := capability[store.TouchedBlockReader](s)
	if err != nil {
		return nil, err
	}
	return c.TouchedBlockTexts(ctx, projectID, stream, refs)
}

// WorkedTexts forwards the optional TouchedBlockReader capability.
func (s *EventEmittingStore) WorkedTexts(ctx context.Context, refs []store.WorkedTextRef) ([]store.WorkedText, error) {
	c, err := capability[store.TouchedBlockReader](s)
	if err != nil {
		return nil, err
	}
	return c.WorkedTexts(ctx, refs)
}

// PushedTexts forwards the optional TouchedBlockReader capability.
func (s *EventEmittingStore) PushedTexts(ctx context.Context, pushes []store.PushRef, per int, blocks []string) ([]store.WorkedText, error) {
	c, err := capability[store.TouchedBlockReader](s)
	if err != nil {
		return nil, err
	}
	return c.PushedTexts(ctx, pushes, per, blocks)
}

var _ store.ContextObjectReader = (*EventEmittingStore)(nil)

// ListContextObjects forwards the optional ContextObjectReader capability.
func (s *EventEmittingStore) ListContextObjects(ctx context.Context, projectID string, dir string) ([]string, error) {
	c, err := capability[store.ContextObjectReader](s)
	if err != nil {
		return nil, err
	}
	return c.ListContextObjects(ctx, projectID, dir)
}

// GetContextObject forwards the optional ContextObjectReader capability.
func (s *EventEmittingStore) GetContextObject(ctx context.Context, projectID string, name string) (*store.ContextObject, error) {
	c, err := capability[store.ContextObjectReader](s)
	if err != nil {
		return nil, err
	}
	return c.GetContextObject(ctx, projectID, name)
}

// ContextObjectVersions forwards the optional ContextObjectReader capability.
func (s *EventEmittingStore) ContextObjectVersions(ctx context.Context, projectID string, dir string) (map[string]store.ObjectVersion, error) {
	c, err := capability[store.ContextObjectReader](s)
	if err != nil {
		return nil, err
	}
	return c.ContextObjectVersions(ctx, projectID, dir)
}

// ContextKey forwards the optional ContextObjectReader capability.
func (s *EventEmittingStore) ContextKey(ctx context.Context, projectID string) (string, error) {
	c, err := capability[store.ContextObjectReader](s)
	if err != nil {
		return "", err
	}
	return c.ContextKey(ctx, projectID)
}

var _ store.SegmentReader = (*EventEmittingStore)(nil)

var _ store.ContextObjectChangesReader = (*EventEmittingStore)(nil)

// ListContextObjectsSince forwards the optional ContextObjectChangesReader capability.
func (s *EventEmittingStore) ListContextObjectsSince(ctx context.Context, projectID string, dir string, since int64) ([]string, int64, bool, error) {
	c, err := capability[store.ContextObjectChangesReader](s)
	if err != nil {
		return nil, 0, false, err
	}
	return c.ListContextObjectsSince(ctx, projectID, dir, since)
}

var _ store.ContextWriterStore = (*EventEmittingStore)(nil)

// CheckContextWriters forwards the optional ContextWriterStore capability.
func (s *EventEmittingStore) CheckContextWriters(ctx context.Context, projectID string, pushedBy store.Pusher, names []string) error {
	c, err := capability[store.ContextWriterStore](s)
	if err != nil {
		return err
	}
	return c.CheckContextWriters(ctx, projectID, pushedBy, names)
}

// RecordClaimRedeemer forwards the optional ContextWriterStore capability.
func (s *EventEmittingStore) RecordClaimRedeemer(ctx context.Context, projectID string, userID string) error {
	c, err := capability[store.ContextWriterStore](s)
	if err != nil {
		return err
	}
	return c.RecordClaimRedeemer(ctx, projectID, userID)
}

var _ store.ConflictStore = (*EventEmittingStore)(nil)

// CountOpenConflicts forwards the optional ConflictStore capability.
func (s *EventEmittingStore) CountOpenConflicts(ctx context.Context, projectID string, stream string, by store.SourceEditor) (int, error) {
	c, err := capability[store.ConflictStore](s)
	if err != nil {
		return 0, err
	}
	return c.CountOpenConflicts(ctx, projectID, stream, by)
}

// ListOpenConflicts forwards the optional ConflictStore capability.
func (s *EventEmittingStore) ListOpenConflicts(ctx context.Context, projectID string, stream string, by store.SourceEditor, after *store.OpenConflictKey, limit int) ([]store.OpenConflict, error) {
	c, err := capability[store.ConflictStore](s)
	if err != nil {
		return nil, err
	}
	return c.ListOpenConflicts(ctx, projectID, stream, by, after, limit)
}

// GetOpenConflict forwards the optional ConflictStore capability.
func (s *EventEmittingStore) GetOpenConflict(ctx context.Context, projectID string, conflictID string, by store.SourceEditor) (*store.OpenConflict, error) {
	c, err := capability[store.ConflictStore](s)
	if err != nil {
		return nil, err
	}
	return c.GetOpenConflict(ctx, projectID, conflictID, by)
}

// AnswerConflict forwards the optional ConflictStore capability.
func (s *EventEmittingStore) AnswerConflict(ctx context.Context, projectID string, a store.ConflictAnswer) error {
	c, err := capability[store.ConflictStore](s)
	if err != nil {
		return err
	}
	return c.AnswerConflict(ctx, projectID, a)
}

var _ store.VoiceTallyStore = (*EventEmittingStore)(nil)

// VoiceTallies forwards the optional VoiceTallyStore capability.
func (s *EventEmittingStore) VoiceTallies(ctx context.Context, q store.ShipGateQuery) (map[string]map[string]store.VoiceTally, error) {
	c, err := capability[store.VoiceTallyStore](s)
	if err != nil {
		return nil, err
	}
	return c.VoiceTallies(ctx, q)
}

// PutVoiceDay forwards the optional VoiceTallyStore capability.
func (s *EventEmittingStore) PutVoiceDay(ctx context.Context, projectID string, stream string, state []store.VoiceDay) error {
	c, err := capability[store.VoiceTallyStore](s)
	if err != nil {
		return err
	}
	return c.PutVoiceDay(ctx, projectID, stream, state)
}

// VoiceDays forwards the optional VoiceTallyStore capability.
func (s *EventEmittingStore) VoiceDays(ctx context.Context, streams map[string]string, days int) (map[string][]store.VoiceDay, error) {
	c, err := capability[store.VoiceTallyStore](s)
	if err != nil {
		return nil, err
	}
	return c.VoiceDays(ctx, streams, days)
}

var _ store.TextPlaceReader = (*EventEmittingStore)(nil)

// BlockPlaces forwards the optional TextPlaceReader capability.
func (s *EventEmittingStore) BlockPlaces(ctx context.Context, projectID string, blockIDs []string) ([]store.TextPlace, error) {
	c, err := capability[store.TextPlaceReader](s)
	if err != nil {
		return nil, err
	}
	return c.BlockPlaces(ctx, projectID, blockIDs)
}

// ItemPlaces forwards the optional TextPlaceReader capability.
func (s *EventEmittingStore) ItemPlaces(ctx context.Context, projectID string, names []string) ([]store.TextPlace, error) {
	c, err := capability[store.TextPlaceReader](s)
	if err != nil {
		return nil, err
	}
	return c.ItemPlaces(ctx, projectID, names)
}
