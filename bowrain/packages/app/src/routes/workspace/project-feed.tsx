import { useCallback, useEffect, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { PageContainer, ProjectFeedView, useApi, useWorkspace } from "@neokapi/ui";
import type { FeedEntry, FeedLink } from "@neokapi/ui";
import { projectQueryOptions } from "../../queries";
import { inProject, useProjectScope } from "../project-scope";
import { changeAddress } from "./review-address";

/** The screens of the feed's links this app opens. */
const OPENS: ReadonlySet<FeedLink["screen"]> = new Set([
  "stream",
  "run",
  "review_deck",
  "change_set",
  "language",
]);

/** Whether the app has the screen a feed link names. */
export function canOpenFeedLink(link: FeedLink): boolean {
  return OPENS.has(link.screen) && (link.screen !== "change_set" || !!link.id);
}

/**
 * Opens the screen a feed entry's link names: a push to the stream's
 * documents, a run to Runs, a review summary to Review, a change to its page in
 * Review, a coverage milestone to the documents in its language. Answers
 * undefined for an entry whose link the app cannot open.
 */
export function useOpenFeedLink(ws: string, projectId: string, stream: string) {
  const navigate = useNavigate();
  return useCallback(
    (entry: FeedEntry) => {
      if (!canOpenFeedLink(entry.link)) return;
      const params = { workspace: ws };
      const search = inProject(projectId, entry.link.stream || stream);
      switch (entry.link.screen) {
        case "stream":
        case "language":
          void navigate({
            to: "/$workspace/content",
            params,
            search: { ...search, ...(entry.link.locale && { locale: entry.link.locale }) },
          });
          return;
        case "run":
          void navigate({ to: "/$workspace/runs", params, search });
          return;
        case "review_deck":
          void navigate({ to: "/$workspace/review", params, search });
          return;
        case "change_set":
          if (entry.link.id) {
            void navigate({
              to: "/$workspace/review",
              params,
              search: { ...search, item: changeAddress(entry.link.id) },
            });
          }
          return;
      }
    },
    [navigate, ws, projectId, stream],
  );
}

/**
 * A project's feed: how the project changed, newest first. A push, a review
 * summary or a context change opens its own feed, the nodes it touched; any
 * other entry opens the screen its link names.
 */
export function ProjectFeedRoute() {
  const { projectId = "", stream } = useProjectScope();
  const search = useSearch({ strict: false }) as {
    since?: string;
    until?: string;
    at?: string[];
  };
  const coordinates = useMemo(() => {
    const out: Record<string, string> = {};
    for (const c of search.at ?? []) {
      const colon = c.indexOf(":");
      if (colon > 0) out[c.slice(0, colon)] = c.slice(colon + 1);
    }
    return out;
  }, [search.at]);
  const { activeWorkspace } = useWorkspace();
  const api = useApi();
  const navigate = useNavigate();
  const ws = activeWorkspace?.slug ?? "";
  const open = useOpenFeedLink(ws, projectId, stream);

  const project = useQuery({
    ...projectQueryOptions(api, ws, projectId, stream),
    enabled: !!ws && !!projectId,
  });

  useEffect(() => {
    if (activeWorkspace) {
      document.title = `Activity · ${activeWorkspace.name} · Bowrain`;
    }
  }, [activeWorkspace]);

  return (
    <PageContainer width="wide">
      <ProjectFeedView
        workspace={ws}
        projectId={projectId}
        languages={project.data?.target_languages ?? []}
        onOpenLink={open}
        onOpenTouched={
          api.getFeedTouched
            ? (entry) =>
                void navigate({
                  to: "/$workspace/activity/$entry",
                  params: { workspace: ws, entry: entry.id },
                })
            : undefined
        }
        onOpenLanguage={() =>
          void navigate({
            to: "/$workspace/review",
            params: { workspace: ws },
          })
        }
        canOpen={canOpenFeedLink}
        since={search.since}
        until={search.until}
        coordinates={coordinates}
        onClearNarrowing={
          search.since || search.until || search.at
            ? () =>
                void navigate({
                  to: "/$workspace/activity",
                  params: { workspace: ws },
                  search: {},
                })
            : undefined
        }
      />
    </PageContainer>
  );
}
