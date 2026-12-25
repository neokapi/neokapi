// marks: what a mark means for a drawing, whoever draws it.
//
// Nothing here has words or icons. Each surface says these things in its own
// words (`words.ts` for a browser), and the phone reads the same rules.

import type {
  Passage,
  PassageMark,
  PassageMarkKind,
  PassageUnreadWhy,
} from "@neokapi/contract-types";
import { findingOutcomeTone, type FindingTone } from "../../lib/finding-severity";

/** The colour a mark is drawn in: a finding's tones, or the text's own ink. */
export type MarkTone = FindingTone | "plain";

/**
 * How a mark stands, as a colour. Only what a check raised is coloured. A term
 * that is used as its rule asks is calm, and so is one that waits for a
 * translation nobody has written.
 */
export function markTone(mark: PassageMark): MarkTone {
  switch (mark.kind) {
    case "term":
      if (mark.state === "used" || mark.state === "wanted" || !mark.state) {
        return mark.fails ? "destructive" : mark.suggested ? "muted" : "plain";
      }
      return findingOutcomeTone(mark);
    case "finding":
    case "voice":
      return findingOutcomeTone(mark);
    default:
      return "plain";
  }
}

/**
 * Whether a mark asks a reader to do something. A term used as its rule asks
 * is only worth knowing, so the line under it is enough.
 */
export function asksForSomething(mark: PassageMark): boolean {
  return mark.kind !== "term" || !!mark.fails || (!!mark.state && mark.state !== "used");
}

/**
 * Whether a mark only tells how a text came to be: a change that was made, or
 * an approval. Nearly every text has one, so they are listed at the place asked
 * for, and left out of the text around it.
 */
export function isHistory(mark: PassageMark): boolean {
  return mark.kind === "change" || isApproval(mark);
}

/** Whether a mark is the decision that approved a text. */
export function isApproval(mark: PassageMark): boolean {
  return mark.kind === "decision" && mark.state === "approved";
}

/** Whether a mark is the decision that rejected a text. */
export function isRejection(mark: PassageMark): boolean {
  return mark.kind === "decision" && mark.state === "rejected";
}

/**
 * The wording a mark proposes, where its title does not say it already. "Say
 * alert, not alarm" needs no "Use instead: alert" beneath it.
 */
export function wordingToShow(mark: PassageMark): string | undefined {
  const { suggestion, title } = mark;
  if (!suggestion) return undefined;
  const whole = suggestion.trim().replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const said = new RegExp(`(?<![\\p{L}\\p{N}])${whole}(?![\\p{L}\\p{N}])`, "iu").test(title);
  return said ? undefined : suggestion;
}

/** Whether something records how the text is laid out. */
export function laidOut(passage: Passage): boolean {
  return passage.ladder.some((s) => s.rung === "laid_out" && s.reached);
}

/** The kinds a check raises. With none of one, the text reads as checked and clean. */
const CHECKED: ReadonlySet<PassageMarkKind> = new Set(["term", "finding", "voice"]);

/**
 * The kinds of mark that are not in the answer and that a reader has to know
 * about. A check that does not run here is worth saying, and so is a read that
 * failed. A kind of record that nobody keeps here is not: there is nothing to
 * look for.
 */
export function unreadKinds(passage: Passage): Record<PassageUnreadWhy, PassageMarkKind[]> {
  const unread = passage.unread ?? [];
  const kinds = (why: PassageUnreadWhy) => unread.filter((u) => u.why === why).map((u) => u.kind);
  return {
    not_kept: kinds("not_kept").filter((kind) => CHECKED.has(kind)),
    failed: kinds("failed"),
  };
}
