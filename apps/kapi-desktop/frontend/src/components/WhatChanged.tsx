// What changed, on Home: the newest sessions of the operation log, each with
// who worked, when, and the first of the rules it touched. A session opens in
// Activity, which lists all of them and holds what a person can do with one.
// The translations the app recycled by itself are a row among them, at their
// time.
//
// It reads the same answer as Activity, and follows it the same way: the
// backend emits `workspace:changed` when another process records something.

import { useQuery } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  EmptyState,
  ErrorNotice,
  RowsShape,
  SectionHeading,
  When,
} from "@neokapi/ui-primitives";
import { NEEDS_YOU_COVER } from "@neokapi/project-screens";
import { api } from "../hooks/useApi";
import { useInvalidateOnEvent } from "../hooks/useInvalidateOnEvent";
import { qk } from "../lib/queryKeys";
import { ActorName, SessionCounts, SessionMark, SubjectLine, kindLabel } from "./ContextFeed";
import { CONTEXT_FEED_LIMIT } from "./ContextFeedPanel";
import type {
  ContextActor,
  ContextFeed,
  ContextFeedEntry,
  ContextFeedGroup,
  RecycledNote,
} from "../types/api";

/** The most sessions Home shows, and the most rows of one. */
const SESSIONS = 5;
const ENTRIES = 3;

/** A session, and what it changed: a row for each rule it touched. */
interface Change {
  group: ContextFeedGroup;
  rows: ContextFeedEntry[];
}

/**
 * The sessions that changed something, newest first. A rule that was recorded
 * and then kept is one row, in the state it is in now. The evidence kapi counts
 * by itself changes no rule, and neither does the note of who wrote a file it
 * read, so a session of nothing else is left out; Activity lists it.
 */
export function changesOf(groups: readonly ContextFeedGroup[]): Change[] {
  return groups.flatMap((group) => {
    const rules = new Set<string>();
    const rows = group.entries.filter((entry) => {
      const rule = entry.target ?? entry.short;
      if (entry.kind === "signal" || (entry.kind === "import" && !entry.import)) return false;
      if (rules.has(rule)) return false;
      rules.add(rule);
      return true;
    });
    return rows.length > 0 || group.checked > 0 ? [{ group, rows }] : [];
  });
}

export interface WhatChangedProps {
  /**
   * The project's workspace key, or null for every project's sessions, each
   * with its name. Undefined while the key is read.
   */
  projectKey: string | null | undefined;
  /** Why the key could not be read. */
  error?: unknown;
  /** Pre-loaded feed for Storybook and tests, which reach no backend. */
  feed?: ContextFeed;
  /** The new translations the app added from the content memory, or none. */
  recycled?: RecycledNote | null;
  /** Open Activity: on one session, or on the newest. */
  onOpen: (session?: string) => void;
}

export function WhatChanged({
  projectKey,
  error: keyError,
  feed: given,
  recycled,
  onOpen,
}: WhatChangedProps) {
  const key = qk.contextFeed(projectKey ?? "");
  const query = useQuery({
    queryKey: key,
    queryFn: () => api.contextFeed(projectKey ?? "", CONTEXT_FEED_LIMIT),
    enabled: !given && projectKey !== undefined && !keyError,
    placeholderData: (previous) => previous,
  });
  useInvalidateOnEvent("workspace:changed", [key]);

  const feed = given ?? query.data;
  const error = keyError ?? query.error;
  const changes = changesOf(feed?.groups ?? []).slice(0, SESSIONS);
  const added = recycled && recycled.blocks > 0 ? recycled : null;
  // The row stands before the first session that is older than it.
  const older = added
    ? changes.findIndex(({ group }) => Date.parse(group.last) < Date.parse(added.at))
    : -1;
  const place = older < 0 ? changes.length : older;
  const session = ({ group, rows }: Change) => (
    <Session
      key={group.id}
      group={group}
      rows={rows}
      showProject={projectKey === null}
      onOpen={() => onOpen(group.id)}
    />
  );
  return (
    <section data-slot="what-changed" className="space-y-2">
      <div className="flex min-h-6 items-center justify-between gap-3">
        <SectionHeading>{t("What changed")}</SectionHeading>
        {!!feed?.groups.length && (
          <Button
            variant="link"
            size="sm"
            className="h-auto px-1 text-xs"
            data-slot="what-changed-all"
            onClick={() => onOpen()}
          >
            {t("All activity")}
          </Button>
        )}
      </div>
      {error ? (
        <ErrorNotice error={error} title={t("What changed could not be read")} />
      ) : !feed ? (
        <RowsShape look="card" rows={4} mark="icon" second trail />
      ) : changes.length === 0 && !added ? (
        <EmptyState title={t("Nothing has changed yet")} />
      ) : (
        <ul className="divide-y divide-border/60 overflow-hidden rounded-xl border bg-card text-sm">
          {changes.slice(0, place).map(session)}
          {added && <Recycled note={added} />}
          {changes.slice(place).map(session)}
        </ul>
      )}
    </section>
  );
}

/** The translations the app added from the content memory when it read the files. */
function Recycled({ note }: { note: RecycledNote }) {
  return (
    <li className="flex gap-3 px-4 py-3" data-slot="what-changed-recycled">
      <span className="mt-px shrink-0">
        <SessionMark actor={KAPI} />
      </span>
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex items-baseline justify-between gap-3">
          <span className="font-medium">
            <ActorName actor={KAPI} />
          </span>
          <When
            iso={note.at}
            relative
            className="shrink-0 text-xs whitespace-nowrap text-muted-foreground"
          />
        </div>
        <p className="text-xs text-muted-foreground">
          {t(
            "{count, plural, one {# block recycled} other {# blocks recycled}}",
            "new translations from the content memory, added when the app read the files",
            { count: note.blocks },
          )}
        </p>
      </div>
    </li>
  );
}

const KAPI: ContextActor = { kind: "tool", name: "kapi" };

/** One session: who, when, what it came to, and the first rules it touched. */
function Session({
  group,
  rows,
  showProject,
  onOpen,
}: Change & {
  showProject: boolean;
  onOpen: () => void;
}) {
  const more = rows.length - ENTRIES;
  return (
    <li className="relative flex gap-3 px-4 py-3" data-slot="what-changed-session">
      <span className="mt-px shrink-0">
        <SessionMark actor={group.actor} />
      </span>
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex items-baseline justify-between gap-3">
          <button
            type="button"
            className={`min-w-0 truncate text-left ${NEEDS_YOU_COVER}`}
            onClick={onOpen}
          >
            <span className="font-medium">
              <ActorName actor={group.actor} />
            </span>
            {showProject && group.project_name && (
              <span className="ml-1.5 text-muted-foreground" translate="no">
                {group.project_name}
              </span>
            )}
          </button>
          <When
            iso={group.last}
            relative
            className="shrink-0 text-xs whitespace-nowrap text-muted-foreground"
          />
        </div>
        <p className="text-xs text-muted-foreground">
          <SessionCounts group={group} />
        </p>
        {rows.length > 0 && (
          <ul className="space-y-0.5 pt-0.5">
            {rows.slice(0, ENTRIES).map((entry) => (
              <li
                key={entry.id}
                data-slot="what-changed-entry"
                className="flex items-baseline gap-2"
              >
                <span className="min-w-0 truncate">
                  <SubjectLine entry={entry} />
                </span>
                <span className="shrink-0 text-xs text-muted-foreground">{kindLabel(entry)}</span>
                {/* A person's day can span projects; then each row names its own. */}
                {showProject && !group.project_name && entry.project_name && (
                  <span className="shrink-0 text-xs text-muted-foreground" translate="no">
                    {entry.project_name}
                  </span>
                )}
              </li>
            ))}
            {more > 0 && (
              <li className="text-xs text-muted-foreground">
                {t("and {count, number} more", "rules a session touched, after the first of them", {
                  count: more,
                })}
              </li>
            )}
          </ul>
        )}
      </div>
    </li>
  );
}
