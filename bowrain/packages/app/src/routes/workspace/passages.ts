// Passages as the web app reads them: a place in a document of one project
// stream, from the server's passage route. The address goes in the request's
// body, because its words are content and a URL is logged.

import { useCallback } from "react";
import { useQuery } from "@tanstack/react-query";
import { ApiError, useApi, type ApiAdapter } from "@neokapi/ui";
import { PassageRefused, type PassageRead } from "@neokapi/ui-primitives/passage";
import type { ScreensScope } from "./project-screens-port";

/** Reads passages of a project stream. A place that is gone rejects with a PassageRefused. */
export function passageReader(
  api: Pick<ApiAdapter, "readPassage">,
  { ws, projectId, stream }: ScreensScope,
): PassageRead {
  return async (request) => {
    try {
      return await api.readPassage(ws, projectId, request, stream);
    } catch (error) {
      const body = error instanceof ApiError ? error.body : undefined;
      const refusal = (body as { refusal?: PassageRefused["refusal"] } | undefined)?.refusal;
      throw refusal ? new PassageRefused(refusal) : error;
    }
  };
}

/** When the project's content last changed, as the workspace's change stream reports it. */
export function useStreamVersion({ ws, projectId, stream }: ScreensScope): number {
  const { dataUpdatedAt } = useQuery({
    queryKey: ["project", ws, projectId, stream, "screens"],
    queryFn: async () => Date.now(),
    // There from the first render, so that its own arrival is not a change.
    initialData: Date.now,
    staleTime: Infinity,
  });
  return dataUpdatedAt;
}

/**
 * Reads passages of a project stream, for `PassageAt` and `PassagePlaces`. The
 * function is another one when the project's content changes, which is how they
 * know to read their place again.
 */
export function useStreamPassages({ ws, projectId, stream }: ScreensScope): PassageRead {
  const api = useApi();
  const version = useStreamVersion({ ws, projectId, stream });
  return useCallback<PassageRead>(
    (request) => passageReader(api, { ws, projectId, stream })(request),
    [api, ws, projectId, stream, version],
  );
}
