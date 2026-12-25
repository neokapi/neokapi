// The words of the project feed, in the UI language. The server sends kinds,
// states and typed counts; each is worded here, with the language's plural
// rules, and nothing is built from a server sentence.
import { t, tx, type TxParamValue } from "@neokapi/i18n-react/runtime";
import type { ReactNode } from "react";
import { formatList } from "@neokapi/ui-primitives";
import type {
  FeedActor,
  FeedActorKind,
  FeedCard,
  FeedCount,
  FeedEntry,
} from "@neokapi/bowrain-client";
import {
  CONTEXT_OPERATIONS,
  ageOf,
  contextChangeLead,
  mainCount,
  targetChanges,
} from "@neokapi/bowrain-client";

/** The label of a feed kind: Push, Run, Review. */
export function kindLabel(kind: string): string {
  switch (kind) {
    case "push":
      return t("Push", "project feed kind");
    case "convergence_activity":
      return t("Run", "project feed kind");
    case "review_summary":
      return t("Review", "project feed kind");
    case "recipe_change":
      return t("Project settings", "project feed kind");
    case "context_change":
      return t("Context", "project feed kind");
    case "change_set":
      return t("Change", "project feed kind");
    case "coverage_milestone":
      return t("Coverage", "project feed kind");
    default:
      return t("Change", "project feed kind");
  }
}

/** A run's outcome or a change set's step; an unknown one as the server sent it. */
export function stateLabel(state: string): string {
  switch (state) {
    case "converged":
      return t("converged", "run outcome");
    case "parked":
      return t("parked", "run outcome");
    case "failed":
      return t("failed", "run outcome");
    case "canceled":
      return t("canceled", "run outcome");
    case "submitted":
      return t("submitted", "change set step");
    case "approved":
      return t("approved", "change set step");
    case "rejected":
      return t("rejected", "change set step");
    case "merged":
      return t("merged", "change set step");
    case "created":
      return t("opened", "change set step");
    case "abandoned":
      return t("abandoned", "change set step");
    case "superseded":
      return t("superseded", "change set step");
    case "returned":
      return t("sent back", "change set step");
    default:
      return state;
  }
}

/** The label of an actor kind. */
export function actorKindLabel(kind: FeedActorKind): string {
  switch (kind) {
    case "agent":
      return t("Agent", "feed actor kind");
    case "tool":
      return t("Tool", "feed actor kind");
    default:
      return t("Person", "feed actor kind");
  }
}

/**
 * What a count counts, in the form that agrees with it, without the number:
 * the label of a `StatRow` item.
 */
export function unitLabel(key: string, count: number): string {
  switch (key) {
    case "files":
      return t("{count, plural, one {file} other {files}}", { count });
    case "blocks":
      return t("{count, plural, one {block} other {blocks}}", { count });
    case "passes":
      return t("{count, plural, one {pass} other {passes}}", { count });
    case "locales":
      return t("{count, plural, one {language} other {languages}}", { count });
    case "produced":
      return t("{count, plural, one {translation} other {translations}}", { count });
    case "decisions":
      return t("{count, plural, one {decision} other {decisions}}", { count });
    case "approved":
      return t("approved", "review count");
    case "rejected":
      return t("rejected", "review count");
    case "unreviewed":
      return t("sent back", "review count");
    case "fixed":
      return t("fixed", "review count");
    case "bulk_approved":
      return t("approved in bulk", "review count");
    case "source_proposed":
      return t(
        "{count, plural, one {source approval sent for review} other {source approvals sent for review}}",
        { count },
      );
    case "source_accepted":
      return t(
        "{count, plural, one {source approval accepted} other {source approvals accepted}}",
        { count },
      );
    case "source_declined":
      return t(
        "{count, plural, one {source approval declined} other {source approvals declined}}",
        { count },
      );
    case "collections_added":
      return t("{count, plural, one {collection added} other {collections added}}", { count });
    case "collections_removed":
      return t("{count, plural, one {collection removed} other {collections removed}}", { count });
    case "coordinates_changed":
      return t("{count, plural, one {collection moved} other {collections moved}}", { count });
    case "targets_added":
      return t("{count, plural, one {language added} other {languages added}}", { count });
    case "targets_removed":
      return t("{count, plural, one {language removed} other {languages removed}}", { count });
    case "settings_changed":
      return t("{count, plural, one {setting changed} other {settings changed}}", { count });
    case "term":
      return t("{count, plural, one {term} other {terms}}", { count });
    case "term_rule":
      return t("{count, plural, one {term rule} other {term rules}}", { count });
    case "voice_rule":
      return t("{count, plural, one {voice rule} other {voice rules}}", { count });
    case "voice_profile":
      return t("{count, plural, one {voice profile} other {voice profiles}}", { count });
    case "note":
      return t("{count, plural, one {note} other {notes}}", { count });
    case "decision":
      return t("{count, plural, one {decision} other {decisions}}", { count });
    case "memory":
      return t("{count, plural, one {memory pair} other {memory pairs}}", { count });
    case "binding":
      return t("{count, plural, one {binding} other {bindings}}", { count });
    case "items":
      return t("{count, plural, one {item} other {items}}", { count });
    case "add":
      return t("added", "context operation");
    case "edit":
      return t("edited", "context operation");
    case "retire":
      return t("retired", "context operation");
    case "keep":
      return t("kept", "context operation");
    case "drop":
      return t("dropped", "context operation");
    case "attest":
      return t("reviewed", "context operation");
    case "propose":
      return t("waiting for review", "context operation");
    case "percent":
      return t("percent", "coverage");
    default:
      return key;
  }
}

function formatNumber(n: number, locale: string): string {
  try {
    return new Intl.NumberFormat(locale).format(n);
  } catch {
    return String(n);
  }
}

/** One count with its unit: "40 blocks", "90%". */
export function countText(c: FeedCount, locale: string): string {
  if (c.key === "percent") return `${formatNumber(c.n, locale)}%`;
  return `${formatNumber(c.n, locale)} ${unitLabel(c.key, c.n)}`;
}

/** The codes ISO 639 keeps for private use, which a project translates into to test. */
const TEST_LANGUAGE = /^q[a-t][a-z](?:[-_]|$)/i;

/** A language as the reader names it, else its code. A test language has no name. */
export function languageName(code: string, locale: string): string {
  if (TEST_LANGUAGE.test(code)) return t("Test language");
  try {
    const names = new Intl.DisplayNames([locale || "en", "en"], {
      type: "language",
      fallback: "none",
    });
    return names.of(code.replace(/_/g, "-")) ?? code;
  } catch {
    return code;
  }
}

/** The row's primary line: "Push · main", "Run · converged", "nb · 90%". */
export function entryTitle(e: FeedEntry, locale: string): string {
  if (e.kind === "coverage_milestone" && e.locales?.[0]) {
    const lang = languageName(e.locales[0], locale);
    const pct = e.counts.percent;
    return pct !== undefined ? `${lang} · ${countText({ key: "percent", n: pct }, locale)}` : lang;
  }
  let object: string | undefined;
  switch (e.kind) {
    case "push":
      object = e.stream;
      break;
    case "convergence_activity":
    case "change_set":
      object = e.state ? stateLabel(e.state) : undefined;
      break;
    case "review_summary":
      object = e.locales?.[0] ? languageName(e.locales[0], locale) : undefined;
      break;
    case "recipe_change": {
      const cols = e.diff?.collections ?? [];
      object = cols.length === 1 ? cols[0].name : undefined;
      break;
    }
  }
  return object ? `${kindLabel(e.kind)} · ${object}` : kindLabel(e.kind);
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

/** The agent that co-authored the entry, as the line beside its author names it. */
export function coAuthorLine(e: FeedEntry): string | undefined {
  if (!coAuthored(e)) return undefined;
  return e.actor.name
    ? t("Co-authored by {name}", { name: e.actor.name })
    : t("Co-authored by an agent");
}

/** The name the server gives the actor of a run nobody started. */
export const RUN_ACTOR = "convergence";

/**
 * Who did it, as a card names them: the member an agent worked for, or the
 * actor. A run nobody started is Bowrain's, and a tool's name is capitalised.
 */
export function actorName(e: FeedEntry): string {
  if (coAuthored(e)) return e.on_behalf_of?.name || t("Someone");
  if (e.actor.kind === "tool" && e.actor.name === RUN_ACTOR) return "Bowrain";
  if (e.actor.kind === "tool" && e.actor.name) {
    return e.actor.name.charAt(0).toUpperCase() + e.actor.name.slice(1);
  }
  return e.actor.name || e.on_behalf_of?.name || t("Someone");
}

/** Items joined the way the UI language lists them: "A, B and C". */
export function listOf(items: string[], locale: string): string {
  return formatList(items, { uiLocale: locale });
}

/** The compact time of an entry: now, 5m, 2h, yesterday, or the date. */
export function ageText(iso: string, locale: string, now = new Date()): string {
  const age = ageOf(iso, now);
  switch (age.unit) {
    case "now":
      return t("now", "feed time");
    case "minutes":
      return t("{count}m", { count: age.n });
    case "hours":
      return t("{count}h", { count: age.n });
    case "yesterday":
      return t("yesterday", "feed time");
    case "date":
      try {
        return new Intl.DateTimeFormat(locale, { day: "numeric", month: "short" }).format(age.date);
      } catch {
        return age.date.toDateString();
      }
  }
}

// The feed's sentences. Each is one message with the actor in it as `{actor}`,
// so a translator can put the name where the language wants it. A screen that
// draws the name in bold passes it as a node; anything else passes the name as
// text and gets a string back.

/** The actor of a sentence: their name as text, or a node that draws it. */
type Actor = TxParamValue;

/**
 * What a context change covers: "2 notes and 3 term rules" when it did one
 * thing to several kinds. The counts do not say which kind each of several
 * operations was for, so such a change counts its items together.
 */
function contextItems(e: FeedEntry, lead: FeedCount, locale: string): string {
  const counts = Object.entries(e.counts ?? {}).filter(([, n]) => n > 0);
  const kinds = counts.filter(([key]) => !CONTEXT_OPERATIONS.includes(key));
  if (kinds.length < 2 || counts.length - kinds.length !== 1) return countText(lead, locale);
  return listOf(
    kinds.map(([key, n]) => countText({ key, n }, locale)),
    locale,
  );
}

/** What a context change did to its items: "Ana kept 6 term rules". */
function contextSentence(e: FeedEntry, locale: string, actor: Actor): ReactNode {
  const lead = contextChangeLead(e);
  if (!lead) return tx("{actor} changed the context", { actor });
  const items = contextItems(e, lead.count, locale);
  switch (lead.op) {
    case "edit":
      return tx("{actor} edited {items}", { actor, items });
    case "keep":
      return tx("{actor} kept {items}", { actor, items });
    case "drop":
      return tx("{actor} dropped {items}", { actor, items });
    case "retire":
      return tx("{actor} retired {items}", { actor, items });
    case "attest":
      return tx("{actor} reviewed {items}", { actor, items });
    case "propose":
      return tx("{actor} proposed {items}", { actor, items });
    default:
      return tx("{actor} added {items}", { actor, items });
  }
}

/** Says that the owner approved work of their own, which nobody else could approve. */
export function approvedAlone(): string {
  return t("Approved alone, as the only reviewer");
}

/**
 * Who proposed what the entry's actor approved: "Proposed by Ana and Bo". For
 * their own work, that nobody else could approve it.
 */
export function proposedByLine(e: FeedEntry, locale: string): string | undefined {
  if (e.approved_alone) return approvedAlone();
  const by = e.proposed_by ?? [];
  if (by.length === 1 && by[0].viewer) return t("Proposed by you");
  const names = by.flatMap((m) => m.name ?? []);
  return names.length > 0 ? t("Proposed by {names}", { names: listOf(names, locale) }) : undefined;
}

function changeSetSentence(state: string, actor: Actor, name: string): ReactNode {
  switch (state) {
    case "created":
      return tx("{actor} opened {name}", { actor, name });
    case "approved":
      return tx("{actor} approved {name}", { actor, name });
    case "rejected":
      return tx("{actor} rejected {name}", { actor, name });
    case "merged":
      return tx("{actor} merged {name}", { actor, name });
    case "abandoned":
      return tx("{actor} abandoned {name}", { actor, name });
    case "superseded":
      return tx("{actor} replaced {name}", { actor, name });
    case "returned":
      return tx("{name} waits for approval again", { name });
    default:
      return tx("{actor} submitted {name} for review", { actor, name });
  }
}

function pushSentence(e: FeedEntry, actor: Actor): ReactNode {
  const c = e.counts ?? {};
  if (c.blocks === undefined) {
    // A push that stored nothing and sent source approvals for review.
    if (c.source_proposed) {
      return tx(
        "{count, plural, one {{actor} sent # source approval for review} other {{actor} sent # source approvals for review}}",
        { actor, count: c.source_proposed },
      );
    }
    if (c.files_removed) {
      return tx("{count, plural, one {{actor} removed # file} other {{actor} removed # files}}", {
        actor,
        count: c.files_removed,
      });
    }
    return tx("{actor} synced the repository", { actor });
  }
  return e.stream
    ? tx(
        "{count, plural, one {{actor} pushed # block to {stream}} other {{actor} pushed # blocks to {stream}}}",
        { actor, count: c.blocks, stream: e.stream },
      )
    : tx("{count, plural, one {{actor} pushed # block} other {{actor} pushed # blocks}}", {
        actor,
        count: c.blocks,
      });
}

/** Why a run stopped on something other than review, or undefined for any other reason. */
function stoppedSentence(reason: string, actor: Actor): ReactNode | undefined {
  switch (reason) {
    case "needs_credits":
      return tx("{actor} stopped because the workspace is out of AI credits", { actor });
    case "needs_ai_key":
      return tx("{actor} stopped because the workspace's AI provider refused the request", {
        actor,
      });
    case "rate_limited":
      return tx("{actor} stopped because the AI provider is limiting requests", { actor });
    case "quota_exceeded":
      return tx("{actor} stopped because the workspace reached its monthly AI usage limit", {
        actor,
      });
    case "provider_quota":
      return tx("{actor} stopped because the AI provider's quota ran out", { actor });
    case "no_target_locales":
      return tx("{actor} stopped because the project has no target languages", { actor });
    case "needs_person":
      return tx("{actor} left some files for a person to translate", { actor });
    case "ai_unavailable":
      return tx("{actor} stopped because the AI service is unavailable", { actor });
    case "drive_panicked":
      return tx("{actor} stopped after repeated internal errors", { actor });
    case "source_not_ready":
      return tx("{actor} is waiting for the source text to be reviewed", { actor });
    default:
      return undefined;
  }
}

/**
 * A parked run, worded from why it stopped, as the phone app words it. No
 * reason, or no_progress, means the run drafted what it could and the rest
 * waits for review.
 */
function parkedSentence(
  reason: string | undefined,
  actor: Actor,
  count: number,
  languages: number,
  language: string | undefined,
): ReactNode {
  const stopped = reason ? stoppedSentence(reason, actor) : undefined;
  if (stopped) return stopped;
  if (reason === "checks_failing") {
    return language
      ? tx(
          "{count, plural, one {{actor} drafted # translation in {language}, and it fails checks} other {{actor} drafted # translations in {language}, and some fail checks}}",
          { actor, count, language },
        )
      : tx(
          "{count, plural, one {{actor} drafted # translation in {languages, plural, one {# language} other {# languages}}, and it fails checks} other {{actor} drafted # translations in {languages, plural, one {# language} other {# languages}}, and some fail checks}}",
          { actor, count, languages },
        );
  }
  if (reason && reason !== "no_progress") {
    return tx("{actor} stopped before finishing", { actor });
  }
  if (count === 0) return tx("{actor} has translations waiting for review", { actor });
  return language
    ? tx(
        "{count, plural, one {{actor} drafted # translation in {language} for review} other {{actor} drafted # translations in {language} for review}}",
        { actor, count, language },
      )
    : tx(
        "{actor} drafted {count, plural, one {# translation} other {# translations}} in {languages, plural, one {# language} other {# languages}} for review",
        { actor, count, languages },
      );
}

function runSentence(e: FeedEntry, locale: string, actor: Actor): ReactNode {
  const c = e.counts ?? {};
  if (e.state === "failed") return tx("{actor} could not finish a run", { actor });
  if (e.state === "canceled") return tx("{actor} canceled a run", { actor });
  const produced = c.produced ?? 0;
  const n = e.locales?.length ?? c.locales ?? 0;
  const language = n === 1 && e.locales ? languageName(e.locales[0], locale) : undefined;
  if (e.state === "parked") return parkedSentence(e.stall_reason, actor, produced, n, language);
  if (produced === 0) return tx("{actor} had nothing to draft", { actor });
  if (language) {
    return tx(
      "{count, plural, one {{actor} drafted # translation in {language}} other {{actor} drafted # translations in {language}}}",
      { actor, count: produced, language },
    );
  }
  return tx(
    "{actor} drafted {count, plural, one {# translation} other {# translations}} in {languages, plural, one {# language} other {# languages}}",
    { actor, count: produced, languages: n },
  );
}

/** Review decisions of one kind, as the sentence for that kind alone. */
function reviewedOneKind(kind: string, actor: Actor, count: number, language: string): ReactNode {
  const values = { actor, count, language };
  switch (kind) {
    case "fixed":
      return tx(
        "{count, plural, one {{actor} fixed # translation in {language}} other {{actor} fixed # translations in {language}}}",
        values,
      );
    case "rejected":
      return tx(
        "{count, plural, one {{actor} rejected # translation in {language}} other {{actor} rejected # translations in {language}}}",
        values,
      );
    case "unreviewed":
      return tx(
        "{count, plural, one {{actor} sent back # translation in {language}} other {{actor} sent back # translations in {language}}}",
        values,
      );
    default:
      return tx(
        "{count, plural, one {{actor} approved # translation in {language}} other {{actor} approved # translations in {language}}}",
        values,
      );
  }
}

function reviewSentence(e: FeedEntry, locale: string, actor: Actor): ReactNode {
  const c = e.counts ?? {};
  // Approvals one by one and in bulk read as one count; the split bar keeps
  // the detail.
  const kinds: Record<string, number> = {
    approved: (c.approved ?? 0) + (c.bulk_approved ?? 0),
    fixed: c.fixed ?? 0,
    rejected: c.rejected ?? 0,
    unreviewed: c.unreviewed ?? 0,
  };
  const decided = Object.keys(kinds).filter((k) => kinds[k] > 0);
  const count = decided.reduce((sum, k) => sum + kinds[k], 0);
  const accepted = c.source_accepted ?? 0;
  const declined = c.source_declined ?? 0;
  const sources = accepted + declined;
  const language = e.locales?.[0] ? languageName(e.locales[0], locale) : "";

  if (!language) {
    return count
      ? tx(
          "{count, plural, one {{actor} reviewed # translation} other {{actor} reviewed # translations}}",
          { actor, count },
        )
      : tx("{actor} reviewed translations", { actor });
  }
  if (count === 0) {
    if (accepted && declined) {
      return tx(
        "{actor} accepted {accepted, plural, one {# source approval} other {# source approvals}} and declined {declined, plural, one {# source approval} other {# source approvals}} in {language}",
        { actor, accepted, declined, language },
      );
    }
    if (accepted) {
      return tx(
        "{count, plural, one {{actor} accepted # source approval in {language}} other {{actor} accepted # source approvals in {language}}}",
        { actor, count: accepted, language },
      );
    }
    if (declined) {
      return tx(
        "{count, plural, one {{actor} declined # source approval in {language}} other {{actor} declined # source approvals in {language}}}",
        { actor, count: declined, language },
      );
    }
    return tx("{actor} reviewed translations in {language}", { actor, language });
  }
  if (sources) {
    return tx(
      "{actor} reviewed {count, plural, one {# translation} other {# translations}} and decided on {sources, plural, one {# source approval} other {# source approvals}} in {language}",
      { actor, count, sources, language },
    );
  }
  if (decided.length === 1) return reviewedOneKind(decided[0], actor, count, language);
  return tx(
    "{count, plural, one {{actor} reviewed # translation in {language}} other {{actor} reviewed # translations in {language}}}",
    { actor, count, language },
  );
}

function recipeSentence(e: FeedEntry, locale: string, actor: Actor): ReactNode {
  const { added, removed } = targetChanges(e);
  const collections = e.diff?.collections ?? [];
  const settings = e.diff?.settings ?? [];
  const groups = [added, removed, collections, settings].filter((g) => g.length > 0);
  if (groups.length === 0) return tx("{actor} made a change", { actor });
  if (groups.length > 1 || collections.length > 1) {
    // The preview lists each change; the sentence counts them.
    const count = added.length + removed.length + collections.length + settings.length;
    return tx(
      "{count, plural, one {{actor} made # change to the project settings} other {{actor} made # changes to the project settings}}",
      { actor, count },
    );
  }
  const names = (codes: string[]) =>
    listOf(
      codes.map((l) => languageName(l, locale)),
      locale,
    );
  if (added.length) return tx("{actor} added {languages}", { actor, languages: names(added) });
  if (removed.length) {
    return tx("{actor} removed {languages}", { actor, languages: names(removed) });
  }
  if (collections.length) {
    const col = collections[0];
    if (col.change === "added")
      return tx("{actor} added the {name} collection", { actor, name: col.name });
    if (col.change === "removed") {
      return tx("{actor} removed the {name} collection", { actor, name: col.name });
    }
    return tx("{actor} moved {name}", { actor, name: col.name });
  }
  return tx("{count, plural, one {{actor} changed # setting} other {{actor} changed # settings}}", {
    actor,
    count: settings.length,
  });
}

/**
 * What happened, as one sentence with the actor in it: "Ana pushed 40 blocks
 * to main", "Ana proposed 6 term rules". With no actor given, the sentence
 * names them as `actorName` does and is a string, for a label or a list; a
 * node given as the actor, such as their name in bold, is drawn inside it.
 */
export function entrySentence(e: FeedEntry, locale: string): string;
export function entrySentence(e: FeedEntry, locale: string, actor: ReactNode): ReactNode;
export function entrySentence(e: FeedEntry, locale: string, actor?: ReactNode): ReactNode {
  const who: Actor = actor ?? actorName(e);
  const c = e.counts ?? {};
  switch (e.kind) {
    case "push":
      return pushSentence(e, who);
    case "convergence_activity":
      return runSentence(e, locale, who);
    case "review_summary":
      return reviewSentence(e, locale, who);
    case "recipe_change":
      return recipeSentence(e, locale, who);
    case "context_change":
      return contextSentence(e, locale, who);
    case "change_set":
      return changeSetSentence(e.state ?? "", who, e.name || t("a change set"));
    case "coverage_milestone": {
      const language = e.locales?.[0] ? languageName(e.locales[0], locale) : "";
      return t("{language} reached {percent}%", { language, percent: c.percent ?? 0 });
    }
    default:
      return tx("{actor} made a change", { actor: who });
  }
}

/** The sentence of a folded card: "Ana ran 3 times". */
export function foldedSentence(card: FeedCard, locale: string): string;
export function foldedSentence(card: FeedCard, locale: string, actor: ReactNode): ReactNode;
export function foldedSentence(card: FeedCard, locale: string, actor?: ReactNode): ReactNode {
  const lead = card.entries[0];
  const who: Actor = actor ?? actorName(lead);
  const count = card.entries.length;
  if (count >= 2) {
    switch (lead.kind) {
      case "push":
        return tx("{count, plural, one {{actor} pushed # time} other {{actor} pushed # times}}", {
          actor: who,
          count,
        });
      case "convergence_activity":
        return tx("{count, plural, one {{actor} ran # time} other {{actor} ran # times}}", {
          actor: who,
          count,
        });
      case "context_change":
        return tx(
          "{count, plural, one {{actor} made # context change} other {{actor} made # context changes}}",
          { actor: who, count },
        );
      case "change_set":
        return tx(
          "{count, plural, one {{actor} updated # change set} other {{actor} updated # change sets}}",
          { actor: who, count },
        );
    }
  }
  return entrySentence(lead, locale, who);
}

/** The count a row leads with, worded, or undefined. */
export function mainCountText(e: FeedEntry, locale: string): string | undefined {
  if (e.kind === "coverage_milestone") return undefined;
  const c = mainCount(e);
  return c ? countText(c, locale) : undefined;
}
