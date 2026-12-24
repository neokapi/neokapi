// Pure derivation helpers for the Voice dashboard (AD-021). Kept free of React
// so they can be unit-tested directly: the waiting order for the pending
// governance queue. Voice averages, concept status counts and locale coverage
// are server aggregates.
import type { ChangeSet } from "../../types/brand-graph";
import { TERMINAL_CHANGESET_STATUSES } from "../../types/brand-graph";

/** The instant a change-set started waiting on a steward. */
export function waitingSince(cs: ChangeSet): string {
  return cs.submitted_at || cs.updated_at || cs.created_at;
}

/**
 * sortByWaiting orders change-sets oldest-first, so the proposal that has been
 * waiting longest sits at the top of the governance queue.
 */
export function sortByWaiting(changesets: ChangeSet[]): ChangeSet[] {
  return [...changesets].sort(
    (a, b) => new Date(waitingSince(a)).getTime() - new Date(waitingSince(b)).getTime(),
  );
}

/** sortByRecent orders change-sets newest-first by their last update. */
export function sortByRecent(changesets: ChangeSet[]): ChangeSet[] {
  return [...changesets].sort(
    (a, b) => new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime(),
  );
}

/** Change-sets that are not yet settled (a draft, in review, or approved-not-merged). */
export function openChanges(changesets: ChangeSet[]): ChangeSet[] {
  return changesets.filter((c) => !TERMINAL_CHANGESET_STATUSES.has(c.status));
}

/** Change-sets a steward must act on: in review, or approved and awaiting merge. */
export function pendingDecisions(changesets: ChangeSet[]): ChangeSet[] {
  return sortByWaiting(
    changesets.filter((c) => c.status === "in_review" || c.status === "approved"),
  );
}
