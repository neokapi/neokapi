// Pure grouping transforms for concept views (Apache-2.0):
//
//   • groupRelations: a concept's direct relations bucketed by type, each
//     resolved to the neighbour on the far end. A type with many targets
//     collapses behind one affordance.
//   • termsByLocale: terms grouped by locale.
//
// No React here so the bucketing and ordering rules are unit-tested directly.

import { RELATION_TYPES } from "./types";
import type { Relation, RelationType, Term } from "./types";

// ── Relations ────────────────────────────────────────────────────────────────

export interface RelationItem {
  relation: Relation;
  /** The concept on the far end, from the subject's point of view. */
  otherId: string;
  /** True when the stored relation points away from the subject. */
  outgoing: boolean;
}

export interface RelationGroup {
  type: RelationType;
  items: RelationItem[];
}

/**
 * Group a concept's relations by type (in canonical RELATION_TYPES order),
 * resolving each to the neighbour relative to `subjectId`. Only non-empty groups
 * are returned. Self-relations (source === target === subject) are dropped.
 */
export function groupRelations(relations: Relation[], subjectId: string): RelationGroup[] {
  const byType = new Map<RelationType, RelationItem[]>();
  for (const r of relations) {
    const touchesSubject = r.sourceId === subjectId || r.targetId === subjectId;
    if (!touchesSubject) continue;
    const outgoing = r.sourceId === subjectId;
    const otherId = outgoing ? r.targetId : r.sourceId;
    if (otherId === subjectId) continue; // self-loop
    const arr = byType.get(r.type) ?? [];
    arr.push({ relation: r, otherId, outgoing });
    byType.set(r.type, arr);
  }
  return RELATION_TYPES.filter((t) => byType.has(t)).map((type) => ({
    type,
    items: byType.get(type)!,
  }));
}

/**
 * The default count past which a relation group collapses to a single
 * "N related →" affordance in the local relations widget. Groups at or below it
 * render their neighbours inline.
 */
export const RELATION_COLLAPSE_THRESHOLD = 4;

/** Whether a group should collapse, given a threshold (defaults to the above). */
export function shouldCollapse(
  group: RelationGroup,
  threshold: number = RELATION_COLLAPSE_THRESHOLD,
): boolean {
  return group.items.length > threshold;
}

// ── Terms by locale ──────────────────────────────────────────────────────────

export interface LocaleTerms {
  locale: string;
  terms: Term[];
}

/** Group terms by locale, preserving first-seen locale order. */
export function termsByLocale(terms: Term[]): LocaleTerms[] {
  const map = new Map<string, Term[]>();
  for (const t of terms) {
    const arr = map.get(t.locale) ?? [];
    arr.push(t);
    map.set(t.locale, arr);
  }
  return [...map.entries()].map(([locale, ts]) => ({ locale, terms: ts }));
}
