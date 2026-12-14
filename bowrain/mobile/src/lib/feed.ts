// The project feed: the query that pages it, and the words a row is made of.
// The server sends kinds, counts and names; every label and unit here comes
// from the catalog, with the language's plural rules.
import {
  ageOf,
  mainCount,
  targetChanges,
  type FeedActor,
  type FeedCard,
  type FeedCount,
  type FeedEntry,
  type FeedPage,
} from "@neokapi/bowrain-client";
import { t } from "@neokapi/i18n-react/runtime";
import { useInfiniteQuery, type InfiniteData, type QueryClient } from "@tanstack/react-query";

import { useAuth } from "./auth";
import { catalogLanguageName, feedKindLabel, feedStateLabel, unitLabel } from "./labels";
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

/** The kind's label: Push, Run, Review. */
export function kindLabel(kind: string): string {
  return feedKindLabel(kind);
}

/** A run's outcome or a change set's step, worded; an unknown one as sent. */
export function stateLabel(state: string): string {
  return feedStateLabel(state);
}

/** One count with its unit: "40 blocks", "6 term rules", "90%". */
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

const CONTEXT_OPS = ["add", "edit", "keep", "drop", "retire", "attest"];

/**
 * What the actor did, as the sentence after their name: "added Japanese and
 * Korean", "proposed 6 term rules", "drafted 40 translations in 3 languages".
 */
export function actionOf(e: FeedEntry, uiLanguage: string): string {
  return actionIn(e, isViewer(e) ? "you" : "other", uiLanguage);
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

/** Whether the signed-in reader made the entry themselves, or directed it. */
export function isViewer(e: FeedEntry): boolean {
  const a = authorOf(e);
  return a.kind === "person" && !!a.viewer;
}

/**
 * Who the sentence after a name is about: the reader ("You have …") or anyone
 * else ("Ana has …"). A sentence whose verb agrees with its subject selects
 * on it.
 */
type Who = "you" | "other";

function actionIn(e: FeedEntry, who: Who, uiLanguage: string): string {
  const c = e.counts ?? {};
  switch (e.kind) {
    case "push": {
      if (c.blocks === undefined) {
        // A push that stored nothing and sent source approvals for review.
        if (c.source_proposed)
          return t(
            "{count, plural, one {sent {count, number} source approval for review} other {sent {count, number} source approvals for review}}",
            { count: c.source_proposed },
          );
        return t("synced the repository");
      }
      return e.stream
        ? t(
            "{count, plural, one {pushed {count, number} block to {stream}} other {pushed {count, number} blocks to {stream}}}",
            { count: c.blocks, stream: e.stream },
          )
        : t(
            "{count, plural, one {pushed {count, number} block} other {pushed {count, number} blocks}}",
            { count: c.blocks },
          );
    }
    case "convergence_run": {
      if (e.state === "failed") return t("could not finish a run");
      if (e.state === "canceled") return t("canceled a run");
      const produced = c.produced ?? 0;
      const langs = e.locales?.length ?? c.locales ?? 0;
      const languages =
        langs === 1 && e.locales
          ? languageLabel(e.locales[0], uiLanguage)
          : unitLabel("locales", langs, uiLanguage);
      if (e.state === "parked") return parkedActionOf(e.stall_reason, produced, languages, who);
      if (produced === 0) return t("had nothing to draft");
      return t(
        "{count, plural, one {drafted {count, number} translation in {languages}} other {drafted {count, number} translations in {languages}}}",
        { count: produced, languages },
      );
    }
    case "review_summary": {
      const parts: string[] = [];
      // Approvals one by one and in bulk read as one count; the preview's
      // split bar keeps the detail.
      const approved = (c.approved ?? 0) + (c.bulk_approved ?? 0);
      if (approved) parts.push(t("approved {count, number}", { count: approved }));
      if (c.fixed) parts.push(t("fixed {count, number}", { count: c.fixed }));
      if (c.rejected) parts.push(t("rejected {count, number}", { count: c.rejected }));
      if (c.unreviewed) parts.push(t("sent back {count, number}", { count: c.unreviewed }));
      if (c.source_accepted) {
        parts.push(
          t(
            "{count, plural, one {accepted {count, number} source approval} other {accepted {count, number} source approvals}}",
            { count: c.source_accepted },
          ),
        );
      }
      if (c.source_declined) {
        parts.push(
          t(
            "{count, plural, one {declined {count, number} source approval} other {declined {count, number} source approvals}}",
            { count: c.source_declined },
          ),
        );
      }
      const language = e.locales?.[0] ? languageLabel(e.locales[0], uiLanguage) : "";
      return t("{parts} in {language}", { parts: listOf(parts, uiLanguage), language });
    }
    case "recipe_change": {
      const parts: string[] = [];
      const { added, removed } = targetChanges(e);
      if (added.length) {
        parts.push(
          t("added {languages}", {
            languages: listOf(
              added.map((l) => languageLabel(l, uiLanguage)),
              uiLanguage,
            ),
          }),
        );
      }
      if (removed.length) {
        parts.push(
          t("removed {languages}", {
            languages: listOf(
              removed.map((l) => languageLabel(l, uiLanguage)),
              uiLanguage,
            ),
          }),
        );
      }
      parts.push(...collectionPartsOf(e));
      if (e.diff?.settings?.length) {
        parts.push(
          t(
            "{count, plural, one {changed {count, number} setting} other {changed {count, number} settings}}",
            { count: e.diff.settings.length },
          ),
        );
      }
      return parts.length ? listOf(parts, uiLanguage) : t("made a change");
    }
    case "context_change": {
      const op = CONTEXT_OPS.find((o) => (c[o] ?? 0) > 0) ?? "add";
      const main = mainCount(e);
      const items = main ? countLabel(main, uiLanguage) : "";
      if (op === "add" && e.actor.kind === "agent") return t("proposed {items}", { items });
      return contextActionOf(op, items);
    }
    case "change_set":
      return changeSetActionOf(e.state, e.name || t("a change set"));
    case "coverage_milestone": {
      const language = e.locales?.[0] ? languageLabel(e.locales[0], uiLanguage) : "";
      return t("{language} reached {percent}%", { language, percent: c.percent ?? 0 });
    }
    default:
      return t("made a change");
  }
}

/** What a context change did to its items: "kept 6 term rules". */
function contextActionOf(op: string, items: string): string {
  switch (op) {
    case "edit":
      return t("edited {items}", { items });
    case "keep":
      return t("kept {items}", { items });
    case "drop":
      return t("dropped {items}", { items });
    case "retire":
      return t("retired {items}", { items });
    case "attest":
      return t("reviewed {items}", { items });
    default:
      return t("added {items}", { items });
  }
}

/** What happened to a change set, by its state; an unknown state reads as submitted. */
function changeSetActionOf(state: string | undefined, name: string): string {
  switch (state) {
    case "created":
      return t("opened {name}", { name });
    case "approved":
      return t("approved {name}", { name });
    case "rejected":
      return t("rejected {name}", { name });
    case "merged":
      return t("merged {name}", { name });
    case "abandoned":
      return t("abandoned {name}", { name });
    case "superseded":
      return t("replaced {name}", { name });
    default:
      return t("submitted {name} for review", { name });
  }
}

/** Why a run stopped on something other than review, or undefined for any other reason. */
function stoppedActionOf(reason: string, who: Who): string | undefined {
  switch (reason) {
    case "needs_credits":
      return t("stopped because the workspace is out of AI credits");
    case "needs_ai_key":
      return t("stopped because no AI provider is set up");
    case "rate_limited":
      return t("stopped because the AI provider is limiting requests");
    case "quota_exceeded":
      return t("stopped because the workspace reached its monthly AI usage limit");
    case "provider_quota_exhausted":
      return t("stopped because the AI provider's quota ran out");
    case "no_target_locales":
      return t("stopped because the project has no target languages");
    case "needs_person":
      return t("left some files for a person to translate");
    case "source_not_ready":
      return t(
        "{who, select, you {are waiting for the source text to be reviewed} other {is waiting for the source text to be reviewed}}",
        { who },
      );
    default:
      return undefined;
  }
}

/**
 * A parked run, worded from why it stopped. No reason, or no_progress, means
 * the run drafted what it could and the rest waits for review.
 */
function parkedActionOf(
  reason: string | undefined,
  produced: number,
  languages: string,
  who: Who,
): string {
  const stopped = reason ? stoppedActionOf(reason, who) : undefined;
  if (stopped) return stopped;
  if (reason === "checks_failing") {
    return t(
      "{count, plural, one {drafted {count, number} translation in {languages}, and it fails checks} other {drafted {count, number} translations in {languages}, and some fail checks}}",
      { count: produced, languages },
    );
  }
  if (reason && reason !== "no_progress") return t("stopped before finishing");
  if (produced === 0) {
    return t(
      "{who, select, you {have translations waiting for review} other {has translations waiting for review}}",
      { who },
    );
  }
  return t(
    "{count, plural, one {drafted {count, number} translation in {languages} for review} other {drafted {count, number} translations in {languages} for review}}",
    { count: produced, languages },
  );
}

/** Whether a parked run waits for review rather than on a problem. */
export function waitsForReview(e: FeedEntry): boolean {
  return !e.stall_reason || e.stall_reason === "no_progress";
}

/** Collections a sentence names one by one; more than this are counted. */
const NAMED_COLLECTIONS = 2;

type CollectionChange = "added" | "removed" | "moved";

/** One collection a recipe change named: "added the docs collection". */
function collectionPart(change: CollectionChange, name: string): string {
  switch (change) {
    case "added":
      return t("added the {name} collection", { name });
    case "removed":
      return t("removed the {name} collection", { name });
    default:
      return t("moved {name}", { name });
  }
}

/** Collections a recipe change counted: "added 20 collections". */
function collectionsPart(change: CollectionChange, count: number): string {
  switch (change) {
    case "added":
      return t(
        "{count, plural, one {added {count, number} collection} other {added {count, number} collections}}",
        { count },
      );
    case "removed":
      return t(
        "{count, plural, one {removed {count, number} collection} other {removed {count, number} collections}}",
        { count },
      );
    default:
      return t(
        "{count, plural, one {moved {count, number} collection} other {moved {count, number} collections}}",
        { count },
      );
  }
}

/** A recipe change's collections: "added the docs collection", "added 20 collections". */
function collectionPartsOf(e: FeedEntry): string[] {
  const groups: Record<CollectionChange, string[]> = {
    added: [],
    removed: [],
    moved: [],
  };
  for (const col of e.diff?.collections ?? []) {
    const change = col.change === "added" || col.change === "removed" ? col.change : "moved";
    groups[change].push(col.name);
  }
  const parts: string[] = [];
  for (const change of ["added", "removed", "moved"] as const) {
    const names = groups[change];
    if (names.length > NAMED_COLLECTIONS) {
      parts.push(collectionsPart(change, names.length));
    } else {
      for (const name of names) parts.push(collectionPart(change, name));
    }
  }
  return parts;
}

/** The sentence of a folded card: "ran 3 times". */
export function foldedActionOf(card: FeedCard, uiLanguage: string): string {
  const lead = card.entries[0];
  const count = card.entries.length;
  if (count >= 2) {
    switch (lead.kind) {
      case "push":
        return t(
          "{count, plural, one {pushed {count, number} time} other {pushed {count, number} times}}",
          { count },
        );
      case "convergence_run":
        return t(
          "{count, plural, one {ran {count, number} time} other {ran {count, number} times}}",
          { count },
        );
      case "context_change":
        return t(
          "{count, plural, one {made {count, number} context change} other {made {count, number} context changes}}",
          { count },
        );
      case "change_set":
        return t(
          "{count, plural, one {updated {count, number} change set} other {updated {count, number} change sets}}",
          { count },
        );
    }
  }
  return actionOf(lead, uiLanguage);
}

/** The name a card shows for its actor: "You" for the reader's own entries. */
export function actorName(e: FeedEntry): string {
  if (isViewer(e)) return t("You");
  if (coAuthored(e)) return e.on_behalf_of?.name ?? t("Someone");
  if (e.actor.kind === "tool" && e.actor.name === "convergence") {
    return t("Bowrain");
  }
  if (e.actor.kind === "tool" && e.actor.name) {
    // A tool token names its tool as a slug ("dogfood-sync"): show it as words.
    const words = e.actor.name.replace(/[-_]+/g, " ");
    return words.charAt(0).toUpperCase() + words.slice(1);
  }
  return e.actor.name || e.on_behalf_of?.name || t("Someone");
}

/** What the row is about, after the kind: the stream, the outcome, the language. */
function objectOf(e: FeedEntry, uiLanguage: string): string | undefined {
  switch (e.kind) {
    case "push":
      return e.stream;
    case "convergence_run":
      if (e.state === "parked" && !waitsForReview(e)) return t("stopped");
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

/** The row's primary line: "Push · main", "Run · converged", "nb · 90%". */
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
  return e.actor.name || e.on_behalf_of?.name || t("Someone");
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
