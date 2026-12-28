// The Home tab's view of the review inbox (GET /auth/me/review): what waits
// for the person, totalled per workspace and per project, and the project
// whose plan Home shows first. The server counts and orders the inbox and
// names each plan's next step; this file only sums and looks up what it
// returned.
import {
  nextPlanStep,
  type BowrainClient,
  type ContextInboxEntry,
  type PlanStep,
  type PlanWait,
  type ReviewHome,
  type ReviewInboxLanguage,
  type ReviewInboxProject,
  type SourceInboxEntry,
} from "@neokapi/bowrain-client";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";

import { useAuth } from "./auth";
import { useOnline } from "./online";
import { useReadState } from "./readState";
import type { RecentProject } from "./recentProject";

/** The query key the Review tab and the Home tab share. */
export const inboxKey = ["review-inbox"] as const;

/** The read of the review inbox. */
export function inboxQuery(client: BowrainClient) {
  return {
    queryKey: inboxKey,
    queryFn: ({ signal }: { signal: AbortSignal }) => client.with({ signal }).reviewHome(),
  };
}

/** The review inbox, in the cache the Review tab reads too. */
export function useReviewHome() {
  const { client } = useAuth();
  return useQuery(inboxQuery(client));
}

/**
 * What waits for the person everywhere, the number Home's workspaces add up
 * to, or 0 while the count is not known. A count that could not be refreshed
 * stands. It reads the inbox the screens asked for and makes no request.
 */
export function useWaitingCount(): number {
  const { client } = useAuth();
  const inbox = useQuery({ ...inboxQuery(client), enabled: false });
  return waitingTotal(summarize(inbox.data).total);
}

/** The number on the Review tab: none when nothing waits, and "99+" past 99. */
export function badgeOf(waiting: number): string | undefined {
  if (waiting <= 0) return undefined;
  return waiting > 99 ? "99+" : String(waiting);
}

/**
 * Whether a query has given its first answer: data, or a failed attempt. A
 * screen that lays its cards out from the inbox waits for this, so a failing
 * inbox holds the screen for one attempt rather than the whole retry sequence.
 */
export function hasAnswered(query: { isPending: boolean; failureCount: number }): boolean {
  return !query.isPending || query.failureCount > 0;
}

/**
 * What a screen may say about the counts the inbox gives: they are loading,
 * they are known, or they could not be loaded (a failed request, or a server
 * without the inbox route). Unknown counts are never shown as zero.
 */
export type InboxCounts = "loading" | "known" | "stale" | "unknown";

/**
 * The state of the inbox's counts. `stale`: the device holds counts, and the
 * last attempt to refresh them failed, so they may be out of date.
 */
export function inboxCounts(query: {
  data: ReviewHome | null | undefined;
  isPending: boolean;
  isError?: boolean;
  failureCount: number;
}): InboxCounts {
  if (query.data) return query.isError || query.failureCount > 0 ? "stale" : "known";
  return hasAnswered(query) ? "unknown" : "loading";
}

/** Whether the inbox request failed, so a screen offers a retry. */
export function inboxFailed(query: { isError: boolean; failureCount: number }): boolean {
  return query.isError || query.failureCount > 0;
}

/** The notice under a list whose counts are not current: none, unloaded, or possibly out of date. */
export function countsNotice(counts: InboxCounts, failed: boolean): "failed" | "stale" | null {
  if (counts === "stale") return "stale";
  if (counts === "unknown" && failed) return "failed";
  return null;
}

/** What a list may show of the inbox's counts. */
export interface ShownCounts {
  counts: InboxCounts;
  /** The inbox has given its first answer, or cannot without a connection. */
  settled: boolean;
  /** The notice under the list. Offline there is none: the offline line covers it. */
  notice: "failed" | "stale" | null;
}

export function useInboxCounts(inbox: UseQueryResult<ReviewHome | null>): ShownCounts {
  const online = useOnline();
  const away = useReadState(inbox) === "away";
  const counts = away ? "unknown" : inboxCounts(inbox);
  return {
    counts,
    settled: counts !== "loading",
    notice: online ? countsNotice(counts, inboxFailed(inbox)) : null,
  };
}

/** What waits in one project, one workspace, or everywhere. */
export interface Waiting {
  /** Translations waiting, over every language. */
  translations: number;
  /** Context items waiting. */
  context: number;
  /** Source approvals a push sent for review, waiting for the person. */
  sources: number;
  /** Languages with a translation waiting. */
  languages: number;
}

/** What waits in one project, with the inbox's entries for it. */
export interface ProjectWaiting extends Waiting {
  byLocale: Map<string, ReviewInboxLanguage>;
  contextEntry?: ContextInboxEntry;
  sourceEntry?: SourceInboxEntry;
}

export interface HomeSummary {
  total: Waiting;
  byWorkspace: Map<string, Waiting>;
  /** Keyed by `projectKey(workspace, project)`. */
  byProject: Map<string, ProjectWaiting>;
}

const none = (): Waiting => ({ translations: 0, context: 0, sources: 0, languages: 0 });

/** Everything that waits: translations, context and source approvals. */
export function waitingTotal(w: Waiting | undefined): number {
  return (w?.translations ?? 0) + (w?.context ?? 0) + (w?.sources ?? 0);
}

/** Whether anything waits. */
export function anyWaiting(w: Waiting | undefined): boolean {
  return waitingTotal(w) > 0;
}

export const projectKey = (ws: string, project: string) => `${ws}/${project}`;

/** Total the inbox per workspace and per project. */
export function summarize(home: ReviewHome | null | undefined): HomeSummary {
  const total = none();
  const byWorkspace = new Map<string, Waiting>();
  const byProject = new Map<string, ProjectWaiting>();
  const ws = (slug: string) => {
    let w = byWorkspace.get(slug);
    if (!w) {
      w = none();
      byWorkspace.set(slug, w);
    }
    return w;
  };
  const proj = (slug: string, id: string) => {
    const k = projectKey(slug, id);
    let p = byProject.get(k);
    if (!p) {
      p = { ...none(), byLocale: new Map() };
      byProject.set(k, p);
    }
    return p;
  };
  for (const l of home?.languages ?? []) {
    if (l.waiting <= 0) continue;
    const p = proj(l.workspace, l.project);
    for (const w of [total, ws(l.workspace), p]) {
      w.translations += l.waiting;
      w.languages += 1;
    }
    p.byLocale.set(l.locale, l);
  }
  for (const c of home?.context ?? []) {
    if (c.waiting <= 0) continue;
    const p = proj(c.workspace, c.project);
    for (const w of [total, ws(c.workspace), p]) w.context += c.waiting;
    p.contextEntry = c;
  }
  // A cache written before the inbox carried sources has none.
  for (const s of home?.sources ?? []) {
    if (s.proposals <= 0) continue;
    const p = proj(s.workspace, s.project);
    for (const w of [total, ws(s.workspace), p]) w.sources += s.proposals;
    p.sourceEntry = s;
  }
  return { total, byWorkspace, byProject };
}

/**
 * The first card on Home: the next step of one project's plan, as the server
 * names it. `waiting` lists the steps the server skipped because they only
 * wait; `more` counts the other decks waiting, which the Review tab lists.
 *
 * - setup: the person has not chosen their languages in the project.
 * - step: the next step opens its own screen (coordinates, context, policy),
 *   or its deck holds nothing in a followed language.
 * - deck: the next step is reviewed in a language deck (exceptions, pages).
 * - waiting: no step can be acted on, and at least one waits.
 */
export type HomeStep =
  | { kind: "setup"; project: ReviewInboxProject; waiting: PlanWait[]; more: number }
  | {
      kind: "step";
      project: ReviewInboxProject;
      step: PlanStep;
      /** The project's suggestions, which the context step is partly about. */
      suggestions: number;
      waiting: PlanWait[];
      more: number;
    }
  | {
      kind: "deck";
      project: ReviewInboxProject;
      step: PlanStep;
      entry: ReviewInboxLanguage;
      waiting: PlanWait[];
      more: number;
    }
  | { kind: "waiting"; project: ReviewInboxProject; waiting: PlanWait[]; more: number };

/** The suggestions waiting for the person in one project. */
export function suggestionsIn(
  home: ReviewHome | null | undefined,
  p: Pick<ReviewInboxProject, "workspace" | "project">,
): number {
  const entry = (home?.context ?? []).find(
    (c) => c.workspace === p.workspace && c.project === p.project,
  );
  return entry?.waiting ?? 0;
}

/** A project the person can act on: one to set up, or one whose plan names a next step. */
function actionable(p: ReviewInboxProject): boolean {
  return !p.saved || (p.plan?.next ?? null) !== null;
}

/** A project with a step that only waits. */
function waits(p: ReviewInboxProject): boolean {
  return (p.plan?.waiting?.length ?? 0) > 0;
}

/**
 * The card Home shows first, or null when nothing waits. The project is the
 * one the person last opened when it has a next step, else the first in the
 * inbox's order with one; with none to act on, a project whose steps wait.
 * The step is the plan's `next`, which the server computes.
 */
export function homeStep(
  home: ReviewHome | null | undefined,
  recent?: RecentProject | null,
): HomeStep | null {
  const projects = home?.projects ?? [];
  const languages = (home?.languages ?? []).filter((l) => l.waiting > 0);
  const decks = languages.length + (home?.context ?? []).filter((c) => c.waiting > 0).length;
  const isRecent = (p: ReviewInboxProject) =>
    !!recent && p.workspace === recent.ws && p.project === recent.project;
  const project =
    projects.find((p) => isRecent(p) && actionable(p)) ??
    projects.find(actionable) ??
    projects.find((p) => isRecent(p) && waits(p)) ??
    projects.find(waits);
  if (!project) return null;
  const waiting = project.plan?.waiting ?? [];
  if (!project.saved) return { kind: "setup", project, waiting, more: decks };
  const step = project.plan ? nextPlanStep(project.plan.steps, project.plan.next) : undefined;
  if (!step) return { kind: "waiting", project, waiting, more: decks };
  if (step.level === "exceptions" || step.level === "interfaces") {
    const entry = languages.find(
      (l) => l.workspace === project.workspace && l.project === project.project,
    );
    if (entry) return { kind: "deck", project, step, entry, waiting, more: decks - 1 };
  }
  const suggestions = suggestionsIn(home, project);
  return { kind: "step", project, step, suggestions, waiting, more: decks };
}
