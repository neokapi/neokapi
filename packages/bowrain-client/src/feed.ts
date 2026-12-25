/**
 * Reading a project's feed: which relayed events mean a new entry, the day an
 * entry falls on in the reader's time zone, and the one count a row leads
 * with. Labels and units belong to each client's catalog; nothing here
 * produces a sentence.
 */

import type { FeedEntry, FeedSample, FeedStanding, FeedText } from "./types.ts";

/**
 * The event types the server files feed entries from. A change event of one of
 * these types on the workspace event stream (`GET /:ws/events?project=`) means
 * the feed has a new or updated entry.
 */
export const FEED_SOURCE_EVENTS: readonly string[] = [
  "connector.push.completed",
  "content.changed",
  "convergence.activity.summarized",
  "review.decided",
  "review.bulk_approved",
  "recipe.changed",
  "context.recorded",
  "voice.profile.updated",
  "voice.rule_promoted",
  "voice.rule_auto_promoted",
  "voice.rule_rejected",
  "brand.rule.demoted",
];

/** Whether a relayed event's type files or updates a feed entry. */
export function isFeedSourceEvent(type: string): boolean {
  return (
    FEED_SOURCE_EVENTS.includes(type) ||
    type.startsWith("changeset.") ||
    type.startsWith("concept.")
  );
}

/** The entries of one day in the reader's time zone, newest first. */
export interface FeedDay {
  /** The local date, as YYYY-MM-DD. */
  key: string;
  /** Days before today: 0 is today, 1 yesterday. */
  daysAgo: number;
  /** Midnight of the day, local time. */
  date: Date;
  entries: FeedEntry[];
}

function localKey(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

function midnight(d: Date): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate());
}

/**
 * Group entries by their local day, keeping the server's order. Entries with
 * an unreadable time are left out.
 */
export function groupFeedByDay(entries: readonly FeedEntry[], now: Date = new Date()): FeedDay[] {
  const today = midnight(now).getTime();
  const days: FeedDay[] = [];
  for (const entry of entries) {
    const at = new Date(entry.at);
    if (Number.isNaN(at.getTime())) continue;
    const key = localKey(at);
    let day: FeedDay | undefined = days[days.length - 1];
    if (!day || day.key !== key) {
      day = days.find((d) => d.key === key);
      if (!day) {
        const date = midnight(at);
        day = {
          key,
          date,
          daysAgo: Math.round((today - date.getTime()) / 86_400_000),
          entries: [],
        };
        days.push(day);
      }
    }
    day.entries.push(entry);
  }
  return days;
}

/**
 * The context operations a context change counts beside its item kinds, in the
 * order a sentence picks its verb. `propose` counts what waits for review, so
 * it leads only when nothing in the change is in force.
 */
export const CONTEXT_OPERATIONS: readonly string[] = [
  "add",
  "edit",
  "keep",
  "drop",
  "retire",
  "attest",
  "propose",
];

/** What a context change did, for its sentence. */
export interface ContextChangeLead {
  /** The operation the sentence names, one of CONTEXT_OPERATIONS. */
  op: string;
  /** How many items that operation covers, and their unit. */
  count: FeedCount;
  /** How many more wait for review. Zero when the sentence says so itself. */
  waiting: number;
}

/**
 * The operation a context change's sentence leads with and its own count, so
 * an operation in force is never counted together with one that waits. What an
 * agent adds is a suggestion and counts as proposed. Undefined when the entry
 * holds no operation this client knows.
 */
export function contextChangeLead(entry: FeedEntry): ContextChangeLead | undefined {
  const c = entry.counts ?? {};
  const n = (op: string) => {
    if (entry.actor.kind === "agent") {
      if (op === "add") return 0;
      if (op === "propose") return (c.add ?? 0) + (c.propose ?? 0);
    }
    return c[op] ?? 0;
  };
  const op = CONTEXT_OPERATIONS.find((o) => n(o) > 0);
  if (!op) return undefined;
  const kinds = Object.keys(c).filter((k) => c[k] > 0 && !CONTEXT_OPERATIONS.includes(k));
  return {
    op,
    count: { key: kinds.length === 1 ? kinds[0] : "items", n: n(op) },
    waiting: op === "propose" ? 0 : n("propose"),
  };
}

/** Tells a named item from every other one. */
const whatOf = (s: FeedSample) => JSON.stringify([s.kind, s.term, s.replacement, s.text]);

/**
 * The items a context change names, each once, and how many more its counts
 * hold. A push that records a rule and keeps it names the rule for each of the
 * two operations.
 */
export function contextSamples(entry: FeedEntry): { samples: FeedSample[]; more: number } {
  const named = entry.samples ?? [];
  const total = CONTEXT_OPERATIONS.reduce((n, op) => n + (entry.counts?.[op] ?? 0), 0);
  return {
    samples: named.filter((s, i) => named.findIndex((o) => whatOf(o) === whatOf(s)) === i),
    more: Math.max(0, total - named.length),
  };
}

/**
 * How many texts a review entry is about, of the `decisions` it counts. A text
 * somebody changes and then approves is one.
 */
export function reviewedTexts(entry: FeedEntry, decisions: number): number {
  return Math.min(decisions, entry.text_count ?? decisions);
}

/** Whether a sample states a word rule, whose `term` is the word to avoid. Any other names what changed. */
export function statesWordRule(sample: FeedSample): boolean {
  return sample.kind === "term_rule" || sample.kind === "voice_rule";
}

/** The review decisions a review summary counts. */
const REVIEW_COUNTS = [
  "approved",
  "rejected",
  "unreviewed",
  "edited",
  "bulk_approved",
  "source_accepted",
  "source_declined",
];

/** One count and what it counts, such as `{ key: "blocks", n: 40 }`. */
export interface FeedCount {
  key: string;
  n: number;
}

/**
 * The count a row leads with, or undefined when the entry has none worth a
 * place on the row. The key names a unit the client's catalog words.
 */
export function mainCount(entry: FeedEntry): FeedCount | undefined {
  const c = entry.counts ?? {};
  const pick = (key: string): FeedCount | undefined =>
    c[key] !== undefined ? { key, n: c[key] } : undefined;
  switch (entry.kind) {
    case "push":
      return pick("blocks") ?? pick("files");
    case "convergence_activity":
      return pick("produced");
    case "review_summary": {
      const n = REVIEW_COUNTS.reduce((sum, k) => sum + (c[k] ?? 0), 0);
      return n > 0 ? { key: "decisions", n } : undefined;
    }
    case "context_change": {
      const kinds = Object.keys(c).filter((k) => !CONTEXT_OPERATIONS.includes(k));
      if (kinds.length === 1) return pick(kinds[0]);
      const n = CONTEXT_OPERATIONS.reduce((sum, k) => sum + (c[k] ?? 0), 0);
      return n > 0 ? { key: "items", n } : undefined;
    }
    case "coverage_milestone":
      return pick("percent");
    default: {
      const first = Object.entries(c).find(([, n]) => n > 0);
      return first ? { key: first[0], n: first[1] } : undefined;
    }
  }
}

/** The counts an entry holds, non-zero, in a stable order for a detail view. */
export function countsOf(entry: FeedEntry): FeedCount[] {
  return Object.entries(entry.counts ?? {})
    .filter(([, n]) => n !== 0)
    .map(([key, n]) => ({ key, n }))
    .sort((a, b) => a.key.localeCompare(b.key));
}

/** Why a run stopped, where the rest of its work waits for a review. */
const WAITS_FOR_REVIEW: readonly (string | undefined)[] = [
  undefined,
  "",
  "no_progress",
  "checks_failing",
];

/**
 * Whether an entry records nothing a reader acts on. That is a push that wrote no
 * text, removed no file, brought none back and sent nothing for review, and a run
 * that drafted nothing because everything is up to date or waits for a review. The
 * server runs after every change. A run that failed, or stopped on something else,
 * is kept.
 */
export function isQuietEntry(entry: FeedEntry): boolean {
  const c = entry.counts ?? {};
  if (entry.kind === "push") {
    return c.blocks === 0 && !c.files_removed && !c.files_returned && !c.source_proposed;
  }
  return (
    entry.kind === "convergence_activity" &&
    (c.produced ?? 0) === 0 &&
    (entry.state === "converged" ||
      entry.state === undefined ||
      (entry.state === "parked" && WAITS_FOR_REVIEW.includes(entry.stall_reason)))
  );
}

/**
 * One card of the feed, newest entry first: an entry, one actor's entries of one
 * kind close together in time, their pushes of one day, or the steps of one change
 * set. `entries[0]` is the one the card shows.
 */
export interface FeedCard {
  key: string;
  entries: FeedEntry[];
}

/** How close together entries of one actor and kind fold into one card. */
export const FOLD_WINDOW_MS = 30 * 60 * 1000;

/** The kinds of which one actor's entries fold together; the others stand alone. */
const FOLDING_KINDS = ["push", "convergence_activity", "context_change", "recipe_change"];

/** What the entries of one card have in common, or undefined for one that stands alone. */
function foldKey(e: FeedEntry): string | undefined {
  if (e.kind === "change_set") return e.link.id && JSON.stringify([e.kind, e.link.id]);
  // The numbers of a decision are of that one alone.
  if (!FOLDING_KINDS.includes(e.kind) || (e.led_to && !e.led_to.uncounted)) return undefined;
  const { kind, id, name } = e.actor;
  // The pushes of a day to one stream are one card, however far apart they are.
  const day = e.kind === "push" ? [localKey(new Date(e.at)), e.stream] : [];
  return JSON.stringify([e.kind, e.project?.id, kind, id, name, ...day]);
}

/** Whether every entry with one key belongs on one card, whatever time lies between them. */
const foldsWhole = (e: FeedEntry) => e.kind === "change_set" || e.kind === "push";

/**
 * The cards of a page of entries, in the server's order: quiet entries are
 * dropped, one actor's entries of a folding kind in one project fold together
 * within FOLD_WINDOW_MS of the card's newest, their pushes within the day, and the
 * steps of a change set always, whoever took them.
 */
export function foldFeed(entries: readonly FeedEntry[]): FeedCard[] {
  const cards: FeedCard[] = [];
  const open = new Map<string, FeedCard>();
  for (const entry of entries) {
    if (isQuietEntry(entry)) continue;
    const key = foldKey(entry);
    const into = key ? open.get(key) : undefined;
    if (
      into &&
      (foldsWhole(entry) || Date.parse(into.entries[0].at) - Date.parse(entry.at) <= FOLD_WINDOW_MS)
    ) {
      into.entries.push(entry);
      continue;
    }
    const card = { key: entry.id, entries: [entry] };
    cards.push(card);
    if (key) open.set(key, card);
  }
  return cards;
}

/** What several entries counted, together. */
function sumCounts(entries: readonly FeedEntry[]): Record<string, number> {
  const sum: Record<string, number> = {};
  for (const e of entries) {
    for (const [key, n] of Object.entries(e.counts ?? {})) sum[key] = (sum[key] ?? 0) + n;
  }
  return sum;
}

/**
 * What several context changes did together. Somebody who saves one voice profile
 * three times edited one, so where the changes name everything they touched, each
 * thing counts once for an operation and once for its kind.
 */
function sumContext(entries: readonly FeedEntry[]): Pick<FeedEntry, "counts" | "samples"> {
  const counts = sumCounts(entries);
  const samples = entries.flatMap((e) => e.samples ?? []);
  const { samples: named, more } = contextSamples({ ...entries[0], counts, samples });
  if (more > 0 || named.length === samples.length || samples.some((s) => !s.operation)) {
    return { counts, samples };
  }
  const once: Record<string, number> = {};
  for (const s of named) once[s.kind] = (once[s.kind] ?? 0) + 1;
  const done = (s: FeedSample) => `${s.operation} ${whatOf(s)}`;
  for (const { operation = "" } of samples.filter(
    (s, i) => samples.findIndex((o) => done(o) === done(s)) === i,
  )) {
    once[operation] = (once[operation] ?? 0) + 1;
  }
  return { counts: once, samples };
}

/** What several runs drafted in each language, and how each stands after the newest of them. */
function sumStanding(entries: readonly FeedEntry[]): FeedStanding[] {
  const sum = new Map<string, FeedStanding>();
  for (const e of entries) {
    for (const s of e.standing ?? []) {
      const had = sum.get(s.locale);
      sum.set(s.locale, had ? { ...had, produced: (had.produced ?? 0) + (s.produced ?? 0) } : s);
    }
  }
  return [...sum.values()];
}

/** How many texts a card shows. */
const CARD_TEXTS = 3;

/**
 * The texts of several entries, each once, as the newest of them left it and with
 * what it said before the oldest. The ones that changed come before the new ones.
 */
function mergeTexts(entries: readonly FeedEntry[]): FeedText[] {
  const texts = new Map<string, FeedText>();
  for (const text of entries.flatMap((e) => e.texts ?? [])) {
    const { doc, block } = text.place;
    const key = JSON.stringify([doc, block, text.locale]);
    const newer = texts.get(key);
    texts.set(key, newer ? { ...newer, was: text.was } : text);
  }
  const all = [...texts.values()];
  return [...all.filter((x) => x.was), ...all.filter((x) => !x.was)].slice(0, CARD_TEXTS);
}

/**
 * What a card shows, as one entry: its newest. Several pushes, several context
 * changes and several runs read as one that did all of it. A text that two pushes
 * wrote counts for each of them.
 */
export function cardEntry({ entries }: FeedCard): FeedEntry {
  const [lead] = entries;
  if (entries.length < 2) return lead;
  switch (lead.kind) {
    case "push":
      return {
        ...lead,
        counts: { ...sumCounts(entries), pushes: entries.length },
        texts: mergeTexts(entries),
      };
    case "context_change":
      return { ...lead, ...sumContext(entries) };
    case "convergence_activity": {
      const locales = [...new Set(entries.flatMap((e) => e.locales ?? []))];
      return {
        ...lead,
        counts: { ...sumCounts(entries), locales: locales.length },
        locales,
        standing: sumStanding(entries),
      };
    }
    default:
      return lead;
  }
}

/**
 * A stable index into a palette of `size` colours for an actor, so one
 * person keeps one colour on every card and every device.
 */
export function paletteIndex(id: string, size: number): number {
  let h = 2166136261;
  for (let i = 0; i < id.length; i++) {
    h ^= id.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return Math.abs(h) % size;
}

/** Up to two initials of a name: "Ada Lindqvist" gives "AL". */
export function initialsOf(name: string): string {
  // An email address names its person before the @; the domain is no initial.
  const parts = name
    .trim()
    .replace(/@.*$/, "")
    .split(/[\s._@-]+/)
    .filter(Boolean);
  if (parts.length === 0) return "?";
  const first = parts[0][0] ?? "";
  const last = parts.length > 1 ? (parts[parts.length - 1][0] ?? "") : (parts[0][1] ?? "");
  return (first + last).toUpperCase();
}

/** How long ago an entry happened, in the unit a compact time shows. */
export type FeedAge =
  | { unit: "now" }
  | { unit: "minutes" | "hours"; n: number }
  | { unit: "yesterday" }
  | { unit: "date"; date: Date };

/** The compact age of `iso` at `now`: now, 5m, 2h, yesterday, or the date. */
export function ageOf(iso: string, now: Date = new Date()): FeedAge {
  const at = new Date(iso);
  const ms = now.getTime() - at.getTime();
  if (Number.isNaN(ms) || ms < 60_000) return { unit: "now" };
  if (ms < 3_600_000) return { unit: "minutes", n: Math.floor(ms / 60_000) };
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  if (at.getTime() >= startOfToday) return { unit: "hours", n: Math.floor(ms / 3_600_000) };
  if (at.getTime() >= startOfToday - 86_400_000) return { unit: "yesterday" };
  return { unit: "date", date: at };
}

/** The setting that lists the target languages, as a recipe names it. */
const TARGET_LANGUAGES = "target_languages";

/**
 * The languages a recipe change added and removed. The server gives them as a
 * change of the targets, or as the setting that lists them.
 */
export function targetChanges(entry: FeedEntry): { added: string[]; removed: string[] } {
  const setting = entry.diff?.settings?.find((s) => s.name === TARGET_LANGUAGES);
  const listed = (value?: string) => (value ?? "").split(",").filter(Boolean);
  const targets =
    entry.diff?.targets ??
    (setting && { before: listed(setting.before), after: listed(setting.after) });
  if (!targets) return { added: [], removed: [] };
  return {
    added: targets.after.filter((l) => !targets.before.includes(l)),
    removed: targets.before.filter((l) => !targets.after.includes(l)),
  };
}

/** The settings a recipe change set, beside the languages {@link targetChanges} gives. */
export function settingChanges(
  entry: FeedEntry,
): NonNullable<NonNullable<FeedEntry["diff"]>["settings"]> {
  const { added, removed } = targetChanges(entry);
  const settings = entry.diff?.settings ?? [];
  return added.length + removed.length === 0
    ? settings
    : settings.filter((s) => s.name !== TARGET_LANGUAGES);
}
