// The sentence of one row in a workspace's activity list, in the UI language.
// The server stores a type, the event's data and typed counts beside an English
// summary; the sentence is worded here from the first three. The summary is
// shown only for a row this file has no words for.
import { t, tx, type TxParamValue } from "@neokapi/i18n-react/runtime";
import type { ReactNode } from "react";
import { contextChangeLead, type FeedEntry, type FeedKind } from "@neokapi/bowrain-client";
import type { ActivityInfo } from "../types/api";
import {
  RUN_ACTOR,
  approvedAlone,
  entrySentence,
  languageInSentence,
  languageName,
} from "./labels";

/** Who a row is by: a run of Bowrain's own, a named person or tool, or the system. */
export function activityActor(a: ActivityInfo): string {
  if (a.actor_name === RUN_ACTOR) return "Bowrain";
  return a.actor_name || t("System");
}

/** What a recipe change changed, as the event stored it, or undefined. */
function recipeDiff(raw: string | undefined): FeedEntry["diff"] {
  if (!raw) return undefined;
  try {
    return JSON.parse(raw) as FeedEntry["diff"];
  } catch {
    return undefined;
  }
}

/**
 * The feed entry behind a row of the project feed, as far as its sentence reads
 * it. A change set's name stays out: it can repeat words of a text, and this
 * list has never shown them.
 */
function entryOf(a: ActivityInfo): FeedEntry {
  const data = a.data ?? {};
  return {
    id: a.id,
    kind: (a.kind === "convergence_run" ? "convergence_activity" : a.kind) as FeedKind,
    at: a.created_at,
    actor: { id: a.actor_id, kind: "person", name: activityActor(a) },
    counts: a.counts ?? {},
    locales: a.locales,
    stream: a.stream,
    state: data.state,
    stall_reason: data.stall_reason,
    diff: recipeDiff(data.recipe_diff),
    approved_alone: data.review_basis === "solo_owner",
    link: { screen: "stream" },
  };
}

/** What a row says beside its sentence: that the owner approved their own work alone. */
export function activityNote(a: ActivityInfo): string | undefined {
  return entryOf(a).approved_alone ? approvedAlone() : undefined;
}

/** A count the event stored, or undefined where it holds none. */
function countIn(data: Record<string, string>, key: string): number | undefined {
  return /^\d+$/.test(data[key] ?? "") ? Number(data[key]) : undefined;
}

/** What a quality gate found in a language. Nobody acted, so the sentence names no actor. */
function gateSentence(met: boolean, data: Record<string, string>, locale: string) {
  const actual = countIn(data, "actual");
  if (!data.locale || (!met && actual === undefined)) return undefined;
  const count = actual ?? 0;
  const language = languageName(data.locale, locale);
  switch (data.gate_name) {
    case "translated": {
      const into = languageInSentence(data.locale, locale);
      if (met) return t("All content is translated into {language}", { language: into });
      const total = countIn(data, "required");
      if (total === undefined) return undefined;
      if (total === 0)
        return t("There is nothing to translate into {language}", { language: into });
      return t(
        "{total, plural, one {{count, number} of # block is translated into {language}} other {{count, number} of # blocks are translated into {language}}}",
        { total, count, language: into },
      );
    }
    case "checks":
      return met
        ? t("No {language} translation fails a check", { language })
        : t(
            "{count, plural, one {# {language} translation fails a check} other {# {language} translations fail a check}}",
            { count, language },
          );
    case "terms":
      return met
        ? t("The terms of every {language} translation are checked", { language })
        : t(
            "{count, plural, one {The terms of # {language} translation are not checked} other {The terms of # {language} translations are not checked}}",
            { count, language },
          );
    case "stale":
      return met
        ? t("No {language} decision is about source text that has changed", { language })
        : t(
            "{count, plural, one {# {language} decision is about source text that has changed} other {# {language} decisions are about source text that has changed}}",
            { count, language },
          );
    case "rejected":
      return met
        ? t("No {language} translation is rejected", { language })
        : t(
            "{count, plural, one {# {language} translation is rejected} other {# {language} translations are rejected}}",
            { count, language },
          );
    default:
      return undefined;
  }
}

/**
 * What a failed job was for, or undefined for a kind this page does not know.
 * Only a translation job's item is a file's name; the other kinds carry a
 * marker there.
 */
function failedJob(data: Record<string, string>, locale: string): string | undefined {
  switch (data.job_kind) {
    case "sync":
      return t("A push could not be finished");
    case "ingest":
      return t("A repository could not be read");
    case "project-check":
      return t("The checks of a project could not be finished");
    case "model-sweep":
      return t("A model evaluation could not be finished");
    case "translation": {
      const language = data.target_locale ? languageInSentence(data.target_locale, locale) : "";
      if (data.item && language) {
        return t("{item} could not be translated into {language}", { item: data.item, language });
      }
      if (data.item) return t("{item} could not be translated", { item: data.item });
      return t("A translation could not be finished");
    }
    default:
      return undefined;
  }
}

/** What could not be finished, and the reason the server recorded for it. */
function failedJobSentence(data: Record<string, string>, locale: string): string | undefined {
  const what = failedJob(data, locale);
  return what && data.error ? t("{what}: {reason}", { what, reason: data.error }) : what;
}

/** The sentence of a row outside the project feed, by its type, or undefined. */
function rowSentence(a: ActivityInfo, locale: string, actor: TxParamValue): ReactNode | undefined {
  const data = a.data ?? {};
  const { name, stream } = data;
  const language = data.locale ? languageName(data.locale, locale) : "";
  switch (a.type) {
    case "project.created":
      return name && tx("{actor} created the project {name}", { actor, name });
    case "project.updated":
      return name && tx("{actor} changed the project {name}", { actor, name });
    case "project.deleted":
      return tx("{actor} deleted a project", { actor });
    case "collection.created":
      return name && tx("{actor} created the collection {name}", { actor, name });
    case "version.created":
      return data.label && tx("{actor} created the version {name}", { actor, name: data.label });
    case "stream.created":
      return stream && tx("{actor} created the stream {stream}", { actor, stream });
    case "stream.merged":
      return stream && tx("{actor} merged the stream {stream}", { actor, stream });
    case "stream.deleted":
      return stream && tx("{actor} deleted the stream {stream}", { actor, stream });
    case "stream.locked":
      return stream && tx("{actor} locked the stream {stream}", { actor, stream });
    case "stream.unlocked":
      return stream && tx("{actor} unlocked the stream {stream}", { actor, stream });
    case "stream.tagged":
      return (
        stream &&
        data.tag &&
        tx("{actor} tagged the stream {stream} as {tag}", { actor, stream, tag: data.tag })
      );
    case "work.tried_again": {
      const count = countIn(data, "reopened_count");
      if (count === undefined) return undefined;
      return language
        ? tx(
            "{count, plural, one {{actor} sent # file that needed a person back to drafting in {language}} other {{actor} sent # files that needed a person back to drafting in {language}}}",
            { actor, count, language: languageInSentence(data.locale, locale) },
          )
        : tx(
            "{count, plural, one {{actor} sent # file that needed a person back to drafting} other {{actor} sent # files that needed a person back to drafting}}",
            { actor, count },
          );
    }
    case "work.rechecked":
      return language
        ? tx("{actor} asked for the {language} translations to be checked again", {
            actor,
            language,
          })
        : tx("{actor} asked for the translations to be checked again", { actor });
    case "work.older_prompt_decided": {
      const count = countIn(data, "count");
      if (count === undefined) return undefined;
      return data.decision === "retranslate"
        ? tx(
            "{count, plural, one {{actor} asked for # AI translation made with an older prompt to be translated again} other {{actor} asked for # AI translations made with an older prompt to be translated again}}",
            { actor, count },
          )
        : tx(
            "{count, plural, one {{actor} kept # AI translation made with an older prompt} other {{actor} kept # AI translations made with an older prompt}}",
            { actor, count },
          );
    }
    case "gate.passed":
      return gateSentence(true, data, locale);
    case "gate.failed":
      return gateSentence(false, data, locale);
    case "flow.failed":
      return failedJobSentence(data, locale);
    case "voice.drift":
      return (
        data.baseline_avg &&
        data.recent_avg &&
        t("The voice score fell from {before, number} to {after, number}", {
          before: Number(data.baseline_avg),
          after: Number(data.recent_avg),
        })
      );
    case "pilot.started":
      return stream && tx("{actor} started trying a change on {stream}", { actor, stream });
    case "pilot.stopped":
      return stream && tx("{actor} stopped trying a change on {stream}", { actor, stream });
    case "concept.created":
      return tx("{actor} created a concept", { actor });
    case "concept.updated":
      return tx("{actor} changed a concept", { actor });
    case "concept.deleted":
      return tx("{actor} deleted a concept", { actor });
    case "concept.term.status_changed":
      return tx("{actor} changed the status of a term", { actor });
    case "concept.relation.added":
      return tx("{actor} connected two concepts", { actor });
    case "concept.relation.removed":
      return tx("{actor} removed the connection between two concepts", { actor });
    case "observation.added":
      return tx("{actor} recorded an observation", { actor });
    case "comment.added":
      return tx("{actor} commented on a concept", { actor });
    default:
      return undefined;
  }
}

/**
 * Whether a row of the project feed carries what its sentence is made of. One
 * that does not, such as a push recorded before the server counted blocks,
 * would read as though nothing had happened.
 */
function hasSentence(e: FeedEntry): boolean {
  const c = e.counts;
  switch (e.kind) {
    case "push":
      return c.blocks !== undefined || !!c.source_proposed || !!c.files_removed;
    case "convergence_activity":
    case "change_set":
      return !!e.state;
    case "review_summary":
      return !!e.locales?.length && Object.values(c).some((n) => n > 0);
    case "recipe_change":
      return !!e.diff;
    case "context_change":
      return !!contextChangeLead(e);
    default:
      return false;
  }
}

/**
 * The stored summary of a row, cut to a readable length: a push recorded
 * before the server counted files carries every path in it.
 */
const SUMMARY_MAX = 200;
function storedSummary(summary: string): string {
  if (summary.length <= SUMMARY_MAX) return summary;
  return summary.slice(0, SUMMARY_MAX).trimEnd() + "…";
}

/**
 * What a row of the activity list says, as one sentence: "Ada created the
 * project Help Center", "2 French translations fail a check". With no actor
 * given it names them as `activityActor` does and is a string; a node given as
 * the actor, such as the name in bold, is drawn inside the sentence.
 */
export function activitySentence(a: ActivityInfo, locale: string): string;
export function activitySentence(a: ActivityInfo, locale: string, actor: ReactNode): ReactNode;
export function activitySentence(a: ActivityInfo, locale: string, actor?: ReactNode): ReactNode {
  const who = actor ?? activityActor(a);
  const entry = a.kind ? entryOf(a) : undefined;
  return (
    (entry
      ? hasSentence(entry) && entrySentence(entry, locale, who)
      : rowSentence(a, locale, who)) ||
    tx("{actor} {summary}", "an activity: who acted, then what the server recorded", {
      actor: who,
      summary: storedSummary(a.summary),
    })
  );
}
