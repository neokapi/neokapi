// The counts of questions that were read without them. Counting reads every
// text of a project, so a host can ask its questions first and answer how many
// texts each of them changes later (ProjectScreensPort.decideCounts).

import type { RuleDecision, RulesDecideView } from "./types";

/** The counts of a view whose questions are marked `uncounted`. */
export interface DecideCounts {
  /** The view that holds them. Those of an earlier read stand until the next is here. */
  view: RulesDecideView | null;
  status: "reading" | "read" | "failed";
  /** Read the questions and their counts again. */
  again?: () => void;
}

/** A question's key in the list: the suggestion's id, or a disagreement's first side's. */
export function decisionKey(d: RuleDecision): string {
  return d.id || `disagreement:${d.options[0]?.id ?? d.label}`;
}

/**
 * The question with the counts `counted` has for it. It stays uncounted where
 * the counts are of another question, or of one whose options have changed.
 */
export function withCounts(d: RuleDecision, counted: RulesDecideView | null): RuleDecision {
  if (!d.uncounted || !counted) return d;
  const key = decisionKey(d);
  const c = counted.decisions.find((other) => decisionKey(other) === key);
  const same =
    c &&
    !c.uncounted &&
    c.options.length === d.options.length &&
    c.options.every((o, i) => o.id === d.options[i].id && o.form === d.options[i].form);
  if (!same) return d;
  return {
    ...d,
    uncounted: false,
    chosen: c.chosen,
    consequence: c.consequence,
    reported: c.reported,
    also: c.also,
    ...(d.seen_at || d.seen_lost ? {} : { seen_at: c.seen_at, seen_lost: c.seen_lost }),
    options: d.options.map((o, i) => {
      const { blocks, files, consequence, reported, also } = c.options[i];
      return { ...o, blocks, files, consequence, reported, also };
    }),
  };
}
