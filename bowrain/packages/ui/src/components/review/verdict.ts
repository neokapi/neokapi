import { t } from "@neokapi/i18n-react/runtime";
import type { CheckIssue, TermCompliance } from "../../types/api";

/**
 * Whether a waiting translation clears the bars the server applies when it is
 * approved with the rest that pass. This mirrors shipstate.blockApproveBlocker
 * over the evidence the queue's entry carries, so a reviewer reads the reasons
 * the bulk pass reports.
 */

/** What the server judges a translation on. */
export interface Judged {
  /** The findings of the rule-based checks. */
  issues: CheckIssue[];
  /**
   * The terms verdict: `not_governed` where no terms apply to the language, and
   * `""` where they do and the target had nothing to check.
   */
  termCompliance: TermCompliance;
  /**
   * The voice bar, present wherever a voice profile governs the language, and
   * the latest score, present once something scored the translation.
   */
  voiceScore?: number;
  voiceBar?: number;
}

/**
 * `passing` clears every bar. `failing` misses one. `not_checked` misses none,
 * and a bar that applies to the language has no result for it, so the server
 * leaves it for a person.
 */
export type Verdict = "failing" | "not_checked" | "passing";

type Bar = "checks" | "terms" | "voice";

/** The bars a translation misses, in the order the server applies them. */
export function missedBars(j: Judged): Bar[] {
  const missed: Bar[] = [];
  if (j.issues.some((i) => i.severity === "error")) missed.push("checks");
  if (j.termCompliance === "violation") missed.push("terms");
  if (j.voiceScore !== undefined && j.voiceBar !== undefined && j.voiceScore < j.voiceBar) {
    missed.push("voice");
  }
  return missed;
}

/** The bars that apply to the language and have no result for the translation. */
export function uncheckedBars(j: Judged): Bar[] {
  const unchecked: Bar[] = [];
  if (j.termCompliance === "") unchecked.push("terms");
  if (j.voiceBar !== undefined && j.voiceScore === undefined) unchecked.push("voice");
  return unchecked;
}

/** Why each bar with no result has none, in a sentence for each. */
export function uncheckedReasons(j: Judged): string[] {
  return uncheckedBars(j).map((bar) =>
    bar === "terms"
      ? t("This block has nothing to compare with the terms.")
      : t("This wording has no voice score yet."),
  );
}

export function verdictOf(j: Judged): Verdict {
  if (missedBars(j).length > 0) return "failing";
  return uncheckedBars(j).length > 0 ? "not_checked" : "passing";
}

function barName(bar: Bar): string {
  switch (bar) {
    case "checks":
      return t("checks", "a bar a translation is held to");
    case "terms":
      return t("terms", "a bar a translation is held to");
    case "voice":
      return t("voice", "a bar a translation is held to");
  }
}

/**
 * The verdict as one phrase, with the bars it turns on. `found` is how many
 * findings are listed below: a translation can clear every bar and have some.
 */
export function verdictLabel(j: Judged, found = 0): string {
  const missed = missedBars(j);
  if (missed.length > 0) return t("Fails: {bars}", { bars: missed.map(barName).join(", ") });
  const unchecked = uncheckedBars(j);
  if (unchecked.length > 0) {
    return t("Not checked: {bars}", { bars: unchecked.map(barName).join(", ") });
  }
  if (found > 0) {
    return t("{count, plural, one {# finding} other {# findings}}", { count: found });
  }
  return t("Passes every check");
}

/** The bars that govern nothing in the language, for the verdict's tooltip. */
export function verdictDetail(j: Judged): string | undefined {
  const none = [
    j.termCompliance === "not_governed" && t("No terms apply to this language."),
    j.voiceBar === undefined && t("No voice profile applies to this language."),
  ].filter((s): s is string => !!s);
  return none.length > 0 ? none.join(" ") : undefined;
}
