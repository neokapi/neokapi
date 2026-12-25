// Review's one list: the questions about suggestions and the texts that wait
// for a person, as the entries the shared ReviewView draws. The questions come
// first, then the original text, then the translations.

import type { BlockRead, ChangeRef } from "@neokapi/contract-types";
import {
  docPath,
  editionContent,
  readBlock,
  type ChangePort,
  type EditionContent,
} from "@neokapi/editor";
import {
  queueKey,
  type QueueCounts,
  type QueueEntry,
  type QueueFilter,
  type RuleDecision,
} from "@neokapi/project-screens";
import type { ReviewItem, ReviewLanguage } from "../types/api";

/** What the list is narrowed to. A part that is left out narrows nothing. */
export interface ReviewNarrowing extends Pick<QueueFilter, "kind" | "locale"> {
  collection?: string;
  /** The translations with findings, or the ones that pass every check. */
  findings?: "with" | "without";
}

/** An entry, with the text of the project it stands for when it is one. */
export interface Waiting {
  key: string;
  entry: QueueEntry;
  text?: ReviewItem;
}

/** Names a text among the ones that wait. */
export const textId = (it: ReviewItem): string => `${it.locale}:${it.file}:${it.key}`;

/** A question's id: its suggestion's, or the first side's of a disagreement. */
export const questionId = (d: RuleDecision): string =>
  d.id || (d.options.find((o) => o.id)?.id ?? "");

export function questionEntry(d: RuleDecision): Waiting {
  const entry: QueueEntry = {
    id: questionId(d),
    kind: "suggestion",
    // A disagreement asks the same of every pair, so its row says which word it is about.
    line: d.sentence || [d.question, d.label].filter(Boolean).join(" "),
  };
  return { key: queueKey(entry), entry };
}

export function textEntry(it: ReviewItem): Waiting {
  const entry: QueueEntry = {
    id: textId(it),
    kind: it.is_source ? "source" : "translation",
    line: it.source,
    block_id: it.key,
    ...(!it.is_source && { locale: it.locale }),
  };
  return { key: queueKey(entry), entry, text: it };
}

/**
 * The texts in the order they wait. The original text comes first, as `kapi
 * status --review` lists it. A translation follows its language, and the ones
 * with findings lead there.
 */
export function orderTexts(
  items: readonly ReviewItem[],
  languages: readonly ReviewLanguage[],
): ReviewItem[] {
  const rank = new Map(languages.map((l, i) => [l.language, i]));
  const at = (it: ReviewItem) => rank.get(it.locale) ?? languages.length;
  return [...items].sort(
    (a, b) =>
      Number(!a.is_source) - Number(!b.is_source) ||
      (a.is_source ? 0 : at(a) - at(b) || a.locale.localeCompare(b.locale)) ||
      (a.is_source ? 0 : Number(!a.has_findings) - Number(!b.has_findings)) ||
      a.file.localeCompare(b.file) ||
      a.key.localeCompare(b.key),
  );
}

/** Whether a text stands where the list is narrowed to, whatever its kind and language. */
function stands(it: ReviewItem, n: ReviewNarrowing): boolean {
  if (n.collection && (it.collection ?? "") !== n.collection) return false;
  // The checks read translations alone.
  return !n.findings || (!it.is_source && it.has_findings === (n.findings === "with"));
}

/** Whether the list holds a text: a language narrows the translations alone. */
export function listsText(it: ReviewItem, n: ReviewNarrowing): boolean {
  if (n.kind && n.kind !== (it.is_source ? "source" : "translation")) return false;
  return stands(it, n) && (!!it.is_source || !n.locale || it.locale === n.locale);
}

/** Whether the list holds the questions, which belong to no collection. */
export function listsQuestions(n: ReviewNarrowing): boolean {
  return (!n.kind || n.kind === "suggestion") && !n.collection && !n.findings;
}

/** What waits, narrowed: `texts` in their order. */
export function waitingList(
  questions: readonly RuleDecision[],
  texts: readonly ReviewItem[],
  n: ReviewNarrowing,
): Waiting[] {
  return [
    ...(listsQuestions(n) ? questions.map(questionEntry) : []),
    ...texts.filter((it) => listsText(it, n)).map(textEntry),
  ];
}

/** What the filters say waits. The languages count every translation of the collection. */
export function waitingCounts(
  questions: readonly RuleDecision[],
  texts: readonly ReviewItem[],
  languages: readonly ReviewLanguage[],
  n: ReviewNarrowing,
): QueueCounts {
  const here = texts.filter((it) => stands(it, n));
  const count = (kind: ReviewNarrowing["kind"]) =>
    here.filter((it) => listsText(it, { ...n, kind })).length;
  const byLanguage = new Map<string, number>();
  for (const it of here) {
    if (!it.is_source) byLanguage.set(it.locale, (byLanguage.get(it.locale) ?? 0) + 1);
  }
  const order = languages.map((l) => l.language);
  const at = (l: string) => (order.includes(l) ? order.indexOf(l) : order.length);
  return {
    kinds: [
      {
        kind: "suggestion",
        waiting: listsQuestions({ ...n, kind: undefined }) ? questions.length : 0,
      },
      { kind: "source", waiting: count("source") },
      { kind: "translation", waiting: count("translation") },
    ],
    languages: [...byLanguage]
      .map(([locale, waiting]) => ({ locale, waiting }))
      .sort((a, b) => at(a.locale) - at(b.locale) || a.locale.localeCompare(b.locale)),
  };
}

/**
 * The address of a row's text: its source document, the key that document has
 * for it, and the language of a translation. In the file of the translation the
 * same key can name another text, once the source has gained or lost one.
 */
export const rowRef = (item: ReviewItem): ChangeRef => ({
  doc: docPath(item.relative ?? item.file),
  block: item.key,
  ...(!item.is_source && { edition: item.locale }),
});

/** The text of a row as a read gives it: its address and revision, and what it takes. */
export interface RowRead extends EditionContent {
  ops: BlockRead["ops"];
  /** The original of a translation. */
  original?: { rev: string; text: string };
}

/** Read the text of a row at its address, a translation beside its original. */
export async function readRow(client: ChangePort, item: ReviewItem): Promise<RowRead | null> {
  const { doc, block, edition } = rowRef(item);
  const read = await readBlock(client, doc, block, edition ? { editions: [edition] } : undefined);
  if (!read) return null;
  if (item.is_source) return { ...editionContent(read)!, ops: read.ops };
  const locale = item.locale.toLowerCase();
  const held = Object.keys(read.editions ?? {}).find((k) => k.toLowerCase() === locale);
  const content = held && editionContent(read, held);
  if (!content) return null;
  return { ...content, ops: read.ops, original: { rev: read.rev, text: read.text } };
}

/**
 * Whether a text still reads as its row lists it. A row collapses whitespace
 * and cuts a long text short with an ellipsis, so a long text still reads so
 * when it begins with what the row shows.
 */
export function stillListed(text: string, listed: string | undefined): boolean {
  if (listed === undefined) return false;
  const collapse = (s: string) => s.split(/\s+/).filter(Boolean).join(" ");
  const now = collapse(text);
  const row = collapse(listed);
  if (now === row) return true;
  if (!row.endsWith("…")) return false;
  // The row is cut by bytes, which can split a character; what is left of it
  // reads as a replacement character.
  const head = row.slice(0, -1).replace(/\uFFFD+$/, "");
  return head.length > 0 && now.startsWith(head);
}
