// The project feed: the query that pages it, and the words a row is made of.
// The server sends kinds, counts and names; every label and unit here comes
// from the catalog, with the language's plural rules.
import {
  ageOf,
  contextChangeLead,
  cardEntry,
  mainCount,
  reviewedTexts,
  settingChanges,
  targetChanges,
  type FeedActor,
  type FeedCard,
  type FeedCount,
  type FeedEntry,
  type FeedPage,
} from "@neokapi/bowrain-client";
import { t, tx, type TxParamValue } from "@neokapi/i18n-react/runtime";
import type { ReactNode } from "react";
import { useInfiniteQuery, type InfiniteData, type QueryClient } from "@tanstack/react-query";

import { useAuth } from "./auth";
import {
  catalogLanguageName,
  feedKindLabel,
  feedStateLabel,
  personName,
  unitLabel,
} from "./labels";
import { localeName } from "./localeName";

/** Entries per page. */
const PAGE_SIZE = 50;

/** The query key of a project's feed. */
export function feedKey(ws: string, project: string) {
  return ["feed", ws, project] as const;
}

/** A project's feed, newest first, a page at a time. */
export function useFeed(ws: string, project: string) {
  const { client } = useAuth();
  return useInfiniteQuery({
    queryKey: feedKey(ws, project),
    queryFn: ({ pageParam, signal }) =>
      client
        .with({ signal })
        .feed(ws, project, { limit: PAGE_SIZE, cursor: pageParam || undefined }),
    initialPageParam: "",
    getNextPageParam: (last: FeedPage) => last.next_cursor || undefined,
  });
}

/** One period of the feed, from `since` up to `until`, at these axis values. */
export interface FeedPeriod {
  since: string;
  until: string;
  coordinates?: Record<string, string>;
}

/** The query key of one period of a project's feed, under the feed's own. */
export function periodFeedKey(ws: string, project: string, p: FeedPeriod) {
  const coords = new URLSearchParams(
    Object.entries(p.coordinates ?? {}).sort(([a], [b]) => a.localeCompare(b)),
  ).toString();
  return [...feedKey(ws, project), "period", p.since, p.until, coords] as const;
}

/** One period of a project's feed, newest first, a page at a time. */
export function usePeriodFeed(ws: string, project: string, p: FeedPeriod) {
  const { client } = useAuth();
  return useInfiniteQuery({
    queryKey: periodFeedKey(ws, project, p),
    queryFn: ({ pageParam, signal }) =>
      client.with({ signal }).feed(ws, project, {
        since: p.since,
        until: p.until,
        coordinates: p.coordinates,
        limit: PAGE_SIZE,
        cursor: pageParam || undefined,
      }),
    initialPageParam: "",
    getNextPageParam: (last: FeedPage) => last.next_cursor || undefined,
  });
}

/**
 * An entry the device has read in any of the project's feeds: the whole feed
 * or one period of it, so an entry opened from a period finds its detail.
 */
export function cachedEntry(
  qc: QueryClient,
  ws: string,
  project: string,
  id: string,
): FeedEntry | undefined {
  for (const [, data] of qc.getQueriesData<InfiniteData<FeedPage>>({
    queryKey: feedKey(ws, project),
  })) {
    const found = entriesOf(data).find((e) => e.id === id);
    if (found) return found;
  }
  return undefined;
}

/** Every entry the feed's pages hold. */
export function entriesOf(data: InfiniteData<FeedPage> | undefined): FeedEntry[] {
  const seen = new Set<string>();
  const out: FeedEntry[] = [];
  for (const page of data?.pages ?? []) {
    for (const e of page.entries) {
      if (seen.has(e.id)) continue;
      seen.add(e.id);
      out.push(e);
    }
  }
  return out;
}

/** The kind's label: Push, AI drafts, Review. */
export function kindLabel(kind: string): string {
  return feedKindLabel(kind);
}

/** How a run ended or where a change stands, worded; an unknown one as sent. */
export function stateLabel(state: string): string {
  return feedStateLabel(state);
}

/** One count with its unit: "40 texts", "6 term rules", "90%". */
export function countLabel(c: FeedCount, uiLanguage: string): string {
  if (c.key === "percent") return t("{count, number}%", { count: c.n });
  return unitLabel(c.key, c.n, uiLanguage);
}

/** A language as the reader names it, else its code. */
export function languageLabel(code: string, uiLanguage: string): string {
  // A runtime without Intl.DisplayNames (Hermes on some versions) names the
  // common languages from the catalog, which each UI language translates.
  return localeName(code, uiLanguage) ?? catalogLanguageName(code) ?? code;
}

/** Items joined the way the UI language lists them: "A, B and C". */
export function listOf(items: string[], uiLanguage: string): string {
  if (items.length <= 1) return items[0] ?? "";
  try {
    if (typeof Intl.ListFormat === "function") {
      return new Intl.ListFormat(uiLanguage, { type: "conjunction" }).format(items);
    }
  } catch {
    // fall through to the catalog's own joining
  }
  if (items.length === 2) return t("{a} and {b}", { a: items[0], b: items[1] });
  return t("{rest} and {last}", {
    rest: items.slice(0, -1).join(", "),
    last: items[items.length - 1],
  });
}

/** The compact time of an entry: now, 5m, 2h, yesterday, or the date. */
export function ageLabel(iso: string, uiLanguage: string, now = new Date()): string {
  const age = ageOf(iso, now);
  switch (age.unit) {
    case "now":
      return t("now");
    case "minutes":
      return t("{count, number}m", { count: age.n });
    case "hours":
      return t("{count, number}h", { count: age.n });
    case "yesterday":
      return t("yesterday");
    case "date":
      try {
        return new Intl.DateTimeFormat(uiLanguage, { day: "numeric", month: "short" }).format(
          age.date,
        );
      } catch {
        return age.date.toDateString();
      }
  }
}

/**
 * Whether an agent co-authored the entry for a member. As in git, the member
 * is then the entry's author and the agent a co-author.
 */
export function coAuthored(e: FeedEntry): boolean {
  return e.actor.kind === "agent" && !!e.on_behalf_of?.name;
}

/** Who the entry is by: the member an agent worked for, or the actor. */
export function authorOf(e: FeedEntry): FeedActor {
  const m = e.on_behalf_of;
  return coAuthored(e) && m
    ? { id: m.id, kind: "person", name: m.name, viewer: m.viewer }
    : e.actor;
}

/**
 * The line beside the author that names who else had a hand in the entry:
 * the agent that co-authored it, or the member a tool ran for.
 */
export function authorByline(e: FeedEntry): string | undefined {
  if (coAuthored(e)) {
    return e.actor.name
      ? t("Co-authored by {name}", { name: e.actor.name })
      : t("Co-authored by an agent");
  }
  if (e.actor.kind !== "person" && e.on_behalf_of?.name) {
    return e.on_behalf_of.viewer ? t("for you") : t("for {name}", { name: e.on_behalf_of.name });
  }
  return undefined;
}

/**
 * Who suggested what the entry's actor approved: "Suggested by Ana and Bo". For
 * their own work, that nobody else could approve it.
 */
export function proposedByline(e: FeedEntry, uiLanguage: string): string | undefined {
  if (e.approved_alone) return t("Approved alone, as the only reviewer");
  const by = e.proposed_by ?? [];
  if (by.length === 1 && by[0].viewer) return t("Suggested by you");
  const names = by.flatMap((m) => m.name ?? []);
  return names.length > 0
    ? t("Suggested by {names}", { names: listOf(names, uiLanguage) })
    : undefined;
}

/** Who proposed a change that waits for review, by name; undefined for nobody known. */
export function proposedByNames(
  names: string[] | undefined,
  uiLanguage: string,
): string | undefined {
  return names?.length ? t("Proposed by {names}", { names: listOf(names, uiLanguage) }) : undefined;
}

/** Whether the signed-in reader made the entry themselves, or directed it. */
export function isViewer(e: FeedEntry): boolean {
  const a = authorOf(e);
  return a.kind === "person" && !!a.viewer;
}

// The feed's sentences. Each is one message with its subject in it as
// `{actor}`, so a translator can put the name where the language wants it. A
// screen that draws the name in bold passes it as a node, and gets a node
// back; a label passes the name as text, and gets a string.
//
// Every sentence also carries `who`: "you" when the subject is the reader
// ("You pushed …") and "other" for anyone else. English selects on it only
// where its verb agrees with the subject ("You are …", "Ana is …"); a
// language whose verbs agree everywhere selects on it in every sentence.
//
// The feed of Bowrain web has the same words
// (bowrain/packages/ui/src/project-feed/labels.ts): change them in both.

/** Who a sentence is about: the reader or anyone else. */
type Who = "you" | "other";

/** The subject of a sentence and who they are to the reader. */
interface Subject {
  actor: TxParamValue;
  who: Who;
}

function sentenceIn(e: FeedEntry, s: Subject, uiLanguage: string): ReactNode {
  const c = e.counts ?? {};
  switch (e.kind) {
    case "push": {
      if (c.blocks === undefined) {
        // A push that stored nothing and sent source approvals for review.
        if (c.source_proposed) {
          return tx(
            "{count, plural, one {{actor} sent {count, number} source approval for review} other {{actor} sent {count, number} source approvals for review}}",
            { ...s, count: c.source_proposed },
          );
        }
        return tx("{actor} synced the repository", { ...s });
      }
      return e.stream
        ? tx(
            "{count, plural, one {{actor} pushed {count, number} block to {stream}} other {{actor} pushed {count, number} blocks to {stream}}}",
            { ...s, count: c.blocks, stream: e.stream },
          )
        : tx(
            "{count, plural, one {{actor} pushed {count, number} block} other {{actor} pushed {count, number} blocks}}",
            { ...s, count: c.blocks },
          );
    }
    case "convergence_activity":
      return runSentence(e, s, uiLanguage);
    case "review_summary":
      return reviewSentence(e, s, uiLanguage);
    case "recipe_change":
      return recipeSentence(e, s, uiLanguage);
    case "context_change":
      return contextSentence(e, s, uiLanguage);
    case "change_set":
      return changeSetSentence(e.state, s, e.name);
    case "coverage_milestone": {
      const language = e.locales?.[0] ? languageLabel(e.locales[0], uiLanguage) : "";
      return t("{language} reached {percent}%", { language, percent: c.percent ?? 0 });
    }
    default:
      return tx("{actor} made a change", { ...s });
  }
}

function runSentence(e: FeedEntry, s: Subject, uiLanguage: string): ReactNode {
  const c = e.counts ?? {};
  if (e.state === "failed") return tx("{actor} could not finish drafting", { ...s });
  if (e.state === "canceled") return tx("{actor} stopped drafting", { ...s });
  const count = c.produced ?? 0;
  const langs = e.locales?.length ?? c.locales ?? 0;
  const language = langs === 1 && e.locales ? languageLabel(e.locales[0], uiLanguage) : undefined;
  // Beside the files of a first import, a run can finish all of its own work.
  const done = e.stall_reason === "first_import" && count > 0;
  if (e.state === "parked" && !done) {
    return parkedSentence(e.stall_reason, s, count, langs, language);
  }
  if (count === 0) return tx("{actor} had nothing to draft", { ...s });
  return language
    ? tx(
        "{count, plural, one {{actor} drafted {count, number} translation in {language}} other {{actor} drafted {count, number} translations in {language}}}",
        { ...s, count, language },
      )
    : tx(
        "{actor} drafted {count, plural, one {{count, number} translation} other {{count, number} translations}} in {languages, plural, one {{languages, number} language} other {{languages, number} languages}}",
        { ...s, count, languages: langs },
      );
}

/** A review's decisions of one kind, as the sentence for that kind alone. */
function reviewedOneKind(kind: string, s: Subject, count: number, language: string): ReactNode {
  const values = { ...s, count, language };
  switch (kind) {
    case "edited":
      return tx(
        "{count, plural, one {{actor} changed {count, number} block in {language}} other {{actor} changed {count, number} blocks in {language}}}",
        values,
      );
    case "rejected":
      return tx(
        "{count, plural, one {{actor} rejected {count, number} translation in {language}} other {{actor} rejected {count, number} translations in {language}}}",
        values,
      );
    case "unreviewed":
      return tx(
        "{count, plural, one {{actor} sent back {count, number} translation in {language}} other {{actor} sent back {count, number} translations in {language}}}",
        values,
      );
    default:
      return tx(
        "{count, plural, one {{actor} approved {count, number} translation in {language}} other {{actor} approved {count, number} translations in {language}}}",
        values,
      );
  }
}

/**
 * A review, as one sentence: what was decided, how many, and in which
 * language. Decisions of one kind name the kind; a mix counts the
 * translations reviewed, and the preview's split bar keeps the detail.
 */
function reviewSentence(e: FeedEntry, s: Subject, uiLanguage: string): ReactNode {
  const c = e.counts ?? {};
  // Approvals one by one and in bulk read as one count.
  const kinds: Record<string, number> = {
    approved: (c.approved ?? 0) + (c.bulk_approved ?? 0),
    edited: c.edited ?? 0,
    rejected: c.rejected ?? 0,
    unreviewed: c.unreviewed ?? 0,
  };
  const decided = Object.keys(kinds).filter((k) => kinds[k] > 0);
  const count = reviewedTexts(
    e,
    decided.reduce((sum, k) => sum + kinds[k], 0),
  );
  const accepted = c.source_accepted ?? 0;
  const declined = c.source_declined ?? 0;
  const sources = accepted + declined;
  const language = e.locales?.[0] ? languageLabel(e.locales[0], uiLanguage) : "";

  if (!language) {
    return count
      ? tx(
          "{count, plural, one {{actor} reviewed {count, number} translation} other {{actor} reviewed {count, number} translations}}",
          { ...s, count },
        )
      : tx("{actor} reviewed translations", { ...s });
  }
  if (count === 0) {
    if (accepted && declined) {
      return tx(
        "{actor} accepted {accepted, plural, one {{accepted, number} source approval} other {{accepted, number} source approvals}} and declined {declined, plural, one {{declined, number} source approval} other {{declined, number} source approvals}} in {language}",
        { ...s, accepted, declined, language },
      );
    }
    if (accepted) {
      return tx(
        "{count, plural, one {{actor} accepted {count, number} source approval in {language}} other {{actor} accepted {count, number} source approvals in {language}}}",
        { ...s, count: accepted, language },
      );
    }
    if (declined) {
      return tx(
        "{count, plural, one {{actor} declined {count, number} source approval in {language}} other {{actor} declined {count, number} source approvals in {language}}}",
        { ...s, count: declined, language },
      );
    }
    return tx("{actor} reviewed translations in {language}", { ...s, language });
  }
  if (sources) {
    return tx(
      "{actor} reviewed {count, plural, one {{count, number} translation} other {{count, number} translations}} and decided on {sources, plural, one {{sources, number} source approval} other {{sources, number} source approvals}} in {language}",
      { ...s, count, sources, language },
    );
  }
  if (decided.length === 1) return reviewedOneKind(decided[0], s, count, language);
  return tx(
    "{count, plural, one {{actor} reviewed {count, number} translation in {language}} other {{actor} reviewed {count, number} translations in {language}}}",
    { ...s, count, language },
  );
}

type CollectionChange = "added" | "removed" | "moved";

/** One collection a recipe change named: "Ana added the docs collection". */
function collectionSentence(change: CollectionChange, s: Subject, name: string): ReactNode {
  switch (change) {
    case "added":
      return tx("{actor} added the {name} collection", { ...s, name });
    case "removed":
      return tx("{actor} removed the {name} collection", { ...s, name });
    default:
      return tx("{actor} moved {name}", { ...s, name });
  }
}

/** Collections a recipe change counted: "Ana added 20 collections". */
function collectionsSentence(change: CollectionChange, s: Subject, count: number): ReactNode {
  switch (change) {
    case "added":
      return tx(
        "{count, plural, one {{actor} added {count, number} collection} other {{actor} added {count, number} collections}}",
        { ...s, count },
      );
    case "removed":
      return tx(
        "{count, plural, one {{actor} removed {count, number} collection} other {{actor} removed {count, number} collections}}",
        { ...s, count },
      );
    default:
      return tx(
        "{count, plural, one {{actor} moved {count, number} collection} other {{actor} moved {count, number} collections}}",
        { ...s, count },
      );
  }
}

/**
 * A recipe change, as one sentence. A change of one kind names it ("Ana
 * added Japanese and Korean"); changes of several kinds are counted, and the
 * entry's page lists them.
 */
function recipeSentence(e: FeedEntry, s: Subject, uiLanguage: string): ReactNode {
  const { added, removed } = targetChanges(e);
  const cols: Record<CollectionChange, string[]> = { added: [], removed: [], moved: [] };
  for (const col of e.diff?.collections ?? []) {
    const change = col.change === "added" || col.change === "removed" ? col.change : "moved";
    cols[change].push(col.name);
  }
  const settings = settingChanges(e).length;
  const groups = [
    added.length,
    removed.length,
    cols.added.length,
    cols.removed.length,
    cols.moved.length,
    settings,
  ].filter((n) => n > 0);
  if (groups.length === 0) return tx("{actor} made a change", { ...s });
  if (groups.length > 1) {
    const count = groups.reduce((sum, n) => sum + n, 0);
    return tx(
      "{count, plural, one {{actor} made {count, number} change to the project settings} other {{actor} made {count, number} changes to the project settings}}",
      { ...s, count },
    );
  }
  const names = (codes: string[]) =>
    listOf(
      codes.map((l) => languageLabel(l, uiLanguage)),
      uiLanguage,
    );
  if (added.length) return tx("{actor} added {languages}", { ...s, languages: names(added) });
  if (removed.length) {
    return tx("{actor} removed {languages}", { ...s, languages: names(removed) });
  }
  for (const change of ["added", "removed", "moved"] as const) {
    const named = cols[change];
    if (named.length === 1) return collectionSentence(change, s, named[0]);
    if (named.length > 1) return collectionsSentence(change, s, named.length);
  }
  return tx(
    "{count, plural, one {{actor} changed {count, number} setting} other {{actor} changed {count, number} settings}}",
    { ...s, count: settings },
  );
}

/** What a context change did to its items: "Ana kept 6 term rules". */
function contextSentence(e: FeedEntry, s: Subject, uiLanguage: string): ReactNode {
  const lead = contextChangeLead(e);
  if (!lead) return tx("{actor} changed the context", { ...s });
  const items = countLabel(lead.count, uiLanguage);
  switch (lead.op) {
    case "edit":
      return tx("{actor} edited {items}", { ...s, items });
    case "keep":
      return tx("{actor} kept {items}", { ...s, items });
    case "drop":
      return tx("{actor} dropped {items}", { ...s, items });
    case "retire":
      return tx("{actor} retired {items}", { ...s, items });
    case "attest":
      return tx("{actor} reviewed {items}", { ...s, items });
    case "propose":
      return tx("{actor} suggested {items}", { ...s, items });
    default:
      return tx("{actor} added {items}", { ...s, items });
  }
}

/** What somebody did with a suggested change, by the change's name where it has one. */
function changeSetSentence(
  state: string | undefined,
  s: Subject,
  name: string | undefined,
): ReactNode {
  const change = name ? t("“{name}”", { name }) : t("a change");
  switch (state) {
    case "approved":
      return tx("{actor} approved {change}", { ...s, change });
    case "rejected":
      return tx("{actor} rejected {change}", { ...s, change });
    case "merged":
      return tx("{actor} put {change} into effect", { ...s, change });
    case "abandoned":
      return tx("{actor} withdrew {change}", { ...s, change });
    case "superseded":
      return tx("{actor} replaced {change}", { ...s, change });
    case "returned":
      return name
        ? tx("“{name}” waits for approval again", { name })
        : t("A change waits for approval again");
    default:
      return tx("{actor} suggested {change}", { ...s, change });
  }
}

/** Why a run stopped on something other than review, or undefined for any other reason. */
function stoppedSentence(reason: string, s: Subject): ReactNode | undefined {
  switch (reason) {
    case "needs_credits":
      return tx("{actor} stopped because the workspace is out of AI credits", { ...s });
    case "needs_ai_key":
      return tx("{actor} stopped because the workspace's AI provider rejected the request", {
        ...s,
      });
    case "rate_limited":
      return tx("{actor} stopped because the AI provider is limiting requests", { ...s });
    case "quota_exceeded":
      return tx("{actor} stopped because the workspace reached its monthly AI usage limit", {
        ...s,
      });
    case "provider_quota":
      return tx("{actor} stopped because the AI provider's quota ran out", { ...s });
    case "read_only":
      return tx("{actor} stopped because the workspace is read-only", { ...s });
    case "no_target_locales":
      return tx("{actor} stopped because the project has no target languages", { ...s });
    case "needs_person":
      return tx("{actor} left some files for a person to translate", { ...s });
    case "ai_unavailable":
      return tx("{actor} stopped because the AI service is unavailable", { ...s });
    case "drive_panicked":
      return tx("{actor} stopped after repeated internal errors", { ...s });
    case "source_not_ready":
      return tx(
        "{who, select, you {{actor} are waiting for the source text to be reviewed} other {{actor} is waiting for the source text to be reviewed}}",
        { ...s },
      );
    case "first_import":
      return tx("{actor} left out the files of the first import", { ...s });
    default:
      return undefined;
  }
}

/**
 * A parked run, worded from why it stopped. No reason, or no_progress, means
 * the run drafted what it could and the rest waits for review.
 */
function parkedSentence(
  reason: string | undefined,
  s: Subject,
  count: number,
  languages: number,
  language: string | undefined,
): ReactNode {
  const stopped = reason ? stoppedSentence(reason, s) : undefined;
  if (stopped) return stopped;
  if (reason === "checks_failing") {
    return language
      ? tx(
          "{count, plural, one {{actor} drafted {count, number} translation in {language}, and it fails checks} other {{actor} drafted {count, number} translations in {language}, and some fail checks}}",
          { ...s, count, language },
        )
      : tx(
          "{count, plural, one {{actor} drafted {count, number} translation in {languages, plural, one {{languages, number} language} other {{languages, number} languages}}, and it fails checks} other {{actor} drafted {count, number} translations in {languages, plural, one {{languages, number} language} other {{languages, number} languages}}, and some fail checks}}",
          { ...s, count, languages },
        );
  }
  if (reason && reason !== "no_progress") return tx("{actor} stopped before finishing", { ...s });
  if (count === 0) {
    return tx(
      "{who, select, you {{actor} have translations waiting for review} other {{actor} has translations waiting for review}}",
      { ...s },
    );
  }
  return language
    ? tx(
        "{count, plural, one {{actor} drafted {count, number} translation in {language} for review} other {{actor} drafted {count, number} translations in {language} for review}}",
        { ...s, count, language },
      )
    : tx(
        "{actor} drafted {count, plural, one {{count, number} translation} other {{count, number} translations}} in {languages, plural, one {{languages, number} language} other {{languages, number} languages}} for review",
        { ...s, count, languages },
      );
}

/**
 * What a parked run waits on: review (no reason, or no_progress), a person
 * for the items drafting gave up on (needs_person), or a problem the card's
 * sentence names (stopped).
 */
export function parkedOutcome(e: FeedEntry): "parked" | "needs_person" | "stopped" {
  if (!e.stall_reason || e.stall_reason === "no_progress") return "parked";
  if (e.stall_reason === "needs_person") return "needs_person";
  return "stopped";
}

function subjectOf(e: FeedEntry, actor: ReactNode | undefined): Subject {
  return { actor: actor ?? actorName(e), who: isViewer(e) ? "you" : "other" };
}

/**
 * What happened, as one sentence with its subject in it: "Ana pushed 40
 * texts to main", "You suggested 6 term rules". With no actor given, the
 * sentence names them as `actorName` does and is a string, for an
 * accessibility label; a node given as the actor, such as the name in bold,
 * is drawn inside the sentence.
 */
export function entrySentence(e: FeedEntry, uiLanguage: string): string;
export function entrySentence(e: FeedEntry, uiLanguage: string, actor: ReactNode): ReactNode;
export function entrySentence(e: FeedEntry, uiLanguage: string, actor?: ReactNode): ReactNode {
  return sentenceIn(e, subjectOf(e, actor), uiLanguage);
}

/**
 * The sentence of a folded card. Several pushes are counted; several runs or
 * context changes read as one that did all of it: "Ana drafted 9 translations".
 */
export function foldedSentence(card: FeedCard, uiLanguage: string): string;
export function foldedSentence(card: FeedCard, uiLanguage: string, actor: ReactNode): ReactNode;
export function foldedSentence(card: FeedCard, uiLanguage: string, actor?: ReactNode): ReactNode {
  const entry = cardEntry(card);
  const s = subjectOf(entry, actor);
  const count = card.entries.length;
  if (entry.kind === "push" && count >= 2) {
    return tx(
      "{actor} pushed {count, plural, one {{count, number} time} other {{count, number} times}}, {blocks, plural, one {{blocks, number} block} other {{blocks, number} blocks}}",
      { ...s, count, blocks: entry.counts.blocks ?? 0 },
    );
  }
  return sentenceIn(entry, s, uiLanguage);
}

/** The name a card shows for its actor: "You" for the reader's own entries. */
export function actorName(e: FeedEntry): string {
  if (isViewer(e)) return t("You");
  if (coAuthored(e)) return e.on_behalf_of?.name ?? t("Someone");
  if (e.actor.kind === "tool" && e.actor.name === "convergence") {
    return t("Bowrain");
  }
  if (e.actor.kind === "tool" && e.actor.name) {
    // The tool of a token is a slug ("neokapi-ci"): show it as words.
    const words = e.actor.name.replace(/[-_]+/g, " ").replace(/\bci\b/g, "CI");
    return words.charAt(0).toUpperCase() + words.slice(1);
  }
  return personName(e.actor.name) || e.on_behalf_of?.name || t("Someone");
}

/** What the row is about, after the kind: the stream, the outcome, the language. */
function objectOf(e: FeedEntry, uiLanguage: string): string | undefined {
  switch (e.kind) {
    case "push":
      return e.stream;
    case "convergence_activity":
      if (e.state === "parked") return stateLabel(parkedOutcome(e));
      return e.state ? stateLabel(e.state) : undefined;
    case "change_set":
      return e.state ? stateLabel(e.state) : undefined;
    case "review_summary":
      return e.locales?.[0] ? languageLabel(e.locales[0], uiLanguage) : undefined;
    case "recipe_change": {
      const cols = e.diff?.collections ?? [];
      return cols.length === 1 ? cols[0].name : undefined;
    }
    default:
      return undefined;
  }
}

/** The row's primary line: "Push · main", "AI drafts · finished", "nb · 90%". */
export function entryTitle(e: FeedEntry, uiLanguage: string): string {
  if (e.kind === "coverage_milestone" && e.locales?.[0]) {
    const pct = e.counts.percent;
    const lang = languageLabel(e.locales[0], uiLanguage);
    return pct !== undefined ? `${lang} · ${t("{count, number}%", { count: pct })}` : lang;
  }
  const object = objectOf(e, uiLanguage);
  return object ? `${kindLabel(e.kind)} · ${object}` : kindLabel(e.kind);
}

/** The actor's own name, never "You": what an avatar draws its initials from. */
export function actorLabel(e: FeedEntry): string {
  if (coAuthored(e)) return e.on_behalf_of?.name || t("Someone");
  return personName(e.actor.name) || e.on_behalf_of?.name || t("Someone");
}

/** The row's meta line: the actor, the main count and the time, at most three facts. */
export function entryMeta(e: FeedEntry, uiLanguage: string): string {
  const facts = [actorName(e)];
  const main = e.kind === "coverage_milestone" ? undefined : mainCount(e);
  if (main) facts.push(countLabel(main, uiLanguage));
  facts.push(timeOf(e.at, uiLanguage));
  return facts.join(" · ");
}

/** The time of day of an entry, in the reader's language. */
export function timeOf(iso: string, uiLanguage: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  try {
    return new Intl.DateTimeFormat(uiLanguage, { hour: "numeric", minute: "2-digit" }).format(d);
  } catch {
    return d.toISOString().slice(11, 16);
  }
}

/** A day heading: Today, Yesterday, else the date. */
export function dayLabel(daysAgo: number, date: Date, uiLanguage: string): string {
  if (daysAgo <= 0) return t("Today");
  if (daysAgo === 1) return t("Yesterday");
  try {
    return new Intl.DateTimeFormat(uiLanguage, {
      weekday: "long",
      day: "numeric",
      month: "long",
    }).format(date);
  } catch {
    return date.toDateString();
  }
}

/** The deck an entry opens, when the app has the screen it links to. */
export function deckLocaleOf(e: FeedEntry): string | undefined {
  if (e.link.screen === "review_deck" || e.link.screen === "language") {
    return e.link.locale ?? e.locales?.[0];
  }
  return undefined;
}
