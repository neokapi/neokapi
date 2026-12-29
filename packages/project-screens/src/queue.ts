// The review queue: everything that waits for a person's decision, as one
// list. The shapes are the host's own (Bowrain's GET /:ws/review/queue), so
// the queue is drawn from what the host answers.

import type { PassageAddress } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { shown, type Run } from "@neokapi/kapi-format";

/**
 * The kinds of item, in the order the queue lists them: what governs the
 * content before the content it governs.
 */
export const QUEUE_KINDS = ["change", "suggestion", "conflict", "source", "translation"] as const;

export type QueueKind = (typeof QUEUE_KINDS)[number];

/** A term proposed for the terms store. */
export interface QueueTerm {
  /** The item that decides it. */
  item: {
    kind: "concept" | "op" | "term_proposal" | "voice_rule";
    id: string;
    profile?: string;
  };
  /** The term in the project's own language. Empty for one that writes no term. */
  text: string;
  /** The term it takes the place of, for a proposed word rule. */
  avoid?: string;
  /** The term proposed in the entry's language. */
  translation?: string;
  definition?: string;
  /** How many blocks use the term, where that was counted. */
  blocks?: number;
  /** It changes a term the project has. */
  edit?: boolean;
  /** It changes a term of another project. */
  other_project?: boolean;
  /** How many other terms the same proposal writes. */
  more?: number;
  /** A term the proposal takes out of the project, and how many others. */
  removes?: string;
  removes_more?: number;
  /** How many links between terms it writes. */
  links?: number;
}

/** A word rule that repeated corrections suggest. */
export interface QueueCorrection {
  profile_id: string;
  term: string;
  replacement: string;
  dimension: string;
  corrections: number;
}

/** A source text that a push and the host disagree about. */
export interface QueueConflict {
  /**
   * `source` is a text that changed on the host and in its file. `removed` is a
   * text its file no longer has, after somebody changed it on the host.
   */
  field: "source" | "removed";
  /** The text the host holds. */
  server_runs: Run[];
  /** The text in the file. Absent where the file no longer has it. */
  pushed_runs?: Run[];
  /** The member who pushed the file. */
  by?: { id: string; name?: string };
  /** The tool that pushed it, where no member did. */
  tool?: string;
  /** Names the two texts. An answer sends it back, and holds for them alone. */
  revision: string;
}

/** One item of the queue. */
export interface QueueEntry {
  /** Names the item within its kind. */
  id: string;
  kind: QueueKind;
  /** Absent where the item belongs to no single project. */
  project?: string;
  project_name?: string;
  stream?: string;
  /** The place the item is about, the first where there are several. */
  place?: PassageAddress;
  /** What waits, in one line. */
  line: string;
  /** The reader wrote this change, and somebody else approves it. */
  own?: boolean;
  /** The reader wrote it, whoever decides it. */
  mine?: boolean;
  assignee?: { id: string; name: string; me?: boolean };
  /** Where a change stands. */
  state?: "draft" | "in_review" | "approved";
  /**
   * A proposed change to the source that can't be approved any more: its text
   * has changed since, already has the wording, or is gone.
   */
  outdated?: "changed" | "written" | "gone";
  block_id?: string;
  /** The language of a translation, or of a proposed term. */
  locale?: string;
  term?: QueueTerm;
  correction?: QueueCorrection;
  conflict?: QueueConflict;
  /** RFC 3339: when it began to wait. */
  at?: string;
}

/** What waits for the reader, by kind and by language. */
export interface QueueCounts {
  /** The kinds the reader may decide. A kind they may not decide is absent. */
  kinds: { kind: QueueKind; waiting: number }[];
  /** The waiting translations, by language. */
  languages: { locale: string; waiting: number }[];
}

/** One page of the queue. The counts come with the first. */
export interface QueuePage {
  entries: QueueEntry[];
  counts?: QueueCounts;
  /** Reads the next page. Absent on the last. */
  next?: string;
  /** The pinned collection the queue is narrowed to. */
  pinned?: { collection: string; name: string; blocks: number; capped?: boolean };
}

/**
 * A page as the host answered it, without the kinds this app has no screen for.
 * A server can be newer than the app a reader has open, and an item that cannot
 * be drawn is not counted either.
 */
export function knownKinds(page: QueuePage): QueuePage {
  const known = ({ kind }: { kind: string }) => (QUEUE_KINDS as readonly string[]).includes(kind);
  return {
    ...page,
    entries: page.entries.filter(known),
    counts: page.counts && { ...page.counts, kinds: page.counts.kinds.filter(known) },
  };
}

/** What the queue is narrowed to. */
export interface QueueFilter {
  kind?: QueueKind;
  locale?: string;
  /** The items assigned to the reader alone. */
  assigned?: "me";
}

/** The key of an item in the list, one project's items apart from another's. */
export function queueKey(e: Pick<QueueEntry, "kind" | "id" | "project">): string {
  return JSON.stringify([e.kind, e.project ?? "", e.id]);
}

/** How many items wait for the reader. */
export function queueTotal(counts: QueueCounts | undefined): number {
  return (counts?.kinds ?? []).reduce((n, k) => n + k.waiting, 0);
}

/** A proposal about words: a rule, a translation of a term, or a new term. */
export interface WordProposal {
  /** The term, or the wording to use. */
  text?: string;
  /** The wording it takes the place of. */
  avoid?: string;
  /** The term in another language. */
  translation?: string;
  /** It changes a term the project has. */
  edit?: boolean;
  /** It changes a term of another project. */
  other_project?: boolean;
  /** How many other terms the same proposal writes. */
  more?: number;
  /** A term it takes out of the terms, and how many others. */
  removes?: string;
  removes_more?: number;
  /** How many links between terms it writes. */
  links?: number;
}

/**
 * A proposal in one line, the same wherever it is shown, with each character a
 * reader would not see written as its code. It names everything the proposal
 * does: what it writes, what it removes and how many links it changes.
 */
export function proposalLine(words: WordProposal): string | undefined {
  const parts = [writeLine(words), removalLine(words), linksLine(words)].filter(Boolean);
  return parts.length > 0 ? parts.join(" · ") : undefined;
}

function removalLine({ removes, removes_more: more }: WordProposal): string | undefined {
  if (!removes) return undefined;
  const term = shown(removes);
  return more
    ? t("Remove “{term}” and {count, plural, one {# more term} other {# more terms}}", {
        term,
        count: more,
      })
    : t("Remove “{term}” from the terms", { term });
}

function linksLine({ links }: WordProposal): string | undefined {
  if (!links) return undefined;
  return t("Change {count, plural, one {# link} other {# links}} between terms", { count: links });
}

function writeLine(words: WordProposal): string | undefined {
  const { text, avoid, translation } = {
    text: words.text && shown(words.text),
    avoid: words.avoid && shown(words.avoid),
    translation: words.translation && shown(words.translation),
  };
  if (text && translation) {
    return t("Translate “{term}” as “{translation}”", { term: text, translation });
  }
  if (avoid) {
    return text
      ? t("Write “{use}”, not “{avoid}”", { use: text, avoid })
      : t("Avoid “{avoid}”", { avoid });
  }
  if (words.other_project) {
    return words.more
      ? t(
          "Change a term of another project and {count, plural, one {# more term} other {# more terms}}",
          { count: words.more },
        )
      : t("Change a term of another project");
  }
  if (!text) return undefined;
  if (words.more) {
    return words.edit
      ? t("Change “{term}” and {count, plural, one {# more term} other {# more terms}}", {
          term: text,
          count: words.more,
        })
      : t("Add “{term}” and {count, plural, one {# more term} other {# more terms}}", {
          term: text,
          count: words.more,
        });
  }
  return words.edit
    ? t("Change the term “{term}”", { term: text })
    : t("Add “{term}” to the terms", { term: text });
}

/** What waits, in one line in the reader's language where the entry says enough. */
export function entryLine({ term, correction, line }: QueueEntry): string {
  const said = correction
    ? proposalLine({ text: correction.replacement, avoid: correction.term })
    : term && proposalLine(term);
  return said ?? shown(line);
}
