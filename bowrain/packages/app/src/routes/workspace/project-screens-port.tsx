// The port the Bowrain web app draws the project screens through: the Overview,
// the checks of a document and Decide read from the server's REST routes for one project
// stream, with the actions the signed-in member holds the permission for.

import { useEffect, useMemo, useRef } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  useApi,
  useCallerPermissions,
  useUserDisplayNames,
  type ApiAdapter,
  type PermissionName,
} from "@neokapi/ui";
import { memberName } from "@neokapi/project-screens";
import type { ContextActor, ProjectScreensPort, ScreenTarget } from "@neokapi/project-screens";
import { followJob, JobFailed, type JobPolling } from "./follow-job";
import { passageReader, useStreamVersion } from "./passages";

/** The project stream a port reads. */
export interface ScreensScope {
  ws: string;
  projectId: string;
  stream: string;
}

type ScreenRead = "overview" | "reader" | "decide";

/** A port that also tells its screens to read again. */
export interface RestScreensPort extends ProjectScreensPort {
  /** Report a change to what the screens read. */
  notify(what: ScreenRead): void;
  /** Stop following a check's job; the check started is left to run on the server. */
  dispose(): void;
  /** Follow jobs again after dispose, as a remount (React StrictMode) does. */
  resume(): void;
}

export interface RestScreensOptions {
  /** The name a person is shown by. */
  actorName?: (actor: ContextActor) => string | undefined;
  /** How the check follows its job. */
  poll?: Partial<JobPolling>;
}

const unfinished = () => new Error(t("The check did not finish"));

/** The project screens' port over the REST adapter, with every action. */
export function restScreensPort(
  api: ApiAdapter,
  scope: ScreensScope,
  opts: RestScreensOptions = {},
): RestScreensPort {
  const { ws, projectId, stream } = scope;
  const listeners = new Set<(what: ScreenRead) => void>();
  const notify = (what: ScreenRead) => {
    for (const l of listeners) l(what);
  };
  // The jobs that are followed, until dispose.
  let following = new AbortController();
  return {
    notify,
    resume() {
      if (following.signal.aborted) following = new AbortController();
    },
    dispose() {
      following.abort();
      listeners.clear();
    },
    overviewSummary: () => api.getOverviewSummary(ws, projectId, stream),
    readerFile: (path, language) => api.getReaderFile(ws, projectId, path, stream, language),
    decideView: () => api.getDecideView(ws, projectId, stream, { counts: false }),
    decideCounts: (signal) => api.getDecideView(ws, projectId, stream, { signal }),
    passage: passageReader(api, scope),
    keptRules: () => api.getKeptRules(ws, projectId, stream),
    decideConsequence: (id, form) => api.getDecideConsequence(ws, projectId, id, form, stream),
    async decide(id, answer, form, revision) {
      const out = await api.decideRule(ws, projectId, { id, answer, form, revision }, stream);
      notify("overview");
      return out;
    },
    async assign(id, userId) {
      await api.assignSuggestion(ws, projectId, id, userId, stream);
      notify("decide");
    },
    members: () => api.getRuleAssignees(ws, projectId, stream),
    async runChecks() {
      const { job_id } = await api.runProjectChecks(ws, projectId, stream);
      const { signal } = following;
      const ended = await followJob(api, ws, job_id, signal, opts.poll).catch((error: unknown) => {
        throw error instanceof JobFailed && !error.message ? unfinished() : error;
      });
      if (signal.aborted) return;
      if (!ended) throw unfinished();
      notify("overview");
    },
    actorName: (actor) => opts.actorName?.(actor),
    subscribe(onChange) {
      listeners.add(onChange);
      return () => listeners.delete(onChange);
    },
  };
}

/**
 * The permissions a member needs to answer a question: any that governs a
 * rule. The server checks the one the question's subject takes, so a member
 * holding another sees Keep and the server's refusal in the question's pane.
 */
const GOVERNING: PermissionName[] = ["manage_terms", "manage_voice", "manage_memory"];

/** Whether a member may answer some kind of question. */
const mayGovern = (can: (permission: PermissionName) => boolean) => GOVERNING.some((p) => can(p));

/**
 * The port with only the actions the member may take: Decide's answers and
 * assignments with a permission that governs rules, and the project-wide check
 * with review, as the server's routes require.
 */
export function permittedPort<P extends ProjectScreensPort>(
  port: P,
  can: (permission: PermissionName) => boolean,
): ProjectScreensPort {
  const out: ProjectScreensPort = { ...port };
  if (!mayGovern(can)) {
    delete out.decide;
    delete out.decideConsequence;
    delete out.assign;
    delete out.members;
  }
  if (!can("review")) delete out.runChecks;
  return out;
}

/** The targets the web app opens: the Overview, a document, Rules and the Source content page. */
export function bowrainOpens(target: ScreenTarget): boolean {
  switch (target.kind) {
    case "overview":
    case "reader":
    case "rules":
    case "kept":
    case "blocks":
      return true;
    default:
      return false;
  }
}

/**
 * The port for one project stream, the same object while the stream and the
 * member's permissions are. Its screens read again when the workspace's
 * change stream reports a change to the project: the stream invalidates the
 * project's queries, this one among them.
 */
export function useProjectScreensPort(scope: ScreensScope): ProjectScreensPort {
  const api = useApi();
  const { ws, projectId, stream } = scope;
  const { nameOf } = useUserDisplayNames();
  const { can } = useCallerPermissions(projectId);

  // The member list names a person the server names by their id.
  const names = useRef({ nameOf });
  names.current = { nameOf };

  const rest = useMemo(
    () =>
      restScreensPort(
        api,
        { ws, projectId, stream },
        {
          actorName: (actor) => memberName(actor, names.current.nameOf),
        },
      ),
    [api, ws, projectId, stream],
  );
  // A screen reads again on another port, so the port changes with what the
  // member may do and not with each answer about it.
  const governs = mayGovern(can);
  const reviews = can("review");
  // eslint-disable-next-line react-hooks/exhaustive-deps -- `governs` and `reviews` are what the port takes from `can`.
  const port = useMemo(() => permittedPort(rest, can), [rest, governs, reviews]);

  const version = useStreamVersion({ ws, projectId, stream });
  useEffect(() => {
    rest.resume();
    return () => rest.dispose();
  }, [rest]);

  const seen = useRef(version);
  useEffect(() => {
    if (seen.current === version) return;
    seen.current = version;
    rest.notify("overview");
    rest.notify("reader");
    rest.notify("decide");
  }, [rest, version]);

  return port;
}
