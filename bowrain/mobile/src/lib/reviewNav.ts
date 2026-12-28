// Where the review plan's steps open, for the Home tab and the Review tab
// alike. Each opener records the project as the one last opened, so the parts
// that show one project follow the person to it.
import type {
  ContextItemRef,
  PlanLevel,
  ReviewInboxLanguage,
  ReviewInboxProject,
} from "@neokapi/bowrain-client";
import { router } from "expo-router";

import { setRecentProject } from "./recentProject";

function remember(p: ReviewInboxProject) {
  setRecentProject({ ws: p.workspace, project: p.project, name: p.projectName });
}

/** Opens the review setup for a project, then the step the person asked for. */
export function openSetup(p: ReviewInboxProject, next?: PlanLevel) {
  remember(p);
  router.push({
    pathname: "/[ws]/[project]/languages",
    params: next
      ? { ws: p.workspace, project: p.project, setup: "1", next }
      : { ws: p.workspace, project: p.project, setup: "1" },
  });
}

/**
 * Opens one step of a project's plan; before the setup, the setup first. The
 * coordinates open their map, narrowed to the languages the person follows.
 */
export function openStep(p: ReviewInboxProject, level: PlanLevel) {
  if (!p.saved) {
    openSetup(p, level);
    return;
  }
  remember(p);
  router.push(planStepRoute(p.workspace, p.project, level, p.followed));
}

export function planStepRoute(ws: string, project: string, step: PlanLevel, followed: string[]) {
  return step === "coordinates"
    ? {
        pathname: "/[ws]/[project]/coordinates" as const,
        params: { ws, project, languages: followed.join(",") },
      }
    : { pathname: "/[ws]/[project]/plan" as const, params: { ws, project, step } };
}

/** Opens a project's context cards, with the card of `item` first when one is given. */
export function openContext(
  e: { workspace: string; project: string; project_name: string },
  item?: ContextItemRef,
) {
  setRecentProject({ ws: e.workspace, project: e.project, name: e.project_name });
  router.push({
    pathname: "/[ws]/[project]/context",
    params: {
      ws: e.workspace,
      project: e.project,
      ...(item && { kind: item.kind, item: item.id, profile: item.profile }),
    },
  });
}

/** Opens one language's review deck over the tabs. */
export function openDeck(e: ReviewInboxLanguage) {
  setRecentProject({ ws: e.workspace, project: e.project, name: e.project_name });
  router.push({
    pathname: "/[ws]/[project]/[locale]",
    params: { ws: e.workspace, project: e.project, locale: e.locale },
  });
}

/**
 * The web page where a project's proposed source approvals are decided: the
 * project's review with the proposals open. The app has no screen for them.
 */
export function sourceApprovalsUrl(
  serverUrl: string,
  e: { workspace: string; project: string; stream: string },
): string {
  const base = serverUrl.replace(/\/+$/, "");
  const stream = e.stream || "main";
  return `${base}/${encodeURIComponent(e.workspace)}/p/${encodeURIComponent(e.project)}/s/${encodeURIComponent(stream)}/review?proposals=true`;
}

/** The web page of a voice profile, where its rules are edited and removed. */
export function voiceUrl(serverUrl: string, workspace: string, profile: string): string {
  const base = serverUrl.replace(/\/+$/, "");
  return `${base}/${encodeURIComponent(workspace)}/context/voice/${encodeURIComponent(profile)}`;
}
