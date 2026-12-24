// A voice profile's suggested rules, grouped by where each stands.
//
// The server lists one candidate per phrasing the team corrected and what
// they corrected it to, and records one decision per phrasing. So a phrasing
// corrected to two different forms is a disagreement: promoting it means
// choosing the form, and rejecting it sets every form aside. The list has five
// groups: Needs you (each disagreement), Suggested (a phrasing with one form
// and no decision), Approved (accepted by a reviewer, not yet promoted),
// Established (promoted into the terms store) and Rejected.
import type { DigestKind } from "@neokapi/ui-primitives";
import type { CandidateRule } from "./types";

/** The list's groups, in the order they are shown. */
export const CANDIDATE_ROW_GROUPS = [
  "conflict",
  "suggested",
  "approved",
  "promoted",
  "rejected",
] as const;

export type CandidateRowGroup = (typeof CANDIDATE_ROW_GROUPS)[number];

/** The groups whose rows wait for a decision. */
const OPEN_GROUPS: ReadonlySet<CandidateRowGroup> = new Set(["conflict", "suggested", "approved"]);

/** One row of the list. */
export interface CandidateRow {
  /** Unique within the list: the group, the phrasing and, outside a disagreement, its form. */
  key: string;
  group: CandidateRowGroup;
  /** The candidate the row stands for. A disagreement's row stands for its most corrected form. */
  candidate: CandidateRule;
  /** Every form of a disagreement, most corrected first. */
  sides?: CandidateRule[];
}

/** How the server matches a decision to a phrasing: case-insensitive, trimmed. */
export function termKey(term: string): string {
  return term.trim().toLowerCase();
}

/** Most corrections first, then by form, so the order is stable. */
function byCorrections(a: CandidateRule, b: CandidateRule): number {
  return b.correction_count - a.correction_count || a.replacement.localeCompare(b.replacement);
}

/** Most recently decided first. A decision without a time sorts last. */
function byDecided(a: CandidateRule, b: CandidateRule): number {
  return (b.decided_at ?? "").localeCompare(a.decided_at ?? "");
}

function groupOf(status: CandidateRule["status"]): CandidateRowGroup {
  switch (status) {
    case "approved":
      return "approved";
    case "promoted":
      return "promoted";
    case "rejected":
      return "rejected";
    default:
      return "suggested";
  }
}

/**
 * One candidate per phrasing and form. The server counts corrections per
 * dimension as well, so the same correction recorded under two dimensions
 * arrives twice; promoting and rejecting name only the phrasing and the form,
 * so the two are one rule here, with both counts behind it.
 */
function collapseForms(candidates: readonly CandidateRule[]): CandidateRule[] {
  const byForm = new Map<string, CandidateRule>();
  for (const candidate of candidates) {
    const key = `${termKey(candidate.term)}\u0000${candidate.replacement.trim()}`;
    const seen = byForm.get(key);
    if (!seen) {
      byForm.set(key, { ...candidate });
      continue;
    }
    // The dimension with more corrections names the rule.
    if (candidate.correction_count > seen.correction_count) seen.dimension = candidate.dimension;
    seen.correction_count += candidate.correction_count;
  }
  return [...byForm.values()];
}

/** Every row of a candidate list, grouped and in the order the list shows them. */
export function candidateRows(candidates: readonly CandidateRule[]): CandidateRow[] {
  const byTerm = new Map<string, CandidateRule[]>();
  for (const candidate of collapseForms(candidates)) {
    const key = termKey(candidate.term);
    const forms = byTerm.get(key);
    if (forms) forms.push(candidate);
    else byTerm.set(key, [candidate]);
  }

  const byGroup: Record<CandidateRowGroup, CandidateRow[]> = {
    conflict: [],
    suggested: [],
    approved: [],
    promoted: [],
    rejected: [],
  };
  for (const [key, forms] of byTerm) {
    const sorted = [...forms].sort(byCorrections);
    const group = groupOf(sorted[0].status);
    // The forms are distinct already, so two of them is a disagreement.
    if (OPEN_GROUPS.has(group) && sorted.length > 1) {
      byGroup.conflict.push({
        key: `conflict:${key}`,
        group: "conflict",
        candidate: sorted[0],
        sides: sorted,
      });
      continue;
    }
    // A decided phrasing keeps a row per form the server lists, since the
    // decision does not say which of them it took.
    for (const candidate of sorted) {
      const g = groupOf(candidate.status);
      byGroup[g].push({ key: `${g}:${key}→${candidate.replacement}`, group: g, candidate });
    }
  }

  const total = (row: CandidateRow) =>
    (row.sides ?? [row.candidate]).reduce((n, c) => n + c.correction_count, 0);
  byGroup.conflict.sort((a, b) => total(b) - total(a));
  byGroup.suggested.sort((a, b) => byCorrections(a.candidate, b.candidate));
  byGroup.approved.sort((a, b) => byCorrections(a.candidate, b.candidate));
  byGroup.promoted.sort((a, b) => byDecided(a.candidate, b.candidate));
  byGroup.rejected.sort((a, b) => byDecided(a.candidate, b.candidate));

  return CANDIDATE_ROW_GROUPS.flatMap((group) => byGroup[group]);
}

/** The digest kind a voice dimension's corrections are drawn as. */
export function dimensionKind(dimension: string): DigestKind {
  return dimension === "vocabulary" ? "word" : "note";
}
