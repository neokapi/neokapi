import { useCallback, useEffect, useMemo } from "react";
import type { InfiniteData } from "@tanstack/react-query";
import { useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams } from "@tanstack/react-router";
import { FeedTouchedView, PageContainer, projectFeedKey, useWorkspace } from "@neokapi/ui";
import type { FeedEntry, FeedPage } from "@neokapi/ui";
import { refString } from "@neokapi/context-explorer";
import type { RelationSubject } from "@neokapi/context-explorer";
import { inProject, useProjectScope } from "../project-scope";
import { useOpenFeedLink } from "./project-feed";

/**
 * One feed entry's own feed: what a push wrote, a review decided on, or a
 * context change touched. The entry's card comes from the project feed already
 * loaded, when the reader arrived from it; a direct link shows the list alone.
 */
export function ProjectFeedEntryRoute() {
  const { entry: entryId = "" } = useParams({ strict: false });
  const { projectId = "", stream } = useProjectScope();
  const { activeWorkspace } = useWorkspace();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const ws = activeWorkspace?.slug ?? "";
  const openLink = useOpenFeedLink(ws, projectId, stream);

  useEffect(() => {
    if (activeWorkspace) document.title = `Activity · ${activeWorkspace.name} · Bowrain`;
  }, [activeWorkspace]);

  const entry = useMemo(() => {
    const cached = queryClient.getQueriesData<InfiniteData<FeedPage>>({
      queryKey: projectFeedKey(ws, projectId),
    });
    for (const [, data] of cached) {
      for (const page of data?.pages ?? []) {
        const hit = page.entries.find((e: FeedEntry) => e.id === entryId);
        if (hit) return hit;
      }
    }
    return undefined;
  }, [queryClient, ws, projectId, entryId]);

  const onOpenNode = useCallback(
    (ref: RelationSubject) =>
      void navigate({
        to: "/$workspace/context/explorer",
        params: { workspace: ws },
        search: { ...inProject(projectId, stream), view: "focus", node: refString(ref) },
      }),
    [navigate, ws, projectId, stream],
  );

  return (
    <PageContainer width="wide">
      <FeedTouchedView
        workspace={ws}
        projectId={projectId}
        stream={stream}
        entryId={entryId}
        entry={entry}
        onOpenNode={onOpenNode}
        onOpenLink={openLink}
        onBack={() =>
          void navigate({
            to: "/$workspace/activity",
            params: { workspace: ws },
          })
        }
      />
    </PageContainer>
  );
}
