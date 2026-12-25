// The words for what a passage carries as codes (kapi.passage/v1): the kinds of
// mark, how one stands, and what was not read. Each table is typed over the
// whole vocabulary, so a value added to the contract does not compile until it
// has a phrase. Which of them a reader is told, and in what colour, is the same
// on every surface (@neokapi/ui-primitives, components/passage/marks.ts).
import {
  PASSAGE_UNREAD_WHYS,
  type Passage,
  type PassageMark,
  type PassageMarkKind,
  type PassageTermState,
  type PassageUnit,
  type PassageUnreadWhy,
} from "@neokapi/contract-types";
import { unreadKinds } from "@neokapi/ui-primitives/components/passage/marks.ts";
import type Ionicons from "@expo/vector-icons/Ionicons";
import type { ComponentProps } from "react";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { listOf } from "./feed";
import { entryOf, reasonLabel } from "./labels";

type IconName = ComponentProps<typeof Ionicons>["name"];

/** How a kind of mark is drawn and named: one of them, and all of them in a list. */
interface MarkKind {
  icon: IconName;
  one: () => string;
  many: () => string;
}

export const MARK_KINDS: Record<PassageMarkKind, MarkKind> = {
  term: { icon: "pricetag-outline", one: () => t("Term"), many: () => t("terms") },
  finding: { icon: "warning-outline", one: () => t("Finding"), many: () => t("findings") },
  voice: {
    icon: "chatbubble-ellipses-outline",
    one: () => t("Voice"),
    many: () => t("voice", "what a check looks at, in a list"),
  },
  proposal: { icon: "create-outline", one: () => t("Proposal"), many: () => t("proposals") },
  decision: {
    icon: "checkmark-done-outline",
    one: () => t("Decision"),
    many: () => t("decisions"),
  },
  change: { icon: "time-outline", one: () => t("Change"), many: () => t("changes") },
  note: { icon: "document-text-outline", one: () => t("Note"), many: () => t("notes") },
};

const TERM_STATES: Record<PassageTermState, () => string> = {
  used: () => t("Used as asked"),
  missed: () => t("Missing in the translation"),
  wanted: () => t("To use in the translation"),
  avoid: () => t("Word to avoid"),
};

const DECIDED: Record<string, () => string> = {
  approved: () => t("Approved"),
  rejected: () => t("Rejected"),
};

/** How a mark stands, in a few words, where its kind stands in any way. */
export function markOutcome(mark: PassageMark): string | undefined {
  if (mark.suggested) return t("Suggested rule");
  if (mark.fails) return t("Fails the check");
  switch (mark.kind) {
    case "term":
      return entryOf(TERM_STATES, mark.state ?? "")?.();
    case "finding":
    case "voice":
      return t("Reports only");
    case "decision":
      return entryOf(DECIDED, mark.state ?? "")?.();
    default:
      return undefined;
  }
}

/** Why a decision was made, where its reasons are recorded. */
export function markReasons(mark: PassageMark): string | undefined {
  return mark.reasons?.length ? listOf(mark.reasons.map(reasonLabel), activeLocale()) : undefined;
}

/** What a reader has to know about the kinds of mark that are not in the answer. */
export function notRead(passage: Passage): string[] {
  const kinds = unreadKinds(passage);
  const said: Record<PassageUnreadWhy, (names: string) => string> = {
    not_kept: (names) => t("Not checked here: {kinds}", { kinds: names }),
    failed: (names) => t("Could not be read this time: {kinds}", { kinds: names }),
  };
  return PASSAGE_UNREAD_WHYS.flatMap((why) => {
    if (kinds[why].length === 0) return [];
    const names = kinds[why].map((kind) => MARK_KINDS[kind].many());
    return [said[why](listOf(names, activeLocale()))];
  });
}

/** What a reader of the place needs to know about its text, one line each. */
export function placeFacts(unit: PassageUnit, missing: boolean): string[] {
  const text = unit.edition && !missing ? unit.edition : unit.source;
  const others = unit.cell?.others ?? 0;
  return [
    missing ? t("Not translated yet") : "",
    unit.repeats
      ? t("The same text as in another cell")
      : unit.fixed
        ? t("The same in every language")
        : "",
    others > 0
      ? t("{count, plural, one {Also in # other cell} other {Also in # other cells}}", {
          count: others,
        })
      : "",
    text.stale ? t("The original has changed since") : "",
    text.waiting ? t("Waiting for approval") : "",
  ].filter(Boolean);
}
