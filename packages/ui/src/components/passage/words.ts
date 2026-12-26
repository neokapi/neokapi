// words: the plain words for every code a passage carries.
//
// The answer gives kinds, rungs and reasons as codes, so each surface can say
// them in its reader's language. Each table below is typed over the whole
// vocabulary, so a value added to the contract does not compile until it has a
// phrase here. The phrases are getters, read while drawing, so a change of
// language repaints a view that is already open.

import {
  PASSAGE_UNREAD_WHYS,
  type Passage,
  type PassageMark,
  type PassageMarkKind,
  type PassageRung,
  type PassageStep,
  type PassageTermState,
  type PassageUnreadWhy,
  type PassageWhy,
} from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import {
  AudioLines,
  BookMarked,
  History,
  PencilLine,
  Stamp,
  StickyNote,
  TriangleAlert,
} from "lucide-react";
import type { ComponentType } from "react";
import { formatList } from "../../lib/list";
import { formatLocale } from "../../lib/locale-name";
import { reasonLabel } from "../review/ProvenanceCard";
import { statusMeta } from "../ui/status-badge";
import { unreadKinds } from "./marks";
import type { TextSide } from "./place";
import { parseEditionKey } from "@neokapi/kapi-format";

/** What a kind of mark is called and drawn with. */
export interface MarkKindMeta {
  icon: ComponentType<{ className?: string; "aria-hidden"?: boolean }>;
  /** The kind's name in a sentence, for all marks of it. */
  readonly many: string;
  /** What the button to the thing itself says. */
  readonly open: string;
}

export const MARK_KINDS: Record<PassageMarkKind, MarkKindMeta> = {
  term: {
    icon: BookMarked,
    get many() {
      return t("terms", "recorded about a text, in a list");
    },
    get open() {
      return t("Open the term");
    },
  },
  finding: {
    icon: TriangleAlert,
    get many() {
      return t("findings", "recorded about a text, in a list");
    },
    get open() {
      return t("Open the rule");
    },
  },
  voice: {
    icon: AudioLines,
    get many() {
      return t("voice", "recorded about a text, in a list");
    },
    get open() {
      return t("Open the rule");
    },
  },
  proposal: {
    icon: PencilLine,
    get many() {
      return t("proposals", "recorded about a text, in a list");
    },
    get open() {
      return t("Open the proposal");
    },
  },
  decision: {
    icon: Stamp,
    get many() {
      return t("decisions", "recorded about a text, in a list");
    },
    get open() {
      return t("Open the decision");
    },
  },
  change: {
    icon: History,
    get many() {
      return t("changes", "recorded about a text, in a list");
    },
    get open() {
      return t("Open the change");
    },
  },
  note: {
    icon: StickyNote,
    get many() {
      return t("notes", "recorded about a text, in a list");
    },
    get open() {
      return t("Open the note");
    },
  },
};

/** What a kind of mark is called, for one mark of it. */
export function markKindName(kind: PassageMarkKind): string {
  switch (kind) {
    case "term":
      return t("Term", "recorded about a text");
    case "finding":
      return t("Finding", "recorded about a text");
    case "voice":
      return t("Voice", "recorded about a text");
    case "proposal":
      return t("Proposal", "recorded about a text");
    case "decision":
      return t("Decision", "recorded about a text");
    case "change":
      return t("Change", "recorded about a text");
    case "note":
      return t("Note", "recorded about a text");
  }
}

/** Why a decision was made, in the reader's words, where its reasons are recorded. */
export function markReasons(mark: PassageMark): string | undefined {
  return mark.reasons?.length ? formatList(mark.reasons.map(reasonLabel)) : undefined;
}

/** What a mark does to a check, in a word, for the kinds a check raises. */
export function markOutcome(mark: PassageMark): string | undefined {
  if (mark.suggested) return t("Suggested rule");
  if (mark.fails) return t("Fails the check");
  if (mark.kind === "term") return TERM_STATES[mark.state as PassageTermState]?.text;
  if (mark.kind === "finding" || mark.kind === "voice") return t("Reports only");
  return undefined;
}

const TERM_STATES: Record<PassageTermState, { readonly text: string }> = {
  used: {
    get text() {
      return t("Used as required", "how a term stands in a text");
    },
  },
  missed: {
    get text() {
      return t("Missing in the translation", "how a term stands in a text");
    },
  },
  wanted: {
    get text() {
      return t("To use in the translation", "how a term stands in a text");
    },
  },
  avoid: {
    get text() {
      return t("Word to avoid", "how a term stands in a text");
    },
  },
};

/** What each way of showing a passage is called. */
export function rungName(rung: PassageRung): string {
  switch (rung) {
    case "live":
      return t("Live in the app", "how a text is shown");
    case "rendered":
      return t("As published", "how a text is shown");
    case "laid_out":
      return t("Shown as plain layout", "how a text is shown");
    case "neighbours":
      return t("Nearby text only", "how a text is shown");
  }
}

/** What the status of a text is called, on the ladder of its side. */
export function statusName(side: TextSide, status: string): string {
  // A translation nobody has recorded, which holds the original's text.
  if (status === "untranslated") return t("Not translated yet");
  return statusMeta(side === "source" ? "source" : "content", status).label;
}

/** A better view of the same text, and why the reader does not have it. */
export interface MissingView {
  step: PassageStep;
  why: string;
}

/**
 * The better views that exist for this kind of content and are not here. A
 * view the content does not have at all, such as a running component for a
 * guide, is not missing, so a reader who has the best there is hears nothing.
 */
export function missingViews(passage: Passage, shown: PassageRung): MissingView[] {
  const at = passage.ladder.findIndex((s) => s.rung === shown);
  return passage.ladder.slice(0, Math.max(0, at)).flatMap((step) => {
    const why = step.reached ? t("This screen cannot show it.") : whyMissing(step.why);
    return why ? [{ step, why }] : [];
  });
}

function whyMissing(why: PassageWhy | undefined): string | undefined {
  switch (why) {
    case "no_host":
      return t("Nobody has set up where the app can be seen running.");
    case "no_copy":
      return t("There is no copy of the published page here.");
    case "no_table":
      return t("The copy of the published page here leaves out how the table is laid out.");
    case "no_component":
    case "no_rendering":
    case "no_structure":
    case undefined:
      return undefined;
  }
}

/** What a reader has to know about the kinds of mark that are not in the answer. */
export function notRead(passage: Passage): { why: PassageUnreadWhy; text: string }[] {
  const kinds = unreadKinds(passage);
  const names = (why: PassageUnreadWhy) => formatList(kinds[why].map((k) => MARK_KINDS[k].many));
  const failed = names("failed");
  const unchecked = names("not_kept");
  const said: Record<PassageUnreadWhy, string> = {
    not_kept: unchecked && t("Not checked here: {kinds}", { kinds: unchecked }),
    failed: failed && t("Could not be read this time: {kinds}", { kinds: failed }),
  };
  return PASSAGE_UNREAD_WHYS.flatMap((why) => (said[why] ? [{ why, text: said[why] }] : []));
}

/**
 * The name of an edition: its language, with the tone or the channel that sets
 * it apart from the plain edition in that language.
 */
export function editionName(edition: string | undefined, uiLocale?: string): string {
  if (!edition) return t("Original", "the document's own text");
  const { locale, tone, channel } = parseEditionKey(edition);
  const name = formatLocale(locale, uiLocale ? { uiLocale } : {}).name;
  const parts = [tone, channel].filter(Boolean);
  return parts.length > 0 ? `${name} (${parts.join(", ")})` : name;
}
