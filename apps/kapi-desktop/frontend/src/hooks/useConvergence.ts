// How a project's languages stand and what a run would do: one read, which
// Content → Languages and Home both draw from.

import { useQuery } from "@tanstack/react-query";
import { api } from "./useApi";
import { useInvalidateOnEvent } from "./useInvalidateOnEvent";
import { qk } from "../lib/queryKeys";
import type { ConvergePlan, ConvergenceReport, ProjectServer, RunError } from "../types/api";

/** The backend's typed marker for a tab whose recipe vanished from disk. */
const MISSING_FILES_MARKER = "missing or moved";

/** Answers already read, for Storybook and tests, which reach no backend. */
export interface GivenConvergence {
  convergence?: ConvergenceReport;
  plan?: ConvergePlan;
  server?: ProjectServer;
}

export interface ConvergenceRead {
  convergence: ConvergenceReport | null;
  plan: ConvergePlan | null;
  server: ProjectServer | null;
  lastRunError: RunError | null;
  /** The project's folder is no longer where it was. */
  filesMissing: boolean;
  /** Why where the languages stand could not be worked out. */
  derivationError: unknown;
  isSuccess: boolean;
}

/** Reads are cheap and call no provider. They run again after a run or a sync. */
export function useConvergence(
  tabID: string,
  given: GivenConvergence = {},
  enabled = true,
): ConvergenceRead {
  const query = useQuery({
    queryKey: qk.convergence(tabID),
    enabled: enabled && !(given.convergence && given.plan && given.server),
    // A run takes the person to another page, where nothing listens for its end,
    // so the numbers are read again when this page opens.
    refetchOnMount: "always",
    queryFn: async () => {
      const [c, p, s, e] = await Promise.allSettled([
        given.convergence ? Promise.resolve(null) : api.getConvergence(tabID),
        given.plan ? Promise.resolve(null) : api.getConvergePlan(tabID),
        given.server ? Promise.resolve(null) : api.getProjectServer(tabID),
        api.getProjectLastRunError(tabID),
      ]);
      // The backend answers both derivations with a single typed error when the
      // recipe is gone from disk.
      const filesMissing = [c, p].some(
        (r) => r.status === "rejected" && String(r.reason).includes(MISSING_FILES_MARKER),
      );
      // A derivation that failed says nothing about the project, so its reason
      // is kept: null and "we could not tell" are different states.
      const failed = [c, p].find((r) => r.status === "rejected");
      return {
        convergence: c.status === "fulfilled" ? (c.value as ConvergenceReport | null) : null,
        plan: p.status === "fulfilled" ? (p.value as ConvergePlan | null) : null,
        server: s.status === "fulfilled" ? (s.value as ProjectServer | null) : null,
        lastRunError: e.status === "fulfilled" ? (e.value as RunError | null) : null,
        filesMissing,
        derivationError: !filesMissing && failed ? (failed.reason as unknown) : null,
      };
    },
  });
  // A run or an extraction elsewhere changed where the languages stand.
  useInvalidateOnEvent("project:extracted", [qk.convergence(tabID)]);

  const { data } = query;
  return {
    convergence: given.convergence ?? data?.convergence ?? null,
    plan: given.plan ?? data?.plan ?? null,
    server: given.server ?? data?.server ?? null,
    lastRunError: data?.lastRunError ?? null,
    filesMissing: data?.filesMissing ?? false,
    derivationError: data?.derivationError ?? null,
    isSuccess: query.isSuccess,
  };
}
