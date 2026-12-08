import { useCallback, useEffect, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { PageContainer, ProjectFeedView, useApi, useWorkspace } from "@neokapi/ui";
import type { FeedEntry, FeedLink } from "@neokapi/ui";
import { projectQueryOptions } from "../../queries";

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
 * languages, a run to Runs, a review summary to the review session, a change
 * set to its page under Context, a coverage milestone to the languages. Answers
 * undefined for an entry whose link the app cannot open.
 */
export function useOpenFeedLink(ws: string, projectId: string, stream: string) {
  const navigate = useNavigate();
  return useCallback(
    (entry: FeedEntry) => {
      if (!canOpenFeedLink(entry.link)) return;
      const params = { workspace: ws, projectId, stream: entry.link.stream || stream };
      switch (entry.link.screen) {
        case "stream":
        case "language":
          void navigate({ to: "/$workspace/p/$projectId/s/$stream/languages", params });
          return;
        case "run":
          void navigate({ to: "/$workspace/p/$projectId/s/$stream/runs", params });
          return;
        case "review_deck":
          void navigate({ to: "/$workspace/p/$projectId/s/$stream/review", params });
          return;
        case "change_set":
          if (entry.link.id) {
            void navigate({
              to: "/$workspace/context/changes/$id",
              params: { workspace: ws, id: entry.link.id },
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
  const { projectId = "", stream = "main" } = useParams({ strict: false });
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
                  to: "/$workspace/p/$projectId/s/$stream/feed/$entry",
                  params: { workspace: ws, projectId, stream, entry: entry.id },
                })
            : undefined
        }
        onOpenLanguage={() =>
          void navigate({
            to: "/$workspace/p/$projectId/s/$stream/review",
            params: { workspace: ws, projectId, stream },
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
                  to: "/$workspace/p/$projectId/s/$stream/feed",
                  params: { workspace: ws, projectId, stream },
                  search: {},
                })
            : undefined
        }
      />
    </PageContainer>
  );
}
